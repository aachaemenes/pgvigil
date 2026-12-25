package mssql

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// The dial target Connect hands the beat (recordTarget, collect.InstanceTarget: the load row's
// target that collector_load stores for every reader of the store) names a host only where mssqlopen's host rule shows
// it - never a host that only a password's text after a ';' gives (a server key of any spelling after the password key,
// in the key=value and ODBC forms), nor a URL's host where an '@' in its path, query or fragment can show the driver cut
// it early (a password holding a '/', a '?' or a '#' written as it is: the host is then the login's name). Such a
// string's target is the
// name-form, the engine and the instance's own name (collect.NameTarget), so two instances whose tails name one host
// share no target; a string whose server stands before its password keeps its host and port.
func TestConnectTargetNamesNoTailHost(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	old := recordTarget
	recordTarget = func(instance, target string) { mu.Lock(); got[instance] = target; mu.Unlock() }
	defer func() { recordTarget = old }()
	oldT := collect.DefaultConnectTimeout
	collect.DefaultConnectTimeout = 200 * time.Millisecond
	defer func() { collect.DefaultConnectTimeout = oldT }()
	for _, c := range []struct{ name, dsn, want string }{
		{"wider8-tail", "user id=u;password=Ab3;server=W0hmark;encrypt=disable", collect.NameTarget("mssql", "wider8-tail")},
		{"wider8-tail-ds", "uid=u;pwd=Ab3;data source=W0hmark;encrypt=disable", collect.NameTarget("mssql", "wider8-tail-ds")},
		{"wider8-tail-port", "user id=u;password=Ab3;server=W0hmark,4417;encrypt=disable", collect.NameTarget("mssql", "wider8-tail-port")},
		{"wider8-odbc", "odbc:user id=u;password=Ab3;server=W0hmark;encrypt=disable", collect.NameTarget("mssql", "wider8-odbc")},
		// a URL whose password '4417/x' holds a '/' written as it is: net/url cuts the authority at it, the login
		// W0hmark is read as the host and the password's head as the port
		{"wider8-url-cut", "sqlserver://W0hmark:4417/x@127.0.0.1?encrypt=disable", collect.NameTarget("mssql", "wider8-url-cut")},
		// a URL whose query holds an '@' (as its path or fragment would), a login's own among them
		{"wider8-url-query", "sqlserver://127.0.0.1:1?user+id=a@corp.example&encrypt=disable", collect.NameTarget("mssql", "wider8-url-query")},
		// the ';' left out before the password: the driver reads no password and the host '<server> password=<it>'
		// (the key=value form reads a value to its ';', the ODBC form's bare value the same)
		{"hostguard-sep", "server=sql1 password=W0hmark;user id=mon;encrypt=disable", collect.NameTarget("mssql", "hostguard-sep")},
		{"hostguard-odbc", "odbc:server=sql1 password={W0hmark};encrypt=disable", collect.NameTarget("mssql", "hostguard-odbc")},
		// the same after an instance name: the driver cuts the host at its '\' and reads 'inst1 password=W0hmark' as
		// the instance, which the target names after the host
		{"hostguard-inst", `server=sql1\inst1 password=W0hmark;user id=mon;encrypt=disable`, collect.NameTarget("mssql", "hostguard-inst")},
		// 'change password' is a secret the driver sends as well: a server or a port after it can be its text
		{"secret-change-host", "user id=u;change password=Ab3;server=W0hmark;encrypt=disable", collect.NameTarget("mssql", "secret-change-host")},
		{"secret-change-port", "server=127.0.0.1;user id=u;change password=Ab3;port=4417;encrypt=disable", "mssql:127.0.0.1:0"},
		{"wider8-shown", "server=127.0.0.1,1;user id=u;password=Ab3;encrypt=disable", "mssql:127.0.0.1:1"},
		{"wider8-url", "sqlserver://u:Ab3@127.0.0.1:1?encrypt=disable", "mssql:127.0.0.1:1"},
	} {
		db, conn, _ := Connect(context.Background(), config.Instance{Name: c.name, DSNRaw: c.dsn})
		if conn != nil {
			_ = conn.Close()
		}
		if db != nil {
			_ = db.Close()
		}
		mu.Lock()
		target, recorded := got[c.name]
		mu.Unlock()
		if !recorded {
			t.Errorf("%s: no target recorded", c.name)
			continue
		}
		if strings.Contains(strings.ToLower(target), "w0hmark") {
			t.Errorf("%s: the target on the beat names the host only a password's text gives: %q", c.name, target)
		}
		if target != c.want {
			t.Errorf("%s: the target on the beat %q, want %q", c.name, target, c.want)
		}
	}
	mu.Lock()
	a, b := got["wider8-tail"], got["wider8-tail-ds"]
	mu.Unlock()
	if a == b {
		t.Errorf("two instances whose tails name one host share the target %q", a)
	}
}

// The address a connection opens to is filed for the probe only where neither the port nor a failover partner can be
// a password's text: the target hides a port after the password (':0'), and the driver dials a partner named after the
// password once the server's own connect fails, so in both cases the address the connection opened to can name that
// text. A port and a partner before the password are filed as before. Connect records the mark beside the target; a
// closed port at 127.0.0.1.
func TestConnectProbeMark(t *testing.T) {
	var mu sync.Mutex
	got := map[string]bool{}
	oldT, oldP := recordTarget, recordProbe
	recordTarget = func(string, string) {}
	recordProbe = func(instance string, shown bool) { mu.Lock(); got[instance] = shown; mu.Unlock() }
	defer func() { recordTarget, recordProbe = oldT, oldP }()
	oldC := collect.DefaultConnectTimeout
	collect.DefaultConnectTimeout = 200 * time.Millisecond
	defer func() { collect.DefaultConnectTimeout = oldC }()
	p := closedPort(t)
	for _, c := range []struct {
		name, dsn string
		shown     bool
	}{
		{"probe-tail-port", fmt.Sprintf("server=127.0.0.1;user id=u;password=Ab3;port=%d;encrypt=disable", p), false},
		{"probe-tail-partner", fmt.Sprintf("server=127.0.0.1,%d;user id=u;password=Ab3;failover partner=127.0.0.1;failoverport=%d;encrypt=disable", p, p), false},
		{"probe-odbc-partner", fmt.Sprintf("odbc:server=127.0.0.1;port=%d;user id=u;password=Ab3;failoverpartner=127.0.0.1;encrypt=disable", p), false},
		{"probe-port-first", fmt.Sprintf("server=127.0.0.1,%d;user id=u;password=Ab3;encrypt=disable", p), true},
		{"probe-partner-first", fmt.Sprintf("server=127.0.0.1,%d;failover partner=127.0.0.1;failoverport=%d;user id=u;password=Ab3;encrypt=disable", p, p), true},
	} {
		db, conn, _ := Connect(context.Background(), config.Instance{Name: c.name, DSNRaw: c.dsn})
		if conn != nil {
			_ = conn.Close()
		}
		if db != nil {
			_ = db.Close()
		}
		mu.Lock()
		shown, recorded := got[c.name]
		mu.Unlock()
		if !recorded {
			t.Errorf("%s: no probe mark recorded", c.name)
			continue
		}
		if shown != c.shown {
			t.Errorf("%s: the probe may file its address = %v, want %v", c.name, shown, c.shown)
		}
	}
}
