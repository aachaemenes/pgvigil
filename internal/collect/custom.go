package collect

// Custom checks (task 61; DBADash's custom collections): the DBA's own SQL, listed under custom: in the configuration,
// run by the collector on the instances or tag folders each check names, at each check's own cadence, as the
// instance's monitoring login (pg_monitor) in the collector's read-only session under its statement and lock timeouts.
// A check is either a value check (one number, from its value column, judged against its warning and critical
// thresholds with its comparison) or a row-count check (the rows it returns, judged the same way). Every run's value,
// its rows (at most customMaxRows, each cell masked and capped) or its error go to the repository (migration 0060:
// custom_checks, custom_results, custom_findings).
//
// Each check runs inside its own READ ONLY transaction that is always rolled back: a write to a table, a DDL statement,
// nextval and whatever else PostgreSQL refuses in a read-only transaction fails there ("cannot execute ... in a
// read-only transaction") and is recorded as the check's error, never retried; a SET the check runs (even
// default_transaction_read_only) is undone by the rollback before the next check; the extended protocol takes one
// statement only, so "SELECT 1; DELETE ..." is refused by the server as well. A function whose effect lies outside the
// transaction (pg_advisory_lock, pg_cancel_backend within the login's own rights) is not stopped by READ ONLY: it
// lasts until the end of the run, when the collection's connection is closed. The checks are the DBA's own SQL.
//
// READ ONLY does not stop what a server-side right allows: COPY ... TO PROGRAM runs inside a read-only transaction for
// a superuser or a member of pg_execute_server_program. So before any check runs, each run reads the login's rights
// (customRights) and refuses the whole collection on the instance when the login is a superuser or a member of
// pg_execute_server_program, pg_write_server_files or pg_read_server_files: the collector never exceeds pg_monitor.
//
// A check runs no more often than the custom collection itself (every minute unless schedules: custom: says otherwise).
//
// The configuration: custom: is read from the same file as the rest (LoadCustomChecks; config.Load ignores the key):
//
//	custom:
//	  - name: idle_in_transaction          # lower-case letters, digits, '_', '.', '-' (1..63); unique
//	    sql: SELECT count(*) AS value FROM pg_stat_activity WHERE state = 'idle in transaction'
//	    every: 5m                          # cadence: at least 1m, at most 24h (default 5m)
//	    instances: [erp01]                 # configured instance names; and / or
//	    tags: [env:prod]                   # tags (the instance's configured tags); neither = every instance
//	    rule: value                        # value (default) | rows (the row count is the value) | status (SQL Server:
//	                                       # DBA Dash's custom check, each row its own Test / Context / Status / Info)
//	    value: value                       # the value column (default: a column named value, else the first)
//	    compare: ">"                       # > (default) >= < <= = !=
//	    warning: 5
//	    critical: 20
//	    description: sessions idle inside a transaction
//
// An emptied list is written custom: [] so the next run marks the instances' checks gone (no custom: key at all and
// the collection is off: the stored checks stay as they were until the purge).

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"gopkg.in/yaml.v3"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/mssqlread"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

const (
	customDefaultEvery = 5 * time.Minute
	customMinEvery     = time.Minute
	customMaxEvery     = 24 * time.Hour
	customMaxRows      = 100  // rows kept per run
	customMaxCols      = 50   // columns kept per run
	customMaxCell      = 1000 // characters kept per cell
	customMaxError     = 2000 // characters kept of an error
	customMaxSQL       = 20000
	// customSlack lets a check run on the scheduler's tick that comes a little before its cadence is up
	customSlack = 10 * time.Second
)

// The limits of one run of a custom check, the same on both engines (the SQL Server collection, internal/mssql
// mssql_custom, reads them here).
const (
	CustomMaxRows  = customMaxRows
	CustomMaxCols  = customMaxCols
	CustomMaxCell  = customMaxCell
	CustomMaxError = customMaxError
	CustomSlack    = customSlack
)

// JudgeCustom is a check's status from its value: critical before warning, nothing to judge without a value (ok).
func JudgeCustom(v *float64, cmp string, warn, crit *float64) string {
	return judge(v, cmp, warn, crit)
}

// CapCustomText cuts a text to n characters, saying so (a cell, an error).
func CapCustomText(s string, n int) string { return capText(s, n) }

// MaskCustomText takes secrets out of an error's text as the PostgreSQL custom checks do.
func MaskCustomText(s string) string { return maskText(s) }

