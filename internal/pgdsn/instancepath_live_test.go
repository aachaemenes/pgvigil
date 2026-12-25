package pgdsn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// pathLab is a throwaway database on the server PGVIGIL_CPATH_DSN names (a superuser's keyword string on a server
// of the run's own): a monitoring login (pg_monitor and nothing more), the database's owner (the application), and
// in the database a planted view public.pg_class whose rows raise 'PLANT', the database's own search_path
// 'public, app, pg_catalog' and the application's table app.orders. Every role and the database carry the run's key
// and are dropped at the test's end.
type pathLab struct {
	admin            *pgx.ConnConfig
	db, mon, app, pw string
}

func newPathLab(t *testing.T) *pathLab {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_CPATH_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_CPATH_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_CPATH_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	l := &pathLab{admin: admin, db: "pcp_" + key, mon: "pcp_mon_" + key, app: "pcp_app_" + key, pw: "pcp" + key}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	l.exec(ctx, t, "", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, l.mon, l.pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, l.app, l.pw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, l.db, l.app))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		l.exec(ctx, t, "", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, l.db),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, l.mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, l.app))
	})
	l.exec(ctx, t, l.db,
		fmt.Sprintf(`SET ROLE %s`, l.app),
		`CREATE FUNCTION public.pcp_plant() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.pg_class (a view) ran as %', current_user; END $$`,
		`CREATE VIEW public.pg_class AS SELECT * FROM pg_catalog.pg_class WHERE public.pcp_plant()`,
		`GRANT SELECT ON public.pg_class TO PUBLIC`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.orders (id int PRIMARY KEY, total numeric)`,
		`INSERT INTO app.orders SELECT g, g FROM generate_series(1, 100) g`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA app TO %s`, l.mon),
		fmt.Sprintf(`GRANT SELECT ON app.orders TO %s`, l.mon),
		`RESET ROLE`,
		fmt.Sprintf(`ALTER DATABASE %s SET search_path = public, app, pg_catalog`, l.db))
	return l
}

func (l *pathLab) exec(ctx context.Context, t *testing.T, db string, stmts ...string) {
	t.Helper()
	cfg := l.admin.Copy()
	if db != "" {
		cfg.Database = db
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("the lab's admin connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatalf("the lab: %s: %v", s, err)
		}
	}
}

// monDSN is the monitoring login's keyword string for the lab's database, with extra appended.
func (l *pathLab) monDSN(extra string) string {
	return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable %s",
		l.admin.Host, l.admin.Port, l.mon, l.pw, l.db, extra)
}

func readPath(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (string, error) {
	var p string
	err := q.QueryRow(ctx, `SELECT pg_catalog.current_setting('search_path')`).Scan(&p)
	return p, err
}

// TestInstancePathLive: a ConnectInstance session reads InstancePath and its bare read of pg_class never reaches the
// planted view, whatever the database, the login's role setting or the string itself names; ReadPinned's read is
// pinned the same way while the connection's own path - the one an application's statement is resolved by - stays
// as the login's.
func TestInstancePathLive(t *testing.T) {
	l := newPathLab(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	roleSet := fmt.Sprintf(`ALTER ROLE %s IN DATABASE %s SET search_path = public, pg_catalog`, l.mon, l.db)
	roleReset := fmt.Sprintf(`ALTER ROLE %s IN DATABASE %s RESET search_path`, l.mon, l.db)

	cases := []struct{ name, extra, before, after string }{
		{"the database's own path", "", "", ""},
		{"the role's own path in the database", "", roleSet, roleReset},
		{"a search_path key in the string", "search_path='public, pg_catalog'", "", ""},
		{"a search_path in the string's options", "options='-c search_path=public,pg_catalog'", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.before != "" {
				l.exec(ctx, t, "", c.before)
				defer l.exec(ctx, t, "", c.after)
			}
			cfg, err := Parse(l.monDSN(c.extra), "the row's dsn")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			// The startup value must win in every case (a startup parameter is set at the client's level, above the
			// database's and the role's settings, and the packet's own key after the options' switches), so a
			// refusal here - the read-back's included - is this row failing, never a pass.
			conn, err := ConnectInstance(ctx, cfg)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer func() { _ = conn.Close(ctx) }()
			p, err := readPath(ctx, conn)
			if err != nil {
				t.Fatalf("read the path: %v", err)
			}
			if p != InstancePath {
				t.Errorf("the session's search_path reads %q, want %q", p, InstancePath)
			}
			var n int
			if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class`).Scan(&n); err != nil {
				t.Errorf("a bare read of pg_class: %v", err)
			}
			t.Logf("search_path %q, pg_class rows %d", p, n)
		})
	}

	t.Run("ReadPinned keeps the login's path for the application's statement", func(t *testing.T) {
		cfg, err := Parse(l.monDSN(""), "the row's dsn")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		conn, err := Connect(ctx, cfg)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		var inside string
		var n int
		err = ReadPinned(ctx, conn, func(tx pgx.Tx) error {
			var err error
			if inside, err = readPath(ctx, tx); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM pg_class`).Scan(&n)
		})
		if err != nil {
			t.Errorf("ReadPinned's bare read of pg_class: %v", err)
		}
		if inside != InstancePath {
			t.Errorf("inside ReadPinned the search_path reads %q, want %q", inside, InstancePath)
		}
		after, err := readPath(ctx, conn)
		if err != nil {
			t.Fatalf("read the path after: %v", err)
		}
		if after != "public, app, pg_catalog" {
			t.Errorf("after ReadPinned the connection's search_path reads %q, want the login's own %q", after, "public, app, pg_catalog")
		}
		var orders int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM orders`).Scan(&orders); err != nil {
			t.Errorf("the application's unqualified table app.orders under the login's path: %v", err)
		}
		t.Logf("inside %q, after %q, pg_class rows %d, orders rows %d", inside, after, n, orders)
	})
}
