// Command pgvigil is the collector: it polls PostgreSQL instances on a schedule
// and writes what it finds into the pgvigil repository database.
//
//	pgvigil run      -config pgvigil.yaml            run every scheduled collection until stopped
//	pgvigil collect  -config pgvigil.yaml -once instance [-instance name]
//	pgvigil migrate  -config pgvigil.yaml            apply the repository schema
//	pgvigil alerts   -config pgvigil.yaml            one pass of the alert channels (the alerts: list)
//	pgvigil serve    -config pgvigil.yaml [-listen 127.0.0.1:8080] [-tls-cert f -tls-key f]   web UI and JSON API (read only)
//	pgvigil user     <add|passwd|enable|disable|remove|list> -config pgvigil.yaml [name]        the UI's logins
//	pgvigil cert     [-hosts a,b] [-out dir]                                                 a self-signed TLS pair
//	pgvigil demo     [-config f | -pgbin dir] [-serve]                                        seed (and serve) the demo fleet
//	pgvigil roles                                                                            the CREATE ROLE script
//	pgvigil purge    -config pgvigil.yaml [-days 30] [-dry-run]                            the repository's retention, as its owner
//	pgvigil tag      -config pgvigil.yaml [-reset] <instance> [key=value[,value...]] [-key] [key]   fix an instance's tags in the repository
//	pgvigil install   [-bin p] [-config p] [-user a] [-no-start]                             the collector as a service (systemd / Windows)
//	pgvigil uninstall [-bin p] [-config p] [-user a] [-purge]
//	pgvigil mcp       [-dsn env:PGVIGIL_MCP_DSN] [-config pgvigil.yaml]                   read-only MCP tools on stdio (reader login)
//	pgvigil version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/aachaemenes/pgvigil/internal/alerts"
	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/dbadash"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/aachaemenes/pgvigil/internal/sched"
)

// version is set by the build (-ldflags "-X main.version=...").
var version = "dev"

func main() { os.Exit(run(os.Args[1:])) }