// CustomCheck is one entry of the custom: list.
type CustomCheck struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// Engine is the engine of the instances the check runs on: postgres (the default, so every file before ST6 reads as
	// it did) or sqlserver; a check runs on the instances of its own engine only (AppliesTo). A procedure: check is a
	// SQL Server check.
	Engine string `yaml:"engine"`
	SQL    string `yaml:"sql"`
	// Procedure is a SQL Server check's other form (DBA Dash's custom collection): the name of a procedure on the
	// server, 1 to 3 parts ([database.][schema.]name), executed with no parameter in place of sql:.
	Procedure string `yaml:"procedure"`
	// Database is the database a SQL Server sql: check runs in (default: the one the instance's dsn connects to).
	Database  string          `yaml:"database"`
	Every     config.Duration `yaml:"every"`
	Instances []string        `yaml:"instances"`
	Tags      []string        `yaml:"tags"`
	Rule      string          `yaml:"rule"`
	Value     string          `yaml:"value"`
	Compare   string          `yaml:"compare"`
	Warning   *float64        `yaml:"warning"`
	Critical  *float64        `yaml:"critical"`
}

// Cadence returns the check's interval (the default when unset).
func (c CustomCheck) Cadence() time.Duration {
	if c.Every.Duration <= 0 {
		return customDefaultEvery
	}
	return c.Every.Duration
}

// Targets is the check's instances and tags as one line ("every instance" when it names none).
func (c CustomCheck) Targets() string {
	var parts []string
	if len(c.Instances) > 0 {
		parts = append(parts, "instances: "+strings.Join(c.Instances, ", "))
	}
	if len(c.Tags) > 0 {
		parts = append(parts, "tags: "+strings.Join(c.Tags, ", "))
	}
	if len(parts) == 0 {
		return "every instance"
	}
	return strings.Join(parts, "; ")
}

// EngineOf is the check's engine: sqlserver for a SQL Server check (engine: sqlserver, or a procedure:), else postgres.
func (c CustomCheck) EngineOf() string {
	if strings.EqualFold(strings.TrimSpace(c.Engine), config.EngineSQLServer) || (strings.TrimSpace(c.Engine) == "" && strings.TrimSpace(c.Procedure) != "") {
		return config.EngineSQLServer
	}
	return config.EnginePostgres
}

// instanceEngine is the engine an instance runs (an instance whose engine was never set is PostgreSQL's, as
// config.Load reads it).
func instanceEngine(in config.Instance) string {
	if in.Engine == config.EngineSQLServer {
		return config.EngineSQLServer
	}
	return config.EnginePostgres
}

// AppliesTo says whether the check runs on the instance: never on an instance of the other engine; no instances and
// no tags = every instance of its engine; else the instance is named, or carries one of the tags (key and value, as
// config.ParseTag reads both).
func (c CustomCheck) AppliesTo(in config.Instance) bool {
	if c.EngineOf() != instanceEngine(in) {
		return false
	}
	if len(c.Instances) == 0 && len(c.Tags) == 0 {
		return true
	}
	for _, n := range c.Instances {
		if n == in.Name {
			return true
		}
	}
	have := in.TagPairs()
	for _, s := range c.Tags {
		want, err := config.ParseTag(s)
		if err != nil {
			continue
		}
		for _, t := range have {
			if t.Key == want.Key && t.Value == want.Value {
				return true
			}
		}
	}
	return false
}

var customNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

// CustomProcRE is a procedure: name, as custom reports take one (mssqlread.ProcName): 1 to 3 parts, each a letter or
// '_' and then letters, digits, '_', '$' or '#', at most 128 characters; no bracket, quote or space, so the name
// pgvigil quotes into its EXEC is the name the file wrote.
var CustomProcRE = mssqlread.ProcName

// customDatabaseRE is a database: name: 1 to 128 characters, none of them a control character or a bracket (the
// run quotes it into USE [name]).
var customDatabaseRE = regexp.MustCompile(`^[^\x00-\x1f\x7f\[\]]{1,128}$`)

