package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestPasswordOpenTailRoads (PGVIGIL_TAIL_DSNS: one DSN a lab server, separated by '|', each a superuser's on a fresh
// database of a server started with track_activity_query_size = 100 and pg_stat_statements preloaded; skipped
// without): a statement the server cuts inside a literal after PASSWORD (each literal kind, a continued literal's second
// piece) or inside a URL's password leaves no piece of the password readable on the two roads that read a cut text -
// the session's last statement (cut at track_activity_query_size; the sessions read's maskSQL) and pg_stat_statements
// (its text whole, cut at 16,384 characters by the statements read's own left() before maskSQL: the statement padded
// by a comment so that cut falls inside the value). Each spelling is printed with what the road held before the mask.
// The E'...' and U&'...' literals stand in a server's OPTIONS, a text with no role head, so the bare-word form cannot mask them
// alone; the URL stands in a subscription's CONNECTION (connect = false), a utility statement whose text the
// statements road keeps as sent. A row fails when the road reads nothing, when its text is not cut inside the value, or
// when the raw text does not hold the value: a check that passes on nothing read is no check.
func TestPasswordOpenTailRoads(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_TAIL_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_TAIL_DSNS is not set")
	}
	tail := strings.Repeat("y", 300)
	// a head's {n} is a name of its own a kind and a road (a server or a subscription is made once)
	kinds := []struct{ name, head, end string }{
		{"a literal", "ALTER ROLE pgv_tail PASSWORD '", "'"},
		{"an E'' literal", "CREATE SERVER pgv_tail_{n} FOREIGN DATA WRAPPER pgv_tail_w OPTIONS (\"password\" E'", "')"},
		{"a U& literal", "CREATE SERVER pgv_tail_{n} FOREIGN DATA WRAPPER pgv_tail_w OPTIONS (\"password\" U&'", "')"},
		{"a continued literal's second piece", "ALTER ROLE pgv_tail PASSWORD 'w'\n'", "'"},
		{"a continued literal's second piece after a line comment on the first piece's line", "ALTER ROLE pgv_tail PASSWORD 'w' -- c\n'", "'"},
		{"a URL's password", "CREATE SUBSCRIPTION pgv_tail_{n} CONNECTION 'postgresql://app:", "@127.0.0.1/d' PUBLICATION p WITH (connect = false)"},
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		b, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var ver, size string
		_ = b.QueryRow(ctx, `SELECT current_setting('server_version_num'), current_setting('track_activity_query_size')`).Scan(&ver, &size)
		ver = ver[:2]
		for _, s := range []string{`SET pg_stat_statements.track = 'none'`, `SET log_min_duration_statement = -1`, `SET log_statement = 'none'`,
			`CREATE EXTENSION IF NOT EXISTS pg_stat_statements`, `CREATE ROLE pgv_tail LOGIN`, `CREATE FOREIGN DATA WRAPPER pgv_tail_w`} {
			if _, err := b.Exec(ctx, s); err != nil {
				t.Fatalf("TAIL %s: the setup (%s): %v", ver, s, err)
			}
		}
		t.Logf("TAIL %s FACT: track_activity_query_size %s", ver, size)
		wcfg := cfg.Copy()
		wcfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		for i, k := range kinds {
			for _, road := range []string{"activity", "statements"} {
				// a value of its own a road: pg_stat_statements keeps the activity road's short statement too
				v := fmt.Sprintf("Tq%02d%s", i, road[:1]) + "xv"
				head := strings.ReplaceAll(k.head, "{n}", fmt.Sprintf("%02d%s", i, road[:1]))
				text := head + v + tail + k.end
				if road == "statements" { // the read's left(s.query, 16384) falls inside the value's tail
					// the pad after the first word: 18's pg_stat_statements keeps a statement from its first token, a
					// comment before it not (read on a lab server: 338 characters on 18, 16384 on 13)
					text = strings.Replace(text, " ", " /* "+strings.Repeat("p", 16384-3-3-len(head)-len(v)-100)+" */ ", 1)
				}
				a, err := pgx.ConnectConfig(ctx, wcfg)
				if err != nil {
					t.Fatal(err)
				}
				var pid int32
				_ = a.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid)
				out := "accepted"
				if _, err := a.Exec(ctx, text); err != nil {
					out = "not accepted: " + strings.NewReplacer(v, "<value>", strings.ToLower(v), "<value>").Replace(err.Error())
				}
				var raw, masked string
				switch road {
				case "activity":
					err = b.QueryRow(ctx, `SELECT a.query, `+maskSQL("a.query")+` FROM pg_stat_activity a WHERE a.pid = $1`, pid).Scan(&raw, &masked)
				default:
					err = b.QueryRow(ctx, `SELECT left(s.query, `+fmt.Sprint(statementsTextMax)+`), `+maskSQL(fmt.Sprintf("left(s.query, %d)", statementsTextMax))+
						` FROM pg_stat_statements s WHERE strpos(s.query, $1) > 0 LIMIT 1`, v).Scan(&raw, &masked)
				}
				_ = a.Close(ctx)
				if err != nil {
					t.Errorf("TAIL %s %s on %s: %s; no row read (%v) - a row that reads nothing is no check", ver, k.name, road, out, err)
					continue
				}
				// cut inside the value: the raw text holds the value and ends inside its tail of y's
				held, cut := strings.Contains(raw, v), strings.Contains(raw, v) && strings.HasSuffix(raw, "y")
				t.Logf("TAIL %s %s on %s: %s; the text held %d characters, cut inside the value %v, the value held %v; kept after the mask %v",
					ver, k.name, road, out, len(raw), cut, held, strings.Contains(masked, v))
				if !held || !cut {
					t.Errorf("TAIL %s %s on %s: the road's text does not hold the value cut inside it (held %v, cut %v) - no check", ver, k.name, road, held, cut)
				}
				if strings.Contains(strings.ToLower(masked), strings.ToLower(v)) {
					t.Errorf("TAIL %s %s on %s: red - a piece of the password stays readable after the mask", ver, k.name, road)
				}
			}
		}
		_, _ = b.Exec(ctx, `DROP ROLE IF EXISTS pgv_tail`)
		_ = b.Close(ctx)
		cancel()
	}
}
