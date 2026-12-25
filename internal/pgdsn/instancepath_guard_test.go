package pgdsn

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// serverConnect is one place the product opens a PostgreSQL connection through this package or plans.Connect: how
// many calls stand there, and the path its connection reads under.
type serverConnect struct {
	calls int
	why   string
}

const (
	whyInstance   = "a monitored server, pgvigil's own reads: ConnectInstance sends InstancePath and reads it back"
	whyRepository = "pgvigil's repository (or the demo's own cluster), not a monitored server"
	whyStatement  = "a monitored server where an application's statement is planned under the login's own path; " +
		"pgvigil's own reads there go through ReadPinned or a transaction pinned for itself alone (PinLocal)"
)

// serverConnects is every such place, keyed file:function:call. A connect added later, moved, or given another form
// is a difference this row names, so a connection to a monitored server cannot be opened without its path being
// decided here.
var serverConnects = map[string]serverConnect{
	// pgvigil's repository, its owner's install and drop, the demo's own cluster
	"cmd/pgvigil/demo.go:runDemo:pgdsn.NewPool":                   {1, whyRepository},
	"cmd/pgvigil/install.go:connectString:pgdsn.Connect":          {1, whyRepository},
	"cmd/pgvigil/install.go:dropPreflight:pgdsn.Connect":          {1, whyRepository},
	"cmd/pgvigil/install.go:sameRepository:pgdsn.Connect":         {1, whyRepository},
	"cmd/pgvigil/install.go:connectMaint:pgdsn.Connect":           {1, whyRepository},
	"cmd/pgvigil/install.go:dropRepository:pgdsn.Connect":         {1, whyRepository},
	"cmd/pgvigil/report.go:readRepository:pgdsn.Connect":          {1, whyRepository},
	"cmd/pgvigil/rewrite.go:rewriteStored:pgdsn.Connect":          {1, whyRepository},
	"cmd/pgvigil/storegate.go:serveReady:pgdsn.Connect":           {1, whyRepository},
	"cmd/pgvigil/serve.go:runServe:pgdsn.NewPool":                 {1, whyRepository},
	"cmd/pgvigil/tag.go:runTag:pgdsn.Connect":                     {1, whyRepository},
	"internal/alerts/alerts.go:pxpool:pgdsn.NewPool":              {1, whyRepository},
	"internal/collect/heartbeat.go:StartHeartbeat:pgdsn.NewPool":  {1, whyRepository},
	"internal/collect/heartbeat.go:Watchdog:pgdsn.NewPool":        {1, whyRepository},
	"internal/cq/worker.go:Run:pgdsn.NewPool":                     {1, whyRepository},
	"internal/cq/worker.go:listen:pgdsn.Connect":                  {1, whyRepository},
	"internal/dbadash/import.go:openImportStore:pgdsn.NewPool":    {1, whyRepository},
	"internal/dbadash/run.go:OpenStore:pgdsn.NewPool":             {1, whyRepository},
	"internal/demo/pgbin.go:StartCluster:pgdsn.Connect":           {1, whyRepository},
	"internal/export/session.go:connect:pgdsn.Connect":            {1, whyRepository},
	"internal/export/session.go:connectDoor:pgdsn.Connect":        {1, whyRepository},
	"internal/mcp/investigate.go:connect:pgdsn.Connect":           {1, whyRepository + " (the agent's own login: its investigation requests and their LISTEN)"},
	"internal/mcp/reader.go:CheckReader:pgdsn.Connect":            {1, whyRepository},
	"internal/mcp/reader.go:CheckLogin:pgdsn.Connect":             {1, whyRepository},
	"internal/repo/repo.go:Open:pgdsn.NewPool":                    {1, whyRepository},
	"internal/reportmail/deliver.go:Run:pgdsn.NewPool":            {1, whyRepository},
	"internal/reportmail/deliver.go:OnceDSN:pgdsn.NewPool":        {1, whyRepository},
	"internal/sched/sched.go:callRepo:pgdsn.Connect":              {1, whyRepository},
	"internal/web/actions.go:NewActions:pgdsn.NewPool":            {1, whyRepository},
	"internal/web/actions_verify.go:SweepVerifies:pgdsn.Connect":  {1, whyRepository + " (the repository pool's own configuration)"},
	"internal/web/actions_verify.go:MSSQLVerifyRun:pgdsn.Connect": {1, whyRepository + " (the repository pool's own configuration)"},
	"internal/web/demodoor.go:newDemoDoor:pgdsn.NewPool":          {1, whyRepository},
	"internal/web/q_migrate.go:importPool:pgdsn.NewPool":          {1, whyRepository},
	"internal/web/q_requests.go:SetQueue:pgdsn.NewPool":           {1, whyRepository},
	"internal/web/q_requests.go:listen:pgdsn.Connect":             {1, whyRepository},
	"internal/web/reportrole.go:check:pgdsn.Connect":              {1, whyRepository},
	"internal/web/web.go:Open:pgdsn.NewPool":                      {1, whyRepository},
	// a monitored server, read with no catalog or by the login's own path for a statement not pgvigil's
	"internal/collect/pgbouncer.go:RunInstance:pgdsn.Connect":  {1, "PgBouncer's admin console: SHOW commands, no catalog and no search_path"},
	"internal/collect/custom.go:customConnect:pgdsn.Connect":   {1, "a DBA's own checks under the login's path, opened only while customUnderInstancePath is false; pgvigil's own read there (customRights) stays on the instance's connection"},
	"internal/plans/explain.go:Connect:pgdsn.Connect":          {1, whyStatement + " (plans.Connect itself: each of its callers is a row - Explain, Hypo, ExplainAnalyze)"},
	"internal/plans/explain.go:Explain:plans.Connect":          {1, whyStatement + " (the check, serve's rights read, pinned with PinLocal; the login's path again with LoginPathLocal before PREPARE and EXPLAIN)"},
	"internal/plans/suggest.go:Hypo:plans.Connect":             {1, whyStatement + " (the check and hypopg's schema read pinned with PinLocal; the login's path again with LoginPathLocal before PREPARE, hypopg_create_index and EXPLAIN)"},
	"internal/advisor/advisor.go:Run:pgdsn.Connect":            {1, whyStatement},
	"internal/actions/explain.go:ExplainAnalyze:plans.Connect": {2, whyStatement},
	"internal/web/q_customreports.go:runPGSized:pgdsn.Connect": {1, "a DBA's own report SQL (custom reports; the agent door's run_select through storeselect.go) under the login's own path, on an instance or the repository; pgvigil's own refusal read before it pinned for itself alone (PinLocal, LoginPathLocal)"},
	// a monitored server, pgvigil's own reads: the fixed path
	"internal/collect/collect.go:Connect:pgdsn.ConnectInstance":                  {1, whyInstance},
	"internal/collect/heartbeat.go:connectCounted:pgdsn.ConnectInstance":         {1, whyInstance + " (every per-database read of the collector: amcheck, extensions, functions, indexes, roles, schema, tables, vacuum and the rest)"},
	"internal/collect/jobs_actions.go:jobConn:pgdsn.ConnectInstance":             {1, whyInstance + " (a job action's checks and its statement: pg_catalog's views, cron's and pgagent's tables by their schema)"},
	"internal/actions/actions.go:connect:pgdsn.ConnectInstance":                  {1, whyInstance},
	"internal/web/actions.go:superusers:pgdsn.ConnectInstance":                   {1, whyInstance},
	"internal/web/q_community.go:pgChecks:pgdsn.ConnectInstance":                 {1, whyInstance},
	"internal/web/q_community.go:pgExtSchema:pgdsn.ConnectInstance":              {1, whyInstance},
	"internal/web/q_instances_admin.go:testConnectionList:pgdsn.ConnectInstance": {1, whyInstance + " (Test connection meets what the collector will)"},
	"internal/web/q_instances_rights.go:readRights:pgdsn.ConnectInstance":        {1, whyInstance},
}