// validate checks one entry and fills its defaults (the instance names it lists are checked by the caller).
func (c *CustomCheck) validate(i int) error {
	c.Name = strings.TrimSpace(c.Name)
	if !customNameRE.MatchString(c.Name) {
		return fmt.Errorf("custom[%d]: name %q must be lower-case letters, digits, '_', '.' or '-' (1..63, starting with a letter or digit)", i, c.Name)
	}
	c.Engine = strings.ToLower(strings.TrimSpace(c.Engine))
	c.Procedure = strings.TrimSpace(c.Procedure)
	c.Database = strings.TrimSpace(c.Database)
	switch c.Engine {
	case "":
		c.Engine = c.EngineOf()
	case config.EnginePostgres, config.EngineSQLServer:
	default:
		return fmt.Errorf("custom %q: engine must be postgres or sqlserver (got %q)", c.Name, c.Engine)
	}
	c.SQL = strings.TrimSpace(c.SQL)
	c.SQL = strings.TrimSpace(strings.TrimSuffix(c.SQL, ";"))
	if c.Procedure != "" {
		if c.Engine == config.EnginePostgres {
			return fmt.Errorf("custom %q: procedure: is a SQL Server check's (engine: sqlserver); a PostgreSQL check has sql: instead", c.Name)
		}
		if c.SQL != "" {
			return fmt.Errorf("custom %q: sql: and procedure: are two forms of a check: give one of them", c.Name)
		}
		if !CustomProcRE.MatchString(c.Procedure) {
			return fmt.Errorf("custom %q: procedure must be a name of 1 to 3 parts ([database.][schema.]name: letters, digits, '_', '$', '#', each part starting with a letter or '_'), no bracket or quote", c.Name)
		}
		if c.Database != "" {
			return fmt.Errorf("custom %q: database: is for a sql: check; a procedure names its database in its own name (database.schema.name)", c.Name)
		}
	} else if c.SQL == "" {
		if c.Engine == config.EngineSQLServer {
			return fmt.Errorf("custom %q: sql or procedure is required", c.Name)
		}
		return fmt.Errorf("custom %q: sql is required", c.Name)
	}
	if len(c.SQL) > customMaxSQL {
		return fmt.Errorf("custom %q: sql is longer than %d characters", c.Name, customMaxSQL)
	}
	if c.Database != "" {
		if c.Engine != config.EngineSQLServer {
			return fmt.Errorf("custom %q: database: is a SQL Server check's; a PostgreSQL check runs in the database its instance's dsn connects to (another database is another instance entry)", c.Name)
		}
		if !customDatabaseRE.MatchString(c.Database) {
			return fmt.Errorf("custom %q: database must be a database name of 1 to 128 characters, without a bracket or a control character", c.Name)
		}
	}
	if d := c.Every.Duration; d != 0 && (d < customMinEvery || d > customMaxEvery) {
		return fmt.Errorf("custom %q: every must be between 1m and 24h (got %s)", c.Name, d)
	}
	c.Rule = strings.ToLower(strings.TrimSpace(c.Rule))
	switch c.Rule {
	case "":
		c.Rule = "value"
	case "value", "rows", "status":
	default:
		return fmt.Errorf("custom %q: rule must be value, rows or status (got %q)", c.Name, c.Rule)
	}
	c.Value = strings.TrimSpace(c.Value)
	if c.Rule == "rows" && c.Value != "" {
		return fmt.Errorf("custom %q: value names a column, which a rows rule does not read", c.Name)
	}
	c.Compare = strings.TrimSpace(c.Compare)
	// rule status (ST6b): DBA Dash's custom check - each row of the first result set carries its own Test, Context,
	// Status (1 critical, 2 warning, 3 N/A, 4 OK) and Info, so nothing beside it judges
	if c.Rule == "status" {
		switch {
		case c.Engine != config.EngineSQLServer:
			return fmt.Errorf("custom %q: rule status reads DBA Dash's custom check columns (Test, Context, Status, Info): a SQL Server check's (engine: sqlserver, or a procedure:)", c.Name)
		case c.Warning != nil || c.Critical != nil:
			return fmt.Errorf("custom %q: rule status takes no warning or critical: each row carries its own Status (1 critical, 2 warning, 3 N/A, 4 OK)", c.Name)
		case c.Compare != "":
			return fmt.Errorf("custom %q: rule status takes no compare: each row carries its own Status", c.Name)
		case c.Value != "":
			return fmt.Errorf("custom %q: rule status takes no value column: it reads the columns Test, Context, Status and Info", c.Name)
		}
	}
	switch c.Compare {
	case "":
		c.Compare = ">"
	case ">", ">=", "<", "<=", "=", "!=":
	case "<>", "==":
		c.Compare = map[string]string{"<>": "!=", "==": "="}[c.Compare]
	default:
		return fmt.Errorf("custom %q: compare must be one of > >= < <= = != (got %q)", c.Name, c.Compare)
	}
	for _, f := range []*float64{c.Warning, c.Critical} {
		if f != nil && (math.IsNaN(*f) || math.IsInf(*f, 0)) {
			return fmt.Errorf("custom %q: a threshold must be a finite number", c.Name)
		}
	}
	if c.Warning != nil && c.Critical != nil && c.Compare != "=" && c.Compare != "!=" {
		w, k := *c.Warning, *c.Critical
		if (c.Compare[0] == '>' && k < w) || (c.Compare[0] == '<' && k > w) {
			return fmt.Errorf("custom %q: critical %v is reached before warning %v with compare %s", c.Name, k, w, c.Compare)
		}
	}
	for _, s := range c.Tags {
		if _, err := config.ParseTag(s); err != nil {
			return fmt.Errorf("custom %q: %w", c.Name, err)
		}
	}
	if len(c.Description) > 500 {
		return fmt.Errorf("custom %q: description is longer than 500 characters", c.Name)
	}
	return nil
}