// run returns the process exit code: 0 ok, 1 a failure, 2 a usage error, 3 a configuration error.
// Deferred cleanup (the signal context) runs before os.Exit this way.
func run(args []string) int {
	if len(args) < 1 {
		usage()
		return 2
	}
	if handled, code := maybeRunAsService(args); handled { // Windows: `run` under the service control manager
		return code
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch args[0] {
	case "version":
		fmt.Println(versionLine())
	case "migrate":
		err = runMigrate(ctx, log, args[1:])
	case "collect":
		err = runCollect(ctx, log, args[1:])
	case "run":
		err = runScheduler(ctx, log, args[1:])
	case "alerts":
		err = runAlerts(ctx, log, args[1:])
	case "roles":
		err = runRoles(args[1:])
	case "serve":
		err = runServe(ctx, log, args[1:])
	case "user":
		err = runUser(ctx, log, args[1:])
	case "cert":
		err = runCert(args[1:])
	case "demo":
		err = runDemo(ctx, log, args[1:])
	case "purge":
		err = runPurge(ctx, log, args[1:])
	case "tag":
		err = runTag(ctx, args[1:])
	case "install":
		err = runInstall(log, args[1:])
	case "uninstall":
		err = runUninstall(log, args[1:])
	case "mcp":
		err = runMCP(ctx, log, args[1:])
	default:
		usage()
		return 2
	}
	if err != nil {
		log.Error("pgvigil failed", "err", err)
		var ec interface{ ExitCode() int }
		if errors.As(err, &ec) {
			return ec.ExitCode() // 3: a configuration error, which a service manager must not retry
		}
		return 1
	}
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: pgvigil <run|collect|alerts|migrate|roles|serve|user|cert|demo|purge|tag|install|uninstall|mcp|version> [-config file] [-once collection] [-instance name]")
}

// loadConfig reads the config for the repository commands; needInstance is the collector
// commands' rule (collect, run), not migrate's: a host that only serves the UI lists no instance
// and still migrates its repository.
func loadConfig(args []string, needInstance bool) (*config.Config, *flag.FlagSet, error) {
	fs := flag.NewFlagSet("pgvigil", flag.ContinueOnError)
	path := fs.String("config", "pgvigil.yaml", "path to the configuration file")
	once := fs.String("once", "", "collection to run once (collect only)")
	inst := fs.String("instance", "", "limit to one configured instance (collect only)")
	rw := fs.String("rewrite", "", "rewrite one stored instance's text under -query-text and -mask-settings (migrate only)")
	rwQT := fs.String("query-text", "", "the settings -rewrite rewrites under: full, normalized or none (migrate only)")
	rwMS := fs.String("mask-settings", "", "the settings -rewrite rewrites under: on or off (migrate only)")
	if err := fs.Parse(args); err != nil {
		return nil, nil, err
	}
	if !needInstance && ((*rw != "" && (*rwQT == "" || *rwMS == "")) || (*rw == "" && (*rwQT != "" || *rwMS != ""))) {
		return nil, nil, &usageError{fmt.Errorf("-rewrite takes both -query-text and -mask-settings")}
	}
	if needInstance && (*rw != "" || *rwQT != "" || *rwMS != "") {
		return nil, nil, &usageError{fmt.Errorf("-rewrite, -query-text and -mask-settings are migrate's flags")}
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return nil, nil, &configError{err}
	}
	if needInstance && len(cfg.Instances) == 0 {
		return nil, nil, &configError{fmt.Errorf("config %s: at least one instance is required", *path)}
	}
	if err := checkCollectionNames(cfg); err != nil {
		return nil, nil, &configError{fmt.Errorf("config %s: %w", *path, err)}
	}
	// the custom: list (task 61): read from the same file, validated against the instances, the list the custom collection runs
	if err := collect.LoadCustomChecks(*path, cfg.Instances); err != nil {
		return nil, nil, &configError{fmt.Errorf("config %s: %w", *path, err)}
	}
	cfg.Flags.Once = *once
	cfg.Flags.Instance = *inst
	cfg.Flags.Rewrite = config.Instance{Name: *rw, QueryText: *rwQT, MaskSettings: *rwMS}
	return cfg, fs, nil
}

func runMigrate(ctx context.Context, log *slog.Logger, args []string) error {
	cfg, _, err := loadConfig(args, false)
	if err != nil {
		return err
	}
	r, err := repo.Open(ctx, cfg.Repository.DSN())
	if err != nil {
		return err
	}
	defer r.Close()
	// a collector or a web process (serve) of a release before v0.3.2 writes in that release's form what migrate
	// rewrites: none may be connected when it starts, and lateWriters reads at its end the sessions again and every
	// instance written since this start read (oldwriter.go)
	since, err := r.Now(ctx)
	if err != nil {
		return fmt.Errorf("the repository's clock: %w", err)
	}
	old, err := r.OlderWriters(ctx)
	if err != nil {
		return fmt.Errorf("the older-release sessions (pg_stat_activity): %w", err)
	}
	if len(old) > 0 {
		return fmt.Errorf("migrate refused, nothing changed: an older pgvigil is connected to this repository - %s; stop it (its pgvigil service, or its web process), then run migrate again",
			writerList(old))
	}
	n, err := r.Migrate(ctx)
	if err != nil {
		return err
	}
	log.Info("repository schema is current", "applied", n)
	// what the store already holds, rewritten to each instance's query_text and mask_settings (v0.3.2)
	rwErr := rewriteStored(ctx, os.Stdout, cfg.Repository.DSN(), cfg)
	migrateEnd(ctx)
	return errors.Join(rwErr, lateWriters(ctx, r, since))
}

func runCollect(ctx context.Context, log *slog.Logger, args []string) error {
	cfg, _, err := loadConfig(args, true)
	if err != nil {
		return err
	}
	if cfg.Flags.Once == "" {
		return fmt.Errorf("collect needs -once <collection>; known: %v", collect.Names())
	}
	if _, ok := collect.Get(cfg.Flags.Once); !ok {
		return fmt.Errorf("unknown collection %q; known: %v", cfg.Flags.Once, collect.Names())
	}
	// everything that can be wrong in the arguments fails here, before any connection
	var targets []config.Instance
	for _, in := range cfg.Instances {
		if cfg.Flags.Instance == "" || in.Name == cfg.Flags.Instance {
			targets = append(targets, in)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("no configured instance named %q", cfg.Flags.Instance)
	}
	r, err := repo.Open(ctx, cfg.Repository.DSN())
	if err != nil {
		return err
	}
	defer r.Close()
	if err := storeReady(ctx, r, targets); err != nil {
		return err
	}
	failed := 0
	for _, in := range targets {
		res := collect.RunOnce(ctx, log, r, in, cfg.Flags.Once)
		if res.Err != nil {
			failed++
			log.Error("collection failed", "instance", in.Name, "collection", cfg.Flags.Once, "err", res.Err)
			continue
		}
		fmt.Printf("%s %s: %d row(s) in %s%s\n", in.Name, cfg.Flags.Once, res.Rows, res.Duration, res.Note)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d instance(s) failed", failed, len(targets))
	}
	return nil
}

// checkCollectionNames rejects a schedules: or disabled: entry that names no
// collection; the config package cannot import collect, so the check lives here.
func checkCollectionNames(cfg *config.Config) error {
	known := map[string]bool{}
	for _, n := range collect.Names() {
		known[n] = true
	}
	for n := range cfg.Schedules {
		if !known[n] {
			return fmt.Errorf("schedules: unknown collection %q; known: %v", n, collect.Names())
		}
	}
	for _, in := range cfg.Instances {
		for n := range in.Schedules {
			if !known[n] {
				return fmt.Errorf("instance %q schedules: unknown collection %q; known: %v", in.Name, n, collect.Names())
			}
		}
		for _, n := range in.Disabled {
			if !known[n] {
				return fmt.Errorf("instance %q disabled: unknown collection %q; known: %v", in.Name, n, collect.Names())
			}
		}
	}
	return nil
}

func runScheduler(ctx context.Context, log *slog.Logger, args []string) error {
	cfg, fs, err := loadConfig(args, true)
	if err != nil {
		return err
	}
	// the alerts: list (task 60): the sender runs beside the scheduler as alerts_dsn (a login IN ROLE pgvigil_alerter), else the repository's dsn
	ast, err := alerts.LoadFile(fs.Lookup("config").Value.String())
	if err != nil {
		return &configError{err}
	}
	alertsDSN := ast.DSN()
	if alertsDSN == "" {
		alertsDSN = cfg.Repository.DSN()
	}
	r, err := repo.Open(ctx, cfg.Repository.DSN())
	if err != nil {
		return err
	}
	defer r.Close()
	if err := storeReady(ctx, r, cfg.Instances); err != nil {
		return err
	}
	go func() {
		if err := dbadash.Run(ctx, log, cfg.Repository.DSN(), cfg.DBADash); err != nil {
			log.Warn("dbadash door stopped", "err", err)
		}
	}()
	go func() {
		if err := alerts.Run(ctx, log, alertsDSN, ast.Channels); err != nil {
			log.Warn("alert loop stopped", "err", err)
		}
	}()
	return sched.Run(ctx, log, r, cfg)
}