// TestEveryServerConnectIsListed walks every non-test Go file of the module and finds each call of pgdsn.Connect,
// pgdsn.NewPool, pgdsn.ConnectInstance and plans.Connect (by the import's own name in that file); the set found must
// equal serverConnects, call for call.
func TestEveryServerConnectIsListed(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found, bad, err := findServerConnects(root)
	if err != nil {
		t.Fatal(err)
	}
	var diffs []string
	diffs = append(diffs, bad...)
	for k, n := range found {
		want, ok := serverConnects[k]
		switch {
		case !ok:
			diffs = append(diffs, "not listed: "+k+" ("+strconv.Itoa(n)+" call(s)): decide its path and list it")
		case want.calls != n:
			diffs = append(diffs, k+": "+strconv.Itoa(n)+" call(s), listed "+strconv.Itoa(want.calls))
		}
	}
	for k, want := range serverConnects {
		if _, ok := found[k]; !ok {
			diffs = append(diffs, "listed and not found: "+k+" ("+want.why+")")
		}
	}
	sort.Strings(diffs)
	for _, d := range diffs {
		t.Errorf("%s", d)
	}
	if len(diffs) > 0 {
		t.Logf("found %d connect places", len(found))
	}
}

// TestGuardWalkerReadsPlants: the walker over testdata/guardplant, a file that takes pgdsn.Connect as a value at
// package level, imports plans with '.', and uses the driver's ConnectConfig as a value: each is a finding. And a
// file at internal/plans under it, in package plans, that names its own Connect bare - a call in a function and a value
// at package level, each a finding as plans.Connect - beside a field, a method and a composite key named Connect,
// which are not uses of it.
func TestGuardWalkerReadsPlants(t *testing.T) {
	found, bad, err := findServerConnects(filepath.Join("testdata", "guardplant"))
	if err != nil {
		t.Fatal(err)
	}
	if found["plant.go:(package level):pgdsn.Connect"] != 1 {
		t.Errorf("a package-level pgdsn.Connect value not found: found %v", found)
	}
	inPlans := map[string]int{}
	for k, n := range found {
		if strings.HasPrefix(k, "internal/plans/") {
			inPlans[k] = n
		}
	}
	if want := map[string]int{"internal/plans/plant.go:open:plans.Connect": 1, "internal/plans/plant.go:(package level):plans.Connect": 1}; len(inPlans) != len(want) ||
		inPlans["internal/plans/plant.go:open:plans.Connect"] != 1 || inPlans["internal/plans/plant.go:(package level):plans.Connect"] != 1 {
		t.Errorf("package plans' own Connect named bare: found %v, want %v", inPlans, want)
	}
	// a local variable named Connect (plant.go's local) and a package under internal/plans with its own Connect
	// (plans/sub) are no use of plans' Connect: no key of theirs
	for k := range inPlans {
		if strings.Contains(k, ":local:") || strings.HasPrefix(k, "internal/plans/sub/") {
			t.Errorf("counted as a use of plans' Connect: %s (%d)", k, inPlans[k])
		}
	}
	for _, want := range []string{"plant.go: github.com/aachaemenes/pgvigil/internal/plans imported with '.'", "plant.go:open: github.com/jackc/pgx/v5.ConnectConfig outside internal/pgdsn"} {
		ok := false
		for _, b := range bad {
			if strings.HasPrefix(b, want) {
				ok = true
			}
		}
		if !ok {
			t.Errorf("no finding %q: findings %q", want, bad)
		}
	}
}