// customState is the configured list, set once at start by LoadCustomChecks.
var customState struct {
	sync.RWMutex
	configured bool // the file has a custom: key (an empty list included)
	checks     []CustomCheck
	warnings   []string
}

// ParseCustomChecks reads the custom: key of a configuration file's bytes and validates it; present = the key is in
// the file (custom: [] included). The warnings of ParseCustomChecksWarn are dropped.
func ParseCustomChecks(b []byte, instances []config.Instance) (checks []CustomCheck, present bool, err error) {
	checks, present, _, err = ParseCustomChecksWarn(b, instances)
	return checks, present, err
}

// ParseCustomChecksWarn is ParseCustomChecks with its warnings: an instance name the file does not list, or a check
// whose instances and tags match no instance of the file, is a warning, never an error - Admin > Instances may hold
// the instances it names (task 204); the scheduler warns again over the merged list (a typo like env:prd still
// shows).
func ParseCustomChecksWarn(b []byte, instances []config.Instance) (checks []CustomCheck, present bool, warnings []string, err error) {
	var f struct {
		Custom *[]CustomCheck `yaml:"custom"`
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, false, nil, fmt.Errorf("custom: %w", config.StarError(b, err))
	}
	if f.Custom == nil {
		return nil, false, nil, nil
	}
	known := map[string]bool{}
	engineOf := map[string]string{}
	for _, in := range instances {
		known[in.Name] = true
		engineOf[in.Name] = instanceEngine(in)
	}
	seen := map[string]bool{}
	out := *f.Custom
	for i := range out {
		if err := out[i].validate(i); err != nil {
			return nil, true, nil, err
		}
		for _, n := range out[i].Instances {
			if !known[n] {
				warnings = append(warnings, fmt.Sprintf("custom %q: instance %q is not in the file's instances: list (it runs if the page holds it)", out[i].Name, n))
			} else if e := out[i].EngineOf(); engineOf[n] != e {
				warnings = append(warnings, fmt.Sprintf("custom %q: instance %q is a %s instance and the check is engine: %s: it does not run there (engine: %s for a check of that instance)", out[i].Name, n, engineName(engineOf[n]), e, engineOf[n]))
			}
		}
		// a check whose instances and tags match no instance of the file (env:prd for env:prod) runs only where the
		// page's instances match it
		matched := false
		for _, in := range instances {
			if out[i].AppliesTo(in) {
				matched = true
				break
			}
		}
		if !matched {
			warnings = append(warnings, fmt.Sprintf("custom %q: its instances and tags (%s) match no instance of the file (it runs on the page's instances it matches)", out[i].Name, out[i].Targets()))
		}
		if seen[out[i].Name] {
			return nil, true, nil, fmt.Errorf("custom %q is listed twice", out[i].Name)
		}
		seen[out[i].Name] = true
	}
	return out, true, warnings, nil
}

// engineName is an engine as the words of a warning name it.
func engineName(e string) string {
	if e == config.EngineSQLServer {
		return "SQL Server"
	}
	return "PostgreSQL"
}

