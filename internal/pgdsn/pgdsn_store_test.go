package pgdsn

// The refusal's cures on a server (PGVIGIL_DSNWORDS_SERVER_DSN, a login that may create a role and a database): each
// string the rule refuses is refused in its words, and the same string with its characters percent-encoded connects
// as the login, to the database and with the setting it names.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// dsnWordsSkip skips the row, or fails it where the run says the connection-string rows must run: CI's test step
// sets PGVIGIL_DSNWORDS_REQUIRED beside the server they need, and without -v a skipped row prints ok.
func dsnWordsSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

// The cure of a password is proven only where the server checks the password: each cured string's parsed password
// is the one the login was made with, and the same login with a wrong password is refused (28P01) - a server that
// lets a wrong password in proves nothing of the cure, so the row fails there.
func TestCuresConnectOnAServer(t *testing.T) {
	server := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if server == "" {
		dsnWordsSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	ctx := context.Background()
	sc, err := Parse(server, "the server dsn")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	// a login whose password holds '@', '?' and '/'; a second whose password holds a '?' alone; a database whose
	// name holds an '@'
	role, role2, db := "pgdsn_"+key, "pgdsn2_"+key, "pgdsn@"+key
	pw, pw2 := "Ab3@Cd?Ef/"+key, "Gh4?Ij"+key
	t.Cleanup(func() {
		bg := context.Background()
		// each drop's error is a guard, not shown red: no run has made a drop fail
		for _, q := range []string{
			`DROP DATABASE IF EXISTS ` + pgx.Identifier{db}.Sanitize() + ` WITH (FORCE)`,
			`DROP ROLE IF EXISTS ` + pgx.Identifier{role}.Sanitize(),
			`DROP ROLE IF EXISTS ` + pgx.Identifier{role2}.Sanitize(),
		} {
			if _, err := admin.Exec(bg, q); err != nil {
				t.Errorf("%s: %v", q, err)
			}
		}
	})
	// the server's own rules for a TCP login, for the record: which line a cured string met is shown by the wrong
	// password's refusal below, not read from this list
	if rows, err := admin.Query(ctx, `SELECT line_number, type, array_to_string(database, ','), array_to_string(user_name, ','),
       coalesce(address, ''), coalesce(netmask, ''), coalesce(auth_method, ''), coalesce(error, '')
  FROM pg_hba_file_rules WHERE type LIKE 'host%' ORDER BY line_number`); err != nil {
		t.Logf("pg_hba_file_rules not read: %v", err)
	} else {
		for rows.Next() {
			var n int
			var typ, dbs, users, addr, mask, method, herr string
			if err := rows.Scan(&n, &typ, &dbs, &users, &addr, &mask, &method, &herr); err != nil {
				t.Fatal(err)
			}
			t.Logf("hba line %d: %s %s %s %s %s %s %s", n, typ, dbs, users, addr, mask, method, herr)
		}
		rows.Close()
	}
	for _, q := range []string{
		`CREATE ROLE ` + pgx.Identifier{role}.Sanitize() + ` LOGIN PASSWORD '` + pw + `'`,
		`CREATE ROLE ` + pgx.Identifier{role2}.Sanitize() + ` LOGIN PASSWORD '` + pw2 + `'`,
		`CREATE DATABASE ` + pgx.Identifier{db}.Sanitize(),
	} {
		if _, err := admin.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", strings.SplitN(q, " PASSWORD", 2)[0], err)
		}
	}
	enc := strings.NewReplacer("@", "%40", "?", "%3F", "/", "%2F")
	hp := fmt.Sprintf("%s:%d", sc.Host, sc.Port)
	for _, c := range []struct {
		name, raw, cured string
		words            func(string) string
		user, database   string
		appName          string
		password         string
	}{
		{"an '@', a '?' and a '/' in the password",
			"postgres://" + role + ":" + pw + "@" + hp + "/postgres", "postgres://" + role + ":" + enc.Replace(pw) + "@" + hp + "/postgres",
			config.DSNAtWords, role, "postgres", "", pw},
		{"a '?' in the password with a path",
			"postgres://" + role2 + ":" + pw2 + "@" + hp + "/postgres", "postgres://" + role2 + ":" + enc.Replace(pw2) + "@" + hp + "/postgres",
			config.DSNQueryAtWords, role2, "postgres", "", pw2},
		{"an '@' in the database name",
			"postgres://" + role2 + ":" + enc.Replace(pw2) + "@" + hp + "/" + db, "postgres://" + role2 + ":" + enc.Replace(pw2) + "@" + hp + "/" + enc.Replace(db),
			config.DSNAtWords, role2, db, "", pw2},
		{"an '@' in a query value after the user part",
			"postgres://" + role2 + ":" + enc.Replace(pw2) + "@" + hp + "/postgres?application_name=W0@" + key,
			"postgres://" + role2 + ":" + enc.Replace(pw2) + "@" + hp + "/postgres?application_name=W0%40" + key,
			config.DSNAtWords, role2, "postgres", "W0@" + key, pw2},
		{"a password given as a query value with an '@'",
			"postgres://" + role + "@" + hp + "/postgres?password=" + pw, "postgres://" + role + "@" + hp + "/postgres?password=" + enc.Replace(pw),
			config.DSNAtWords, role, "postgres", "", pw},
	} {
		_, err := Parse(c.raw, which)
		if err == nil || err.Error() != c.words(which) {
			t.Errorf("%s: the raw string gives %v, want %q", c.name, err, c.words(which))
		}
		for _, part := range []string{"Cd", "Ef", "Ij", key} {
			if err != nil && strings.Contains(err.Error(), part) {
				t.Errorf("%s: the refusal holds %q", c.name, part)
			}
		}
		cfg, err := Parse(c.cured, which)
		if err != nil {
			t.Errorf("%s: the cured string: %v", c.name, err)
			continue
		}
		if cfg.Password != c.password {
			t.Errorf("%s: the cured string's password parses to a text of %d bytes, not the login's (%d bytes)", c.name, len(cfg.Password), len(c.password))
			continue
		}
		// the same login with a wrong password: the server must refuse it, or the line it met checks no password
		wrong := cfg.Copy()
		wrong.Password = c.password + "x"
		if wc, err := pgx.ConnectConfig(ctx, wrong); err == nil {
			_ = wc.Close(ctx)
			t.Errorf("%s: the server let the login in with a wrong password: the line it meets checks no password, so the cure is not proven here", c.name)
			continue
		} else if pe := (*pgconn.PgError)(nil); !errors.As(err, &pe) || pe.Code != "28P01" {
			t.Errorf("%s: a wrong password gives %v, want the server's 28P01 (the password checked)", c.name, err)
			continue
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Errorf("%s: the cured string does not connect: %v", c.name, err)
			continue
		}
		var user, database, app string
		err = conn.QueryRow(ctx, `SELECT current_user, current_database(), current_setting('application_name')`).Scan(&user, &database, &app)
		_ = conn.Close(ctx)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if user != c.user || database != c.database || (c.appName != "" && app != c.appName) {
			t.Errorf("%s: connected as %q to %q with application_name %q, want %q, %q, %q", c.name, user, database, app, c.user, c.database, c.appName)
		}
	}
}
