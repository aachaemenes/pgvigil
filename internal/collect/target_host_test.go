package collect

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The probe files no address under a target whose port a password's text can have given: in 'host=127.0.0.1
// user=u password=Ab3 port=<p>' an unquoted space ends the password and 'port=<p>' is read as the port
// (config.PGPortShown false), so the target hides it (':0') but the address a connection opens to names it, and
// collector_probe_host and collector_probe would store it. Collect's own connect marks the instance when it records the
// target (a closed port: the mark is set before the dial); a string whose port stands before its password is filed as
// before.
func TestProbeFilesNoAddressATailCanGive(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	h := &Heartbeat{runs: map[[2]string]*runAgg{}, load: map[string]*loadAgg{}, streaks: map[[2]string]*streak{}, probe: newProber("tcp", false)}
	current.Store(h)
	defer current.Store(nil)
	for _, c := range []struct{ name, dsn string }{
		{"probe-tail-port", fmt.Sprintf("host=127.0.0.1 user=u password=Ab3 port=%d dbname=app connect_timeout=2", p)},
		{"probe-port-first", fmt.Sprintf("host=127.0.0.1 port=%d user=u password=Ab3 dbname=app connect_timeout=2", p)},
	} {
		conn, _ := Connect(context.Background(), config.Instance{Name: c.name, DSNRaw: c.dsn})
		if conn != nil {
			_ = conn.Close(context.Background())
		}
	}
	h.noteRemote("probe-tail-port", "10.0.0.5:4417")
	h.noteRemote("probe-port-first", "10.0.0.6:4417")
	h.probe.mu.Lock()
	_, tail := h.probe.addrOf["probe-tail-port"]
	_, first := h.probe.addrOf["probe-port-first"]
	h.probe.mu.Unlock()
	if tail {
		t.Errorf("the probe filed the address of a connection whose port only the password's text gives")
	}
	if !first {
		t.Errorf("the probe did not file the address of a string whose port stands before its password (the row's own check)")
	}
}

// The PostgreSQL target by the SQL Server target's rule: a host given as a pair after the password (the keyword
// form; a URL's query host after its query password - pgx reads a query host over the host part) can be a password's
// text, so the target is the name-form, the engine and the instance's own name (NameTarget); a host before the
// password, a URL's host part and none at all are named as before.
func TestPgTargetNamesNoTailHost(t *testing.T) {
	for _, c := range []struct{ dsn, want string }{
		{"user=u password=Ab3 host=W0hmark dbname=app", NameTarget("postgres", "pg8")},
		{"user=u password=Ab3 host=W0hmark port=5433 dbname=app", NameTarget("postgres", "pg8")},
		{"postgres://u@db1/app?password=Ab3&host=W0hmark", NameTarget("postgres", "pg8")},
		{"host=db1 user=u password=Ab3 dbname=app", "postgres:db1:5432"},
		{"postgres://u:Ab3@db1:5433/app", "postgres:db1:5433"},
		{"postgres://u@db1/app?host=db2&password=Ab3", "postgres:db2:5432"},
		// a host value that holds the password's pair: an empty value (an unset template variable) and a no-break
		// space pasted for a space - pgx reads 'password=W0hmark' or 'db1<NBSP>password=W0hmark' as the host
		{"host= password=W0hmark user=mon dbname=app", NameTarget("postgres", "pg8")},
		{"host=db1 password=W0hmark user=mon dbname=app", NameTarget("postgres", "pg8")},
		// 'sslpassword' is a secret too (the client key's): a host or a port after it can be its text
		{"user=u sslpassword=K3y host=W0hmark dbname=app", NameTarget("postgres", "pg8")},
		{"host=db1 user=u sslpassword=K3y port=4417 dbname=app", "postgres:db1:0"},
		{"postgres://u@db1/app?sslpassword=K3y&port=4417", "postgres:db1:0"},
		// a guard: a socket folder is a path, where a space is a path's own byte, and stays named
		{"host='/tmp/pg sock' user=u dbname=app", "postgres:/tmp/pg sock:5432"},
	} {
		cfg, err := pgx.ParseConfig(c.dsn)
		if err != nil {
			t.Fatalf("%s: does not parse", c.dsn)
		}
		got := PgTarget(cfg, c.dsn, "pg8")
		if strings.Contains(strings.ToLower(got), "w0hmark") {
			t.Errorf("%s: the target names the host only a password's text gives: %q", c.dsn, got)
		}
		if got != c.want {
			t.Errorf("%s: PgTarget = %q, want %q", c.dsn, got, c.want)
		}
	}
}

// The readers of a target take a name-form target as it stands: probe.go's targetHost cuts it whole, so a probe
// grouping by that host groups the instance alone, and names with a ',', a ':' or a '\' (where a cut stops) stay apart;
// the probe files no address under it (an address the driver dialled from a password's text names that text).
func TestNameTargetReadersTakeItWhole(t *testing.T) {
	// "a," beside "a%2C": the encoding of '%' keeps them apart (a guard: no change of this fold can make it red)
	names := []string{"prod1", "a,b", "a,c", "a:1", "a:2", `a\x`, `a\y`, "a,", "a%2C"}
	seen := map[string]string{}
	for _, n := range names {
		for _, engine := range []string{"mssql", "postgres"} {
			tg := NameTarget(engine, n)
			h := targetHost(tg)
			if !hostHidden(h) {
				t.Errorf("%s %q: targetHost(%q) = %q, not the whole name-form", engine, n, tg, h)
			}
			if !strings.HasSuffix(h, ")") {
				t.Errorf("%s %q: targetHost(%q) = %q, cut inside the name", engine, n, tg, h)
			}
			if o, ok := seen[engine+"\x1f"+h]; ok && o != n {
				t.Errorf("%s: %q and %q cut to one host %q", engine, o, n, h)
			}
			seen[engine+"\x1f"+h] = n
		}
	}
	h := &Heartbeat{targets: map[string]string{"hid": NameTarget("mssql", "hid"), "shown": "mssql:db1:1433"}, probe: newProber("tcp", false)}
	h.noteRemote("hid", "10.1.2.3:1433")
	h.noteRemote("shown", "10.1.2.4:1433")
	h.probe.mu.Lock()
	_, filed := h.probe.addrOf["hid"]
	_, filedShown := h.probe.addrOf["shown"]
	h.probe.mu.Unlock()
	if filed {
		t.Errorf("the probe filed a name-form instance's address")
	}
	if !filedShown {
		t.Errorf("the probe did not file a shown host's address (the row's own check)")
	}
}