// LoadCustomChecks reads the custom: list of the configuration file at path (after config.Load) and makes it the
// list the custom collection runs.
func LoadCustomChecks(path string, instances []config.Instance) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("custom: %w", err)
	}
	checks, present, warnings, err := ParseCustomChecksWarn(b, instances)
	if err != nil {
		return err
	}
	SetCustomChecks(checks, present)
	customState.Lock()
	customState.warnings = warnings
	customState.Unlock()
	return nil
}

// CustomWarnings are the last LoadCustomChecks's warnings (the caller logs them).
func CustomWarnings() []string {
	customState.RLock()
	defer customState.RUnlock()
	return append([]string(nil), customState.warnings...)
}

// SetCustomChecks replaces the list (tests and LoadCustomChecks).
func SetCustomChecks(checks []CustomCheck, configured bool) {
	customState.Lock()
	defer customState.Unlock()
	customState.checks = append([]CustomCheck(nil), checks...)
	customState.configured = configured
}

// CustomChecks returns the configured list and whether the file has a custom: key.
func CustomChecks() ([]CustomCheck, bool) {
	customState.RLock()
	defer customState.RUnlock()
	return append([]CustomCheck(nil), customState.checks...), customState.configured
}

// CustomFor returns the checks that run on the instance, by name.
func CustomFor(in config.Instance) []CustomCheck {
	all, _ := CustomChecks()
	var out []CustomCheck
	for _, c := range all {
		if c.AppliesTo(in) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type customCollector struct {
	mu   sync.Mutex
	last map[string]time.Time // instance NUL check -> the start of its last run in this process
}

func init() { Register(&customCollector{last: map[string]time.Time{}}) }

func (*customCollector) Name() string                   { return "custom" }
func (*customCollector) DefaultInterval() time.Duration { return time.Minute }
func (*customCollector) Applies(platform.Info) (bool, string) {
	return true, ""
}

// Configured: on while the file has a custom: key. An instance no check names is still visited, so a check taken
// off it (or the list emptied to custom: []) is marked gone at its next run.
func (*customCollector) Configured(config.Instance) (bool, string) {
	if _, ok := CustomChecks(); !ok {
		return false, "no custom: list in the configuration"
	}
	return true, ""
}

func (*customCollector) Run(context.Context, *pgx.Conn, platform.Info) ([]Row, error) {
	return nil, errors.New("custom runs per instance (RunInstance)")
}

// customUnderInstancePath is the one switch of the search path a DBA's own check is resolved under. true: pgvigil's
// fixed path, on the instance's connection (pgdsn.InstancePath), so a name the check writes without its schema
// resolves in pg_catalog alone and an object of the database's own schemas is written with its schema. false: the path
// the database and the login give, on a connection of the checks' own that sends none (customConnect); the rights read
// (customRights) stays on the instance's connection either way.
const customUnderInstancePath = true

// customConnect opens the checks' own connection to the instance, used only while customUnderInstancePath is false:
// the string's settings, no search_path and no standard_conforming_strings sent (the SQL is the site's own), and the
// collector's session settings (sessionSetup).
func customConnect(ctx context.Context, in config.Instance) (*pgx.Conn, error) {
	dsn := in.DSN()
	if dsn == "" {
		return nil, fmt.Errorf("connect %s: dsn %q resolved to an empty string (unset variable or unreadable file)", in.Name, in.DSNRaw)
	}
	cfg, err := pgdsn.Parse(dsn, "the instance's dsn")
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", in.Name, err)
	}
	withConnectTimeout(cfg)
	conn, err := dialWithSecret(ctx, in, cfg, func() { pgTargetNoted(in.Name, cfg, dsn) },
		func(c *pgx.ConnConfig) (*pgx.Conn, error) { return pgdsn.Connect(ctx, c) })
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", in.Name, err)
	}
	if _, err := conn.Exec(ctx, sessionSetup); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("session setup %s: %w", in.Name, err)
	}
	return conn, nil
}

// due says whether a check runs at now on the instance, and records the run when it does.
func (cc *customCollector) due(inst string, c CustomCheck, now time.Time) bool {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	k := inst + "\x00" + c.Name
	if t, ok := cc.last[k]; ok && now.Sub(t) < c.Cadence()-customSlack && now.After(t) {
		return false
	}
	cc.last[k] = now
	return true
}