// findServerConnects walks the Go files under root (tests and testdata, vendor, node_modules and .git left out) and
// counts each use of a watched connect - a call or a value, in a function or at package level (keyed '(package
// level)') - keyed file:function:package.name. In package plans its own Connect is named without a selector: each such
// use (not a selector's name, a declaration's, a field's or a composite key's) is keyed as plans.Connect too, so plans'
// own callers are rows as another package's are. bad lists what it refuses: a watched package imported with '.' (its
// uses cannot be read), and a use of the driver's own connect outside internal/pgdsn.
func findServerConnects(root string) (map[string]int, []string, error) {
	var bad []string
	watched := map[string]map[string]bool{
		"github.com/aachaemenes/pgvigil/internal/pgdsn": {"Connect": true, "NewPool": true, "ConnectInstance": true},
		"github.com/aachaemenes/pgvigil/internal/plans": {"Connect": true},
	}
	driver := map[string]map[string]bool{
		"github.com/jackc/pgx/v5":         {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true},
		"github.com/jackc/pgx/v5/pgconn":  {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true},
		"github.com/jackc/pgx/v5/pgxpool": {"New": true, "NewWithConfig": true},
	}
	found := map[string]int{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		inHelper := strings.HasPrefix(rel, "internal/pgdsn/")
		local := map[string]string{} // the file's name for a watched or driver package -> its import path
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			if watched[p] == nil && driver[p] == nil {
				continue
			}
			name := p[strings.LastIndex(p, "/")+1:]
			if name == "v5" { // the module's major-version element: the package itself is pgx
				name = "pgx"
			}
			if im.Name != nil {
				name = im.Name.Name
			}
			if name == "." {
				bad = append(bad, rel+": "+p+" imported with '.': its uses cannot be read")
				continue
			}
			local[name] = p
		}
		// inside package plans its own Connect is named bare, never through a selector: each such use is counted as
		// plans.Connect, as a use from another package is
		inPlans := strings.HasPrefix(rel, "internal/plans/") && !strings.Contains(strings.TrimPrefix(rel, "internal/plans/"), "/")
		if len(local) == 0 && !inPlans {
			return nil
		}
		notUse := map[*ast.Ident]bool{} // a name that is not a use of plans' Connect: a selector's, a declaration's, a key's
		if inPlans {
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					notUse[x.Sel] = true
				case *ast.FuncDecl:
					notUse[x.Name] = true
				case *ast.Field:
					for _, id := range x.Names {
						notUse[id] = true
					}
				case *ast.KeyValueExpr:
					if id, ok := x.Key.(*ast.Ident); ok {
						notUse[id] = true
					}
				}
				return true
			})
		}
		for _, decl := range f.Decls {
			where := "(package level)"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				where = fd.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && inPlans && id.Name == "Connect" && !notUse[id] &&
					(id.Obj == nil || id.Obj.Kind == ast.Fun) {
					found[rel+":"+where+":plans.Connect"]++
					return true
				}
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				p, ok := local[id.Name]
				if !ok {
					return true
				}
				pkg := p[strings.LastIndex(p, "/")+1:]
				switch {
				case watched[p][sel.Sel.Name]:
					found[rel+":"+where+":"+pkg+"."+sel.Sel.Name]++
				case driver[p][sel.Sel.Name] && !inHelper:
					bad = append(bad, rel+":"+where+": "+p+"."+sel.Sel.Name+" outside internal/pgdsn (connect through pgdsn)")
				}
				return true
			})
		}
		return nil
	})
	return found, bad, err
}