// RunInstance runs the instance's due checks. The payload: one state row (every check that applies to the
// instance, due or not, so the repository marks the others gone), one check row per such check (its definition),
// and one result row per check run now.
func (cc *customCollector) RunInstance(ctx context.Context, conn *pgx.Conn, _ platform.Info, in config.Instance, _ CursorFunc) ([]Row, error) {
	checks := CustomFor(in)
	if len(checks) > 0 {
		if err := customRights(ctx, conn); err != nil {
			return nil, err
		}
	}
	// the checks' connection: the instance's own (pgvigil's fixed path) or, by the switch, one under the login's path
	cconn := conn
	if !customUnderInstancePath && len(checks) > 0 {
		c2, err := customConnect(ctx, in)
		if err != nil {
			return nil, err
		}
		defer func() { _ = c2.Close(context.WithoutCancel(ctx)) }()
		cconn = c2
	}
	names := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
	}
	rows := []Row{{"kind": "state", "checks": names}}
	now := time.Now()
	for _, c := range checks {
		rows = append(rows, Row{
			"kind": "check", "check_name": c.Name, "description": nilIfEmpty(c.Description), "sql": c.SQL,
			"every_secs": int(c.Cadence() / time.Second), "rule": c.Rule, "value_column": nilIfEmpty(c.Value),
			"compare": c.Compare, "warning": c.Warning, "critical": c.Critical, "targets": c.Targets(),
		})
	}
	for _, c := range checks {
		if !cc.due(in.Name, c, now) {
			continue
		}
		res := runCustom(ctx, cconn, c, in.QueryText)
		rows = append(rows, res.row(c.Name))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return rows, nil
}

// customRightsSQL reads the login's rights beyond pg_monitor that READ ONLY does not stop, on the SESSION user: a role
// set at connect (ALTER ROLE ... SET role) can be set back by the check's own statement (set_config('role', 'none',
// true)), so the current role's rights say nothing; a member of a superuser role (plans.SuperMemberCol, NOINHERIT too)
// counts as a superuser, since the statement can SET ROLE to it (CUSTOMRIGHTS, after REPORT ROLE's pgRefusal).
const customRightsSQL = `SELECT r.rolsuper,
       ` + plans.SuperMemberCol + `,
       pg_has_role(session_user, 'pg_execute_server_program', 'MEMBER'),
       pg_has_role(session_user, 'pg_write_server_files', 'MEMBER'),
       pg_has_role(session_user, 'pg_read_server_files', 'MEMBER')
  FROM pg_roles r WHERE r.rolname = session_user`

// customRights refuses a login with more than the collector's standing right (pg_monitor) for the DBA's own SQL.
func customRights(ctx context.Context, conn *pgx.Conn) error {
	var super, superMember, prog, write, read bool
	if err := conn.QueryRow(ctx, customRightsSQL).Scan(&super, &superMember, &prog, &write, &read); err != nil {
		return fmt.Errorf("custom: reading the login's rights: %w", err)
	}
	var too []string
	if super {
		too = append(too, "superuser")
	}
	if superMember && !super {
		too = append(too, "a member of a superuser role")
	}
	if prog {
		too = append(too, "pg_execute_server_program")
	}
	if write {
		too = append(too, "pg_write_server_files")
	}
	if read {
		too = append(too, "pg_read_server_files")
	}
	if len(too) > 0 {
		return fmt.Errorf("custom checks refused on this instance: the login is %s; the custom checks run the DBA's own SQL and run only as a login without it (pg_monitor; a read-only transaction does not stop COPY ... TO PROGRAM)", strings.Join(too, ", "))
	}
	return nil
}

// customResult is one run of one check.
type customResult struct {
	Status   string // ok | warning | critical | error
	Value    *float64
	RowCount int
	Columns  []string
	Cells    [][]any // nil when the rows are not kept
	Kept     bool
	Note     string
	Err      string
	Took     time.Duration
}

func (r customResult) row(name string) Row {
	out := Row{
		"kind": "result", "check_name": name, "status": r.Status, "row_count": r.RowCount,
		"columns": r.Columns, "rows_kept": r.Kept, "note": nilIfEmpty(r.Note), "error": nilIfEmpty(r.Err),
		"duration_ms": r.Took.Milliseconds(),
	}
	if r.Value != nil {
		out["value"] = *r.Value
	}
	if r.Kept {
		out["rows"] = r.Cells
	}
	return out
}

// runCustom runs one check in its own read-only transaction, always rolled back.
func runCustom(ctx context.Context, conn *pgx.Conn, c CustomCheck, queryText string) (res customResult) {
	start := time.Now()
	defer func() { res.Took = time.Since(start) }()
	fail := func(err error) customResult {
		return customResult{Status: "error", Err: capText(maskText(err.Error()), customMaxError)}
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// QueryExecModeDescribeExec: the unnamed prepared statement (nothing left in the connection's cache) and the
	// extended protocol's one statement
	rs, err := tx.Query(ctx, c.SQL, pgx.QueryExecModeDescribeExec)
	if err != nil {
		return fail(err)
	}
	defer rs.Close()
	fds := rs.FieldDescriptions()
	cols := make([]string, 0, len(fds))
	for i, f := range fds {
		if i >= customMaxCols {
			break
		}
		cols = append(cols, f.Name)
	}
	vi := -1
	if c.Rule == "value" {
		vi = valueIndex(fds, c.Value)
		if vi < 0 && len(fds) > 0 {
			rs.Close()
			return fail(fmt.Errorf("the value column %q is not among the columns the check returns (%s)", c.Value, strings.Join(cols, ", ")))
		}
	}
	keep := queryText == "" || queryText == "full"
	var cells [][]any
	var value *float64
	n := 0
	for rs.Next() {
		vals, err := rs.Values()
		if err != nil {
			rs.Close()
			return fail(err)
		}
		if n == 0 && vi >= 0 {
			v, ok, err := numberOf(vals[vi])
			if err != nil {
				rs.Close()
				return fail(fmt.Errorf("the value column %q: %w", fds[vi].Name, err))
			}
			if ok {
				value = &v
			}
		}
		if keep && n < customMaxRows {
			row := make([]any, 0, len(cols))
			for i := range cols {
				row = append(row, cellOf(vals[i]))
			}
			cells = append(cells, row)
		}
		n++
	}
	if err := rs.Err(); err != nil {
		return fail(err)
	}
	if len(fds) == 0 {
		return fail(errors.New("the statement returns no columns: a check is a SELECT (or a statement with RETURNING rows)"))
	}
	res = customResult{RowCount: n, Columns: cols, Kept: keep, Cells: cells}
	if keep && cells == nil {
		res.Cells = [][]any{}
	}
	switch {
	case !keep:
		res.Note = "rows not kept: query_text is " + queryText
	case n > customMaxRows:
		res.Note = fmt.Sprintf("the first %d of %d rows kept", customMaxRows, n)
	}
	if c.Rule == "rows" {
		v := float64(n)
		value = &v
	} else if value == nil {
		if res.Note != "" {
			res.Note += "; "
		}
		if n == 0 {
			res.Note += "no row: nothing to judge"
		} else {
			res.Note += "the value is NULL: nothing to judge"
		}
	}
	res.Value = value
	res.Status = judge(value, c.Compare, c.Warning, c.Critical)
	return res
}

// valueIndex finds the value column: the named one, else a column named value, else the first; -1 = the named
// one is absent.
func valueIndex(fds []pgconn.FieldDescription, name string) int {
	if name != "" {
		for i, f := range fds {
			if f.Name == name {
				return i
			}
		}
		return -1
	}
	for i, f := range fds {
		if f.Name == "value" {
			return i
		}
	}
	if len(fds) > 0 {
		return 0
	}
	return -1
}

// judge applies the thresholds: critical first, then warning; no value or no threshold reached = ok.
func judge(v *float64, cmp string, warn, crit *float64) string {
	if v == nil {
		return "ok"
	}
	hit := func(t *float64) bool {
		if t == nil {
			return false
		}
		switch cmp {
		case ">=":
			return *v >= *t
		case "<":
			return *v < *t
		case "<=":
			return *v <= *t
		case "=":
			return *v == *t
		case "!=":
			return *v != *t
		default:
			return *v > *t
		}
	}
	switch {
	case hit(crit):
		return "critical"
	case hit(warn):
		return "warning"
	}
	return "ok"
}

// numberOf reads a value cell as a number; ok false = NULL.
func numberOf(v any) (f float64, ok bool, err error) {
	switch x := v.(type) {
	case nil:
		return 0, false, nil
	case int16:
		return float64(x), true, nil
	case int32:
		return float64(x), true, nil
	case int64:
		return float64(x), true, nil
	case int:
		return float64(x), true, nil
	case uint32:
		return float64(x), true, nil
	case uint64:
		return float64(x), true, nil
	case float32:
		return finite(float64(x))
	case float64:
		return finite(x)
	case bool:
		if x {
			return 1, true, nil
		}
		return 0, true, nil
	case pgtype.Numeric:
		if !x.Valid {
			return 0, false, nil
		}
		if x.NaN || x.InfinityModifier != pgtype.Finite {
			return 0, false, errors.New("the value is NaN or infinite")
		}
		fv, err := x.Float64Value()
		if err != nil {
			return 0, false, err
		}
		return fv.Float64, fv.Valid, nil
	case time.Duration:
		return x.Seconds(), true, nil
	case pgtype.Interval:
		if !x.Valid {
			return 0, false, nil
		}
		// a month as 30 days, a day as 24 hours (the server's own justify rule)
		return float64(x.Microseconds)/1e6 + float64(x.Days)*86400 + float64(x.Months)*30*86400, true, nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false, fmt.Errorf("%q is not a number", capText(x, 40))
		}
		return f, true, nil
	}
	return 0, false, fmt.Errorf("a %T is not a number", v)
}

// finite refuses NaN and the infinities (a threshold cannot judge them, and the payload's JSON cannot carry them).
func finite(f float64) (float64, bool, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false, fmt.Errorf("the value is %v: not a finite number", f)
	}
	return f, true, nil
}

// intervalText writes an interval as PostgreSQL's default style does ("1 year 2 mons 3 days 04:05:06.5").
func intervalText(x pgtype.Interval) string {
	var parts []string
	if y, mo := x.Months/12, x.Months%12; y != 0 || mo != 0 {
		if y != 0 {
			parts = append(parts, fmt.Sprintf("%d year%s", y, plural(int64(y))))
		}
		if mo != 0 {
			parts = append(parts, fmt.Sprintf("%d mon%s", mo, plural(int64(mo))))
		}
	}
	if x.Days != 0 {
		parts = append(parts, fmt.Sprintf("%d day%s", x.Days, plural(int64(x.Days))))
	}
	if us := x.Microseconds; us != 0 || len(parts) == 0 {
		sign := ""
		if us < 0 {
			sign, us = "-", -us
		}
		h, m := us/3600e6, us/60e6%60
		s := float64(us%60e6) / 1e6
		t := fmt.Sprintf("%s%02d:%02d:%02d", sign, h, m, int64(s))
		if frac := us % 1e6; frac != 0 {
			t += strings.TrimRight(fmt.Sprintf(".%06d", frac), "0")
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, " ")
}

func plural(n int64) string {
	if n == 1 || n == -1 {
		return ""
	}
	return "s"
}

// cellOf turns a result cell into a JSON value: numbers and booleans as they are, everything else as text, masked
// (a password in a connection string or an ALTER ROLE) and capped.
func cellOf(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool, int16, int32, int64, int, uint32, uint64:
		return x
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return strconv.FormatFloat(float64(x), 'g', -1, 32)
		}
		return x
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return strconv.FormatFloat(x, 'g', -1, 64)
		}
		return x
	case pgtype.Numeric:
		if !x.Valid {
			return nil
		}
		if f, err := x.Float64Value(); err == nil && f.Valid && !x.NaN && x.InfinityModifier == pgtype.Finite && x.Exp >= -15 && bigFits(x.Int) {
			return f.Float64
		}
		b, err := x.MarshalJSON()
		if err != nil {
			return nil
		}
		return capText(strings.Trim(string(b), `"`), customMaxCell)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case [16]byte: // a uuid
		return fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])
	case pgtype.Interval:
		if !x.Valid {
			return nil
		}
		return intervalText(x)
	case []byte:
		return capText(`\x`+hex.EncodeToString(x), customMaxCell)
	case string:
		return capText(maskText(x), customMaxCell)
	case netip.Prefix:
		if x.IsSingleIP() {
			return x.Addr().String()
		}
		return x.String()
	case fmt.Stringer:
		return capText(maskText(x.String()), customMaxCell)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return capText(fmt.Sprint(v), customMaxCell)
	}
	return capText(maskText(string(b)), customMaxCell)
}

// bigFits keeps a numeric whose digits a float64 holds exactly (up to 15 significant digits) as a JSON number.
func bigFits(i *big.Int) bool {
	if i == nil {
		return true
	}
	return len(new(big.Int).Abs(i).String()) <= 15
}

// capText cuts s to n characters (runes).
func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
