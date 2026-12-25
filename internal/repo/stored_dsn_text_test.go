package repo

// The upgrade's rewrite of connection-string texts that earlier versions stored with the driver's message. A store
// of the run's own (PGVIGIL_REPO_DSN) is seeded with each place's text as v0.3.0 and v0.3.1 stored it (the drivers'
// messages copied from a run of that version, the markers made up), and with texts that only look close; the file
// is then applied again (its schema_version row removed, as on a store that never had it). Triggers of the row's
// own on four of the tables, in the four states a trigger can be in (O enabled, A enabled always, R enabled for
// replication, D disabled), show that the rewrite fires none and leaves each as it was. They fire only for this
// row's own instance, so another package's test writing the same tables of a shared store at the same time does not
// count.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/jackc/pgx/v5"
)

const storedDSNTextFile = "0062_stored_dsn_text.sql"

// schemaRowLock is the advisory lock a store row holds while it has a migration's schema_version row out of the
// store: taken on the row's own connection before the DELETE, given back once the row stands again. go test ./...
// runs packages at once on the one store CI gives them; a row of another package that takes a migration's row out
// takes this same key first (the value in a constant of its own), so no two packages have a row out at once:
// neither one's Migrate applies the other's file again under it, and neither one's check of the schema meets the
// other's gap. Rows of one package run one after another and need no lock between them. It is not migrateLockKey:
// Migrate takes that on a connection of its own, so a test holding it would wait on itself.
const schemaRowLock int64 = 7265471133062

const storedDSNTextWords = "a connection string that did not parse (its text was removed at the upgrade because it could hold a password)"

// The words of the four arms for a connect error the driver printed with a part of a URL's password in it: a
// database name holding an '@', a host name holding an '@', any host name where no host of the string resolved, and
// a user name holding a '?'.
const (
	storedDSNDatabaseWords = "a connection to a database named with an '@' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an '@' or a '/' written as it is, that name could hold a part of the password)"
	storedDSNHostWords     = "a connection to a host named with an '@' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an '@' written as it is, that name held a part of the password)"
	storedDSNResolveWords  = "a host name did not resolve (the rest of this text, the name with it, was removed at the upgrade because, from a URL written with an '@' in a query value, that name could hold a part of the password)"
	storedDSNUserWords     = "a connection with a user name holding a '?' failed (the rest of this text was removed at the upgrade because, from a URL with no port whose query value held an '@' written as it is, that name could hold a part of the password)"
	storedDSNSchemeWords   = "a connection string that read as a URL but did not open with the postgres or postgresql scheme in lower case was sent to the server as a setting's name and refused (the rest of this text was removed at the upgrade because that name held the string's password)"
)

// The words of the sixth arm, for a server's refusal at the connect of a setting the string named: in the
// keyword=value form a password's part after an unquoted space is read as another setting, its name the text before
// the next '=', and the server's refusal repeats that name.
const storedDSNNameWords = "the server refused the sign-in, the connection or a setting named in the connection string at the connect (the rest of this text was removed at the upgrade because a server's words at the connect can repeat a part of the connection string, and a part of a password written in the keyword=value form could stand in a setting's name or value; the server's own log holds its line)"

// the SQL Server driver's connect errors that held a part of a password from a key=value or ODBC string whose password
// held a ';' written as it is: the dial's text names the host and the port (a port in the password's tail moved the
// dial), and an authenticator the driver does not have is named back at the connect
const (
	storedDSNDialWords     = "a connection to a SQL Server did not open (the rest of this text, the host and the port with it, was removed at the upgrade because, from a connection string whose password held a ';' written as it is, that port could be a part of the password)"
	storedDSNProviderWords = "a connection to a SQL Server named an authenticator the driver does not have (the rest of this text was removed at the upgrade because, from a connection string whose password held a ';' written as it is, that name could be a part of the password)"
	// the DBA Dash repository's read: a 'connect: ' reason replaced whole
	storedDSNConnectWords = "a connect to the DBA Dash repository failed (the driver's text was removed at the upgrade because, from a connection string whose password held a ';' written as it is, it could repeat a part of the password; the next read writes the reason again)"
)

// storedDSNSkip skips the row, or fails it where the run says the connection-string rows must run: CI's test step
// sets PGVIGIL_DSNWORDS_REQUIRED beside the stores they need, and without -v a skipped row prints ok, so a store taken
// out of that step would leave the rows unrun and the step green. (Other runs of go test - the release's, the FIPS
// proof's - have no store and leave the flag unset.)
func storedDSNSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

func TestStoredDSNTextRewritten(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		storedDSNSkip(t, "PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	// registered first: it closes after every other cleanup of the row
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	name := "storeddsn-" + key
	id, err := r.EnsureInstance(ctx, name, "postgres", "16", 160000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = conn.Exec(bg, `DELETE FROM pgvigil.actions_log WHERE instance_name LIKE $1`, name+"%")
		_, _ = conn.Exec(bg, `DELETE FROM pgvigil.dbadash_repositories WHERE repository LIKE $1`, name+"%")
		_, _ = conn.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	// ten more instances of the row's own: pooler_state holds one row an instance, collection_dates one an
	// instance and collection
	var idB, idC, idD, idE, idF, idG, idH, idI, idJ, idK int
	// every instance of the row by id and name: the failed apply's database holds them under the same ids
	type ownInstance struct {
		id   int
		name string
	}
	owned := []ownInstance{{id, name}}
	for _, m := range []struct {
		suffix string
		to     *int
	}{{"-b", &idB}, {"-c", &idC}, {"-d", &idD}, {"-e", &idE}, {"-f", &idF}, {"-g", &idG}, {"-h", &idH}, {"-i", &idI}, {"-j", &idJ}, {"-k", &idK}} {
		mid, err := r.EnsureInstance(ctx, name+m.suffix, "postgres", "16", 160000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		*m.to = mid
		owned = append(owned, ownInstance{mid, name + m.suffix})
		t.Cleanup(func() {
			_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, mid)
		})
	}

	// each place: its text as stored, and what the rewrite must leave ("" = the text unchanged); readArg holds a
	// place's read argument when it is not the first instance's id
	type place struct {
		label, read, stored, want string
	}
	readArg := map[string]any{}
	bq := "`"
	pooler := "pgbouncer DSN: cannot parse " + bq + "host=127.0.0.1 port=6432 user=stats password=xxxxx Zq9mark dbname=pgbouncer" + bq +
		`: failed to parse as keyword/value (missing "=" after "Zq9mark" in connection info string)`
	poolerURL := "pgbouncer DSN: cannot parse " + bq + "postgres://stats@127.0.0.1:6432/pgbouncer?password=xxxxx&Uq7mark" + bq +
		`: failed to parse as URL (missing key/value separator "=" in URI query parameter: "Uq7mark")`
	reader := "schema:postgres: parse dsn: cannot parse " + bq + "host=127.0.0.1 port=26023 user=postgres password=xxxxx Rd7mark dbname=rdmain" + bq +
		`: failed to parse as keyword/value (missing "=" after "Rd7mark" in connection info string)`
	refused := "the monitoring login could not connect to check the target: cannot parse " + bq +
		"host=127.0.0.1 port=26023 user=postgres password=xxxxx Mn4mark dbname=postgres" + bq +
		`: failed to parse as keyword/value (missing "=" after "Mn4mark" in connection info string)`
	failed := "the actions login could not connect: cannot parse " + bq + "host=127.0.0.1 port=26023 user=postgres password=xxxxx Ac5mark dbname=postgres" + bq +
		`: failed to parse as keyword/value (missing "=" after "Ac5mark" in connection info string)`
	places := []place{
		{"collection_log pgbouncer", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + pooler, "pgbouncer: pgbouncer DSN: " + storedDSNTextWords},
		{"collection_log schema", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'schema'`, reader, "schema:postgres: parse dsn: " + storedDSNTextWords},
		{"collection_log indexes (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'indexes'`, `indexes:db1: cannot parse the server version "x"`, ""},
		{"collection_log roles (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'roles'`, "roles: the value at index 3 is unexpected", ""},
		{"collection_dates pgbouncer", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + poolerURL, "pgbouncer: pgbouncer DSN: " + storedDSNTextWords},
		{"collection_dates schema", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'schema'`, reader, "schema:postgres: parse dsn: " + storedDSNTextWords},
		{"collection_dates indexes (look-alike)", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'indexes'`, "indexes:db1: cannot parse it", ""},
		{"pooler_state", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, pooler, "pgbouncer DSN: " + storedDSNTextWords},
		{"actions_log refused", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, refused, "the monitoring login could not connect to check the target: " + storedDSNTextWords},
		{"actions_log failed", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'failed'`, failed, "the actions login could not connect: " + storedDSNTextWords},
		{"actions_log done (look-alike)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'done'`, "pid 12 terminated: the server answered unexpected end of input", ""},
		{"dbadash_repositories d1", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d1'`, "dsn: unexpected character D at index 44. Expected semi-colon or whitespace", storedDSNTextWords},
		{"dbadash_repositories d2", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d2'`, "dsn: unexpected end of braced value at index 51", storedDSNTextWords},
		{"dbadash_repositories d3 a URL the parse refused (replaced whole: a 'dsn: ' reason)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d3'`, "dsn: unable to parse connection string: invalid URL format", storedDSNTextWords},
	}

	// A URL whose password held an '@' or a '/' written as it is parsed, and its connect error printed a part of the
	// password: the host after the password's first '@' (a lookup of a name holding an '@'), the database after a
	// '/' (a database name holding an '@'), or a host taken from a query value's '@' (a name with no mark at all).
	// The texts as v0.3.1 stored them, copied from a run of that version (the markers made up; the driver writes a
	// line break and a tab before each error when it has more than one).
	nt := "\n\t"
	opening := func(user, db string) string {
		return "failed to connect to " + bq + "user=" + user + " database=" + db + bq + ":"
	}
	atPooler := "connect to the pooler: " + opening("stats", "pgbouncer") + nt + "hostname resolving error: lookup Pb2mark@127.0.0.1: no such host" +
		nt + "lookup Pb2mark@127.0.0.1: no such host"
	dbPooler := "connect to the pooler: " + opening("stats", "Pz9mark@127.0.0.1:6432/pgbouncer") + nt +
		"hostname resolving error: lookup Hp6mid on 127.0.0.53:53: server misbehaving" + nt + "lookup Hp6mid on 127.0.0.53:53: server misbehaving"
	resolvePooler := "connect to the pooler: " + opening("127.0.0.1", "") + nt +
		"hostname resolving error: lookup Pq7mark on 127.0.0.53:53: server misbehaving" + nt + "lookup Pq7mark on 127.0.0.53:53: server misbehaving"
	atReader := "amcheck:postgres: connect: " + opening("postgres", "postgres") + nt + "hostname resolving error: lookup Rd8mark@127.0.0.1: no such host" +
		nt + "lookup Rd8mark@127.0.0.1: no such host"
	resolveReader := "schema:postgres: connect: " + opening("127.0.0.1", "postgres") + nt +
		"hostname resolving error: lookup Rq7mark on 127.0.0.53:53: server misbehaving" + nt + "lookup Rq7mark on 127.0.0.53:53: server misbehaving"
	// a host that truly did not resolve: its name goes too (no text tells it from a query value's '@')
	realHost := "extensions:postgres: connect: " + opening("postgres", "postgres") + " hostname resolving error: lookup db.example.invalid: no such host"
	// a note that holds another error first and one after the match: the first is kept, everything from the match on goes
	joined := "roles:db1: permission denied for table pg_authid; roles:db2: connect: " + opening("postgres", "db2") + nt +
		"hostname resolving error: lookup Jn4mark@127.0.0.1: no such host" + nt + "lookup Jn4mark@127.0.0.1: no such host; roles:db3: Jn5mark"
	dbRefused := "the monitoring login could not connect to check the target: " + opening("collector", "Mn9mark@127.0.0.1:22689/postgres") + nt +
		"hostname resolving error: lookup postgres on 127.0.0.53:53: server misbehaving" + nt + "lookup postgres on 127.0.0.53:53: server misbehaving"
	atFailed := "the actions login could not connect: " + opening("postgres", "postgres") + nt + "hostname resolving error: lookup Ac6mark@127.0.0.1: no such host" +
		nt + "lookup Ac6mark@127.0.0.1: no such host"
	// look-alikes the arms leave: a connect error that resolved its host and a database name with an '@' outside the
	// driver's connect error; and the SQL Server driver's dial text for a host that did not resolve, which the dial arm
	// takes like any other (its port cannot be told apart from one a password's tail gave)
	dial := "tables:postgres: connect: " + opening("postgres", "postgres") + " 127.0.0.1:5432 (127.0.0.1): dial error: dial tcp 127.0.0.1:5432: connect: connection refused"
	dbOutside := "pid 12 terminated (database=Lk3mark@db)"
	mssqlLookup := "unable to open tcp connection with host 'nohost.invalid:1433': dial tcp: lookup nohost.invalid: no such host"
	formX := "amcheck:postgres: connect: " + opening("u", "postgres") + nt + "hostname resolving error: lookup Bx7mark on 127.0.0.53:53: server misbehaving" +
		nt + "lookup Bx7mark on 127.0.0.53:53: server misbehaving"
	formY := "connect to the pooler: " + opening("127.0.0.1", "Dy7mark") + nt + "hostname resolving error: lookup Hy7mark on 127.0.0.53:53: server misbehaving" +
		nt + "lookup Hy7mark on 127.0.0.53:53: server misbehaving"
	formZ := "connect to the pooler: " + opening("collector", "Dz7mark") + nt + "hostname resolving error: lookup u on 127.0.0.53:53: server misbehaving" +
		nt + "lookup u on 127.0.0.53:53: server misbehaving"
	formZDial := "the monitoring login could not connect to check the target: " + opening("collector", "Dz8mark") +
		" 10.0.0.5:5432 (u): dial error: dial tcp 10.0.0.5:5432: connect: connection refused"
	misbehave := func(host string) string {
		return nt + "hostname resolving error: lookup " + host + " on 127.0.0.53:53: server misbehaving" + nt + "lookup " + host + " on 127.0.0.53:53: server misbehaving"
	}
	refusedSignIn := func(user string) string {
		return nt + "10.0.0.5:5432 (h2): server error: FATAL: password authentication failed for user \"" + user + "\" (SQLSTATE 28P01)"
	}
	bqPooler := "connect to the pooler: " + opening("stats", "Pz`8mark@127.0.0.1:6432/pgbouncer") + misbehave("Hp5mid")
	bqEnd := "amcheck:postgres: connect: " + opening("127.0.0.1", "De5mark`") + misbehave("He5mark")
	bqFormY := "connect to the pooler: " + opening("127.0.0.1", "Dy`8mark") + misbehave("Hy8mark")
	bqFormZ := "connect to the pooler: " + opening("collector", "Dz`9mark") + misbehave("u")
	userDial := "the monitoring login could not connect to check the target: " + opening("dbhost?password=Kx9mark", "") +
		" 198.51.100.7:5432 (Kt9mark): dial error: dial tcp 198.51.100.7:5432: connect: connection refused"
	pathHosts := "roles:postgres: connect: " + opening("u", "postgres") + nt + "lookup N3mark on 127.0.0.53:53: no such host" +
		nt + "lookup X3mark@h1: no such host" + refusedSignIn("u")
	queryHosts := "schema:postgres: connect: " + opening("h?password=Qp2mark", "") + nt + "lookup N2mark on 127.0.0.53:53: no such host" +
		refusedSignIn("h?password=Qp2mark")
	harmlessKept := "roles:db1: connect: " + opening("postgres", "db1") + nt + "127.0.0.1:5432 (127.0.0.1): dial error: dial tcp 127.0.0.1:5432: connect: connection refused" +
		nt + "127.0.0.1:5432 (127.0.0.1): dial error: dial tcp 127.0.0.1:5432: connect: connection refused; roles:db2: connect: "
	harmlessFirst := harmlessKept + opening("u", "db2") + nt + "lookup N4mark on 127.0.0.53:53: no such host" + nt + "lookup X4mark@h1: no such host" + refusedSignIn("u")
	dbDial := "the monitoring login could not connect to check the target: " + opening("collector", "Mk3mark@db:5432/app") +
		nt + "172.18.0.2:5433 (postgres): dial error: dial tcp 172.18.0.2:5433: connect: connection refused" +
		nt + "172.18.0.2:5433 (postgres): dial error: dial tcp 172.18.0.2:5433: connect: connection refused"
	atBeside := "connect to the pooler: " + opening("stats", "pgbouncer") + nt + "lookup Pb3mark@127.0.0.1: no such host" +
		nt + "10.0.0.5:6432 (h2): dial error: dial tcp 10.0.0.5:6432: connect: connection refused"
	azure := "the actions login could not connect: " + opening("admin@srv", "postgres") +
		" 10.0.0.4:5432 (srv.postgres.database.azure.com): server error: FATAL: password authentication failed for user \"admin@srv\" (SQLSTATE 28P01)"
	// texts a pattern matches outside the driver's opening: a lookup of a name holding an '@', and a resolve error,
	// each with no 'failed to connect to `' - the file's plain test ahead of its patterns must not pass over them
	bareLookup := "tables:postgres: dial tcp: lookup Ls5mark@h1: no such host"
	bareResolve := "tables:postgres: hostname resolving error: Lr5mark"
	// a pooler or monitoring string that read as a URL but did not open with postgres:// or postgresql:// in lower
	// case: the driver read it as keyword=value text and sent the text before its first '=' to the server as a
	// setting's name, the password in it; the server refused the name and v0.3.1 stored the refusal. The server's
	// words as PostgreSQL 16 and 18 printed them to v0.3.1's binary (13 took the name as a setting and let the session
	// in, so nothing was stored there)
	schemeErr := func(name string) string {
		return opening("postgres", "postgres") + nt + "127.0.0.1:27327 (127.0.0.1): tls error: server refused TLS connection" +
			nt + "127.0.0.1:27327 (127.0.0.1): server error: FATAL: invalid configuration parameter name \"" + name + "\" (SQLSTATE 42602)"
	}
	schemeTail := "@db1.example.invalid:5432/app?sslmode"
	// the same refusal on one line: the default host a Unix-socket folder (PGHOST unset), which gets no TLS attempt,
	// so the driver joins its one error to the opening with a space (pgconn's errors.go L67-74)
	oneLine := func(name string) string {
		return opening("postgres", "postgres") + " /var/run/postgresql/.s.PGSQL.5432 (/var/run/postgresql): server error: FATAL: invalid configuration parameter name \"" + name + "\" (SQLSTATE 42602)"
	}
	// a setting's name refused at the connect: on a TCP host after the TLS refusal, and on a socket host on one line
	tailTCP := func(name string) string {
		return opening("u", "app") + nt + "127.0.0.1:5432 (127.0.0.1): tls error: server refused TLS connection" +
			nt + "127.0.0.1:5432 (127.0.0.1): server error: FATAL: unrecognized configuration parameter \"" + name + "\" (SQLSTATE 42704)"
	}
	tailSock := func(name string) string {
		return opening("u", "app") + " /var/run/postgresql/.s.PGSQL.5432 (/var/run/postgresql): server error: FATAL: unrecognized configuration parameter \"" + name + "\" (SQLSTATE 42704)"
	}
	// the server's other refusals at a connect that repeat a part of such a password: the value (22023), a real
	// setting's name the tail gave (42501, 55P02); and the same 42501 for a database the login may not connect to
	refusedTCP := func(msg, code string) string {
		return opening("u", "app") + nt + "127.0.0.1:5432 (127.0.0.1): tls error: server refused TLS connection" +
			nt + "127.0.0.1:5432 (127.0.0.1): server error: FATAL: " + msg + " (SQLSTATE " + code + ")"
	}
	refusedSock := func(msg, code string) string {
		return opening("u", "app") + " /var/run/postgresql/.s.PGSQL.5432 (/var/run/postgresql): server error: FATAL: " + msg + " (SQLSTATE " + code + ")"
	}
	more := []struct {
		p   place
		arg any
	}{
		{place{"pooler_state host '@'", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, atPooler, "connect to the pooler: " + storedDSNHostWords}, idB},
		{place{"pooler_state database '@'", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, dbPooler, "connect to the pooler: " + storedDSNDatabaseWords}, idC},
		{place{"pooler_state query '@'", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, resolvePooler, "connect to the pooler: " + storedDSNResolveWords}, idD},
		{place{"collection_log pgbouncer host '@'", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + atPooler, "pgbouncer: connect to the pooler: " + storedDSNHostWords}, idB},
		{place{"collection_log amcheck host '@'", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'amcheck'`, atReader, "amcheck:postgres: connect: " + storedDSNHostWords}, idB},
		{place{"collection_log roles joined", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'roles'`, joined, "roles:db1: permission denied for table pg_authid; roles:db2: connect: " + storedDSNHostWords}, idB},
		{place{"collection_log tables dial (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'tables'`, dial, ""}, idB},
		{place{"collection_dates pgbouncer database '@'", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + dbPooler, "pgbouncer: connect to the pooler: " + storedDSNDatabaseWords}, idB},
		{place{"collection_dates schema query '@'", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'schema'`, resolveReader, "schema:postgres: connect: " + storedDSNResolveWords}, idB},
		{place{"collection_dates extensions real host", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'extensions'`, realHost, "extensions:postgres: connect: " + storedDSNResolveWords}, idB},
		{place{"actions_log refused database '@'", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, dbRefused, "the monitoring login could not connect to check the target: " + storedDSNDatabaseWords}, idB},
		{place{"actions_log failed host '@'", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'failed'`, atFailed, "the actions login could not connect: " + storedDSNHostWords}, idB},
		{place{"actions_log done database outside (look-alike)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'done'`, dbOutside, ""}, idB},
		{place{"dbadash_repositories d4 a host that did not resolve (the SQL Server driver's dial text)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d4'`, mssqlLookup, storedDSNDialWords}, name},
		// three more forms, their texts in the driver's own form (pgconn's ConnectError): a password holding '@' then
		// '?' (the host is the text between them), a query password holding '@' and '/' with no path (the host and the
		// database are its tail), a password holding '/' then '?' (the user's name is the host, the text between the
		// '/' and the '?' the database). Each is a host that did not resolve, found by the third arm.
		{place{"collection_log amcheck '@' then '?'", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'amcheck'`, formX, "amcheck:postgres: connect: " + storedDSNResolveWords}, idC},
		{place{"collection_log pgbouncer query '@' and '/'", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + formY, "pgbouncer: connect to the pooler: " + storedDSNResolveWords}, idC},
		{place{"collection_dates pgbouncer '/' then '?'", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + formZ, "pgbouncer: connect to the pooler: " + storedDSNResolveWords}, idC},
		// the third form where the user's name resolved as a host: a dial error whose database holds no '@' - no arm
		// finds it, and the release note names it with the query that lists stored database names
		{place{"actions_log refused '/' then '?', a host that resolved (not rewritten)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, formZDial, ""}, idC},

		// a backquote in a name the driver prints between its backquotes: each cut still opens at the driver's own
		// opening and reads to its own closing backquote-colon (a name ending in a backquote included)
		{place{"pooler_state database '@' with a backquote", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, bqPooler, "connect to the pooler: " + storedDSNDatabaseWords}, idE},
		{place{"collection_log amcheck a database ending in a backquote", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'amcheck'`, bqEnd, "amcheck:postgres: connect: " + storedDSNResolveWords}, idE},
		{place{"collection_log pgbouncer query '@' and '/' with a backquote", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + bqFormY, "pgbouncer: connect to the pooler: " + storedDSNResolveWords}, idE},
		{place{"collection_dates pgbouncer '/' then '?' with a backquote", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: " + bqFormZ, "pgbouncer: connect to the pooler: " + storedDSNResolveWords}, idE},
		// a query value's '@' with no port: the password's head is in the user name, and its tail resolved
		{place{"actions_log refused a user name holding a '?', a dial line", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, userDial, "the monitoring login could not connect to check the target: " + storedDSNUserWords}, idE},
		// several hosts, one of which answered: bare lookup lines with no 'hostname resolving error'; the cut takes
		// the error from its own opening, its earlier lines with it
		{place{"collection_log roles a lookup before the '@' host, the last host refusing the sign-in", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'roles'`, pathHosts, "roles:postgres: connect: " + storedDSNHostWords}, idE},
		{place{"collection_dates schema a query '@' with no port, a lookup, the last host refusing the sign-in", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'schema'`, queryHosts, "schema:postgres: connect: " + storedDSNUserWords}, idE},
		// a harmless connect error of two lines before the matched one in the same note: kept whole
		{place{"collection_log roles a harmless connect error kept before the matched one", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'roles'`, harmlessFirst, harmlessKept + storedDSNHostWords}, idF},
		// places each arm alone rewrites: a database '@' with dial lines (the user's name resolved), and an '@'
		// lookup line beside another host's dial line (that host resolved, so no 'hostname resolving error')
		{place{"actions_log refused database '@' with dial lines", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, dbDial, "the monitoring login could not connect to check the target: " + storedDSNDatabaseWords}, idF},
		{place{"pooler_state an '@' lookup beside another host's dial line", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, atBeside, "connect to the pooler: " + storedDSNHostWords}, idF},
		// a real login form with an '@' in the user name and a server's refusal: kept
		{place{"actions_log failed Azure user@server sign-in (look-alike)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'failed'`, azure, ""}, idF},
		{place{"collection_log tables a lookup '@' outside the driver's opening", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'tables'`, bareLookup, "tables:postgres: dial tcp: " + storedDSNHostWords}, idF},
		{place{"collection_dates tables a resolve error outside the driver's opening", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'tables'`, bareResolve, "tables:postgres: " + storedDSNResolveWords}, idF},

		// the server's refusal of a setting's name holding a URL: an upper-case scheme, another scheme, a byte-order
		// mark before the scheme, in each table; a URL with no password part is cut too (the cut keys on a URL in the
		// server's own line, and what it removes is the refusal of a string no one meant as a setting); a refusal of a
		// name with no URL in it is kept
		{place{"pooler_state an upper-case scheme sent as a setting's name", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, "connect to the pooler: " + schemeErr("Postgres://app:Sc6mark"+schemeTail), "connect to the pooler: " + storedDSNSchemeWords}, idG},
		{place{"collection_log pgbouncer another scheme sent as a setting's name", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: connect to the pooler: " + schemeErr("postgresql+psycopg2://app:Sc7mark"+schemeTail), "pgbouncer: connect to the pooler: " + storedDSNSchemeWords}, idG},
		{place{"collection_dates pgbouncer a byte-order mark before the scheme", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: connect to the pooler: " + schemeErr(string(rune(0xFEFF))+"postgres://app:Sc8mark"+schemeTail), "pgbouncer: connect to the pooler: " + storedDSNSchemeWords}, idG},
		{place{"actions_log refused an upper-case scheme sent as a setting's name", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, "the monitoring login could not connect to check the target: " + schemeErr("Postgres://app:Sc9mark"+schemeTail), "the monitoring login could not connect to check the target: " + storedDSNSchemeWords}, idG},
		// no PostgreSQL driver writes this table; the arm runs on every table alike
		{place{"dbadash_repositories d5 a scheme sent as a setting's name", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d5'`, "connect: " + schemeErr("Postgres://app:Sd5mark"+schemeTail), storedDSNConnectWords}, name},
		{place{"collection_dates amcheck a URL with no password part sent as a setting's name", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'amcheck'`, "amcheck:postgres: connect: " + schemeErr("Postgres://db1.example.invalid:5432/app?sslmode"), "amcheck:postgres: connect: " + storedDSNSchemeWords}, idG},
		// the server's line outside the driver's opening (no 'failed to connect to `'), so the plain test is shown to
		// pass over no such text: the cut starts at the text's start, as no opening is there to start it
		{place{"collection_log amcheck a server's refusal of a URL outside the driver's opening", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'amcheck'`, "127.0.0.1:27327 (127.0.0.1): server error: FATAL: invalid configuration parameter name \"Postgres://app:Sb1mark" + schemeTail + "\" (SQLSTATE 42602)", storedDSNSchemeWords}, idG},
		// a setting's name with no URL refused at the connect: the fifth arm leaves it, the sixth rewrites it, as any
		// name refused at a connect
		{place{"collection_log indexes a refused setting's name with no URL", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'indexes'`, "indexes:db1: connect: " + schemeErr("my-setting"), "indexes:db1: connect: " + storedDSNNameWords}, idG},

		// the fifth arm's form on one line: a Unix-socket host gets no TLS attempt, so the driver writes its one
		// error after the opening and a space (the socket folder the default host where PGHOST is unset); the cut
		// starts at the driver's opening, so what stands before it is kept, as on the two-line form
		{place{"pooler_state an upper-case scheme on one line (a socket host)", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, "connect to the pooler: " + oneLine("Postgres://app:So1mark"+schemeTail), "connect to the pooler: " + storedDSNSchemeWords}, idH},
		{place{"collection_log pgbouncer another scheme on one line (a socket host)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer'`, "pgbouncer: connect to the pooler: " + oneLine("postgresql+psycopg2://app:So2mark"+schemeTail), "pgbouncer: connect to the pooler: " + storedDSNSchemeWords}, idH},
		{place{"collection_dates amcheck an upper-case scheme on one line (a socket host)", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'amcheck'`, "amcheck:postgres: connect: " + oneLine("Postgres://app:So3mark"+schemeTail), "amcheck:postgres: connect: " + storedDSNSchemeWords}, idH},
		{place{"actions_log refused an upper-case scheme on one line (a socket host)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, "the monitoring login could not connect to check the target: " + oneLine("Postgres://app:So4mark"+schemeTail), "the monitoring login could not connect to check the target: " + storedDSNSchemeWords}, idH},
		{place{"dbadash_repositories d6 a scheme on one line", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d6'`, "connect: " + oneLine("Postgres://app:So5mark"+schemeTail), storedDSNConnectWords}, name},
		// 13's refusal of a name with no '.' in it (13 took a name holding one as a setting): the same arm
		{place{"collection_log schema 13's refusal of a dot-less name", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'schema'`, "schema:postgres: connect: " + opening("postgres", "postgres") + nt + "127.0.0.1:27313 (127.0.0.1): tls error: server refused TLS connection" + nt + "127.0.0.1:27313 (127.0.0.1): server error: FATAL: unrecognized configuration parameter \"Postgres://app:So6mark@localhost:5432/app?sslmode\" (SQLSTATE 42704)", "schema:postgres: connect: " + storedDSNSchemeWords}, idH},

		// the sixth arm: a keyword=value string whose password held an unquoted space ('password=Ab3 Tn1mark=1'),
		// on a server that let the login in with no password check, refused the tail's name at the connect; the
		// refusal names it, on one line (a socket host) or after a TLS refusal (a TCP host), in each table
		{place{"pooler_state a tail's name refused at the connect", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, "connect to the pooler: " + tailTCP("Tn1mark"), "connect to the pooler: " + storedDSNNameWords}, idI},
		{place{"collection_log tables a tail's name refused at the connect (a socket host)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'tables'`, "tables:postgres: connect: " + tailSock("Tn2mark"), "tables:postgres: connect: " + storedDSNNameWords}, idI},
		{place{"collection_dates roles a tail's name refused at the connect", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'roles'`, "roles:postgres: connect: " + tailTCP("Tn3mark"), "roles:postgres: connect: " + storedDSNNameWords}, idI},
		{place{"actions_log failed a tail's name refused at the connect (a socket host)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'failed'`, "the actions login could not connect: " + tailSock("Tn4mark"), "the actions login could not connect: " + storedDSNNameWords}, idI},
		{place{"dbadash_repositories d7 a tail's name refused at the connect", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d7'`, "connect: " + tailTCP("Tn5mark"), storedDSNConnectWords}, name},
		// a refusal of a setting outside a connect (a query's SET, no driver opening and no 'server error: '): kept
		{place{"collection_log indexes a setting refused outside a connect (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'indexes'`, `indexes:db1: ERROR: unrecognized configuration parameter "pg_stat_statements.track" (SQLSTATE 42704)`, ""}, idI},
		// the sixth arm's other codes, a place a table: a refused value, a real setting's name the login may not set,
		// one set only at the server's start, and a database the login may not connect to (that 42501 loses the
		// database's name with the rest: the words say the server refused the sign-in or a setting)
		{place{"pooler_state a tail's value refused at the connect", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, "connect to the pooler: " + refusedTCP(`invalid value for parameter "client_min_messages": "Tv1mark"`, "22023"), "connect to the pooler: " + storedDSNNameWords}, idJ},
		{place{"collection_log tables a setting the login may not set (a socket host)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'tables'`, "tables:postgres: connect: " + refusedSock(`permission denied to set parameter "log_statement"`, "42501"), "tables:postgres: connect: " + storedDSNNameWords}, idJ},
		{place{"collection_dates roles a setting set only at the server's start", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'roles'`, "roles:postgres: connect: " + refusedTCP(`parameter "shared_buffers" cannot be changed without restarting the server`, "55P02"), "roles:postgres: connect: " + storedDSNNameWords}, idJ},
		{place{"actions_log refused a database the login may not connect to", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, "the monitoring login could not connect to check the target: " + refusedTCP(`permission denied for database "Kx9db"`, "42501"), "the monitoring login could not connect to check the target: " + storedDSNNameWords}, idJ},
		{place{"dbadash_repositories d8 a tail's value refused at the connect", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d8'`, "connect: " + refusedTCP(`invalid value for parameter "client_min_messages": "Tv2mark"`, "22023"), storedDSNConnectWords}, name},
		// a value refused outside a connect (a query's SET, no server's line): kept
		{place{"collection_log indexes a value refused outside a connect (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'indexes'`, `indexes:db1: ERROR: invalid value for parameter "work_mem": "x" (SQLSTATE 22023)`, ""}, idJ},
		// EXPLAIN ANALYZE's two connects as v0.3.0 and v0.3.1 stored them (they connected outside the helper): the
		// monitoring login's server check refused, the explain login's connect failed
		{place{"actions_log refused EXPLAIN ANALYZE's server check, a tail's name refused", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, "the monitoring login could not connect to check the server: " + tailTCP("Tk1mark"), "the monitoring login could not connect to check the server: " + storedDSNNameWords}, idK},
		// two connect errors on one line, the first a sign-in the server refused (no arm's), the second a tail's name:
		// the cut starts at the second's opening and the first stays whole
		{place{"collection_log roles two errors on one line, the second a tail's name", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'roles'`,
			"roles:db1: connect: " + opening("u", "db1") + " h (h): server error: FATAL: password authentication failed for user \"u\" (SQLSTATE 28P01); roles:db2: connect: " + opening("u", "db2") + " h (h): server error: FATAL: unrecognized configuration parameter \"Tk4mark\" (SQLSTATE 42704)",
			"roles:db1: connect: " + opening("u", "db1") + " h (h): server error: FATAL: password authentication failed for user \"u\" (SQLSTATE 28P01); roles:db2: connect: " + storedDSNNameWords}, idK},
		// a kept connect error, then on the same line a query's error under a code that is not kept (no server's
		// line of its own): the sixth arm stops at the first SQLSTATE, so neither is rewritten
		{place{"collection_log tables a kept connect error, then a query's error (look-alike)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'tables'`,
			"tables:db1: connect: " + opening("u", "db1") + " h (h): server error: FATAL: password authentication failed for user \"u\" (SQLSTATE 28P01); indexes:db1: ERROR: unrecognized configuration parameter \"pg_stat_statements.track\" (SQLSTATE 42704)", ""}, idK},
		// the sixth arm by the code alone: a connect error under any code but the five kept ones is rewritten, the
		// five are kept as they stand
		{place{"collection_log extensions a library a setting names (58P01)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'extensions'`, "extensions:postgres: connect: " + refusedTCP(`could not access file "$libdir/plugins/Tk5mark": No such file or directory`, "58P01"), "extensions:postgres: connect: " + storedDSNNameWords}, idK},
		{place{"collection_dates extensions an internal error at the connect (XX000)", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'extensions'`, "extensions:postgres: connect: " + refusedSock("cache lookup failed for relation 1", "XX000"), "extensions:postgres: connect: " + storedDSNNameWords}, idK},
		// on this table every 'connect: ' reason is the DBA Dash read's open error and is replaced whole, kept codes too
		{place{"dbadash_repositories d9 a database that does not exist (replaced whole)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d9'`, "connect: " + refusedTCP(`database "Kd9db" does not exist`, "3D000"), storedDSNConnectWords}, name},
		// the DBA Dash repository's read as v0.3.0 and v0.3.1 stored it for a key=value string whose password held a
		// ';' written as it is: a port in its tail, the dial's text naming it; an authenticator in its tail, named back
		{place{"dbadash_repositories d10 a port a password's tail gave", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d10'`, "connect: unable to open tcp connection with host 'sql1.example:45511': dial tcp 10.0.0.9:45511: connect: connection refused", storedDSNConnectWords}, name},
		{place{"dbadash_repositories d11 an authenticator a password's tail gave", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d11'`, "connect: provider Wv4mark not found", storedDSNConnectWords}, name},
		{place{"dbadash_repositories d12 another driver's provider words (replaced whole)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d12'`, "connect: no credential provider was found for this sign-in", storedDSNConnectWords}, name},
		// the other texts a ';' tail made, as v0.3.0 and v0.3.1 stored them (msdsn conn_str.go L449 and L322, the
		// server's errors as the driver's Error() writes them - each error of All as 'mssql: <message> (<number>)', a
		// line break between two, error.go L27-39; a refused sign-in's form as v0.3.1 stores it from SQL Server 2022; a
		// database the login cannot open as 4060 then 18456, token.go getError, the shape of a server that sends both
		// (SQL Server 2017 and 2022 send 4063 alone, a text the same 'connect: ' prefix takes) - protocol.go L40, tds.go's TLS
		// handshake), each with a mark; and the read's reasons that hold no driver text of a failed open, kept byte for
		// byte
		{place{"dbadash_repositories d13 a tail's port the parse refused", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d13'`, `dsn: invalid tcp port 'Wp13mark': strconv.ParseUint: parsing "Wp13mark": invalid syntax`, storedDSNTextWords}, name},
		{place{"dbadash_repositories d14 a tail's encrypt the parse refused", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d14'`, "dsn: invalid encrypt 'We14mark'", storedDSNTextWords}, name},
		{place{"dbadash_repositories d15 a tail's user the server named", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d15'`, "connect: mssql: Login failed for user 'Wu15mark'. (18456)", storedDSNConnectWords}, name},
		{place{"dbadash_repositories d16 a tail's instance name the Browser named", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d16'`, "connect: no instance matching 'WI16MARK' returned from host 'sql1'", storedDSNConnectWords}, name},
		{place{"dbadash_repositories d17 a tail's certificate host the TLS handshake named", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d17'`, "connect: TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for sql1.corp, not Wt17mark", storedDSNConnectWords}, name},
		{place{"dbadash_repositories d18 a tail's database the server named (4060)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d18'`, `connect: mssql: Cannot open database "Wd18mark" requested by the login. The login failed. (4060)` + "\n" + `mssql: Login failed for user 'u'. (18456)`, storedDSNConnectWords}, name},
		{place{"dbadash_repositories d19 no driver text (kept)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d19'`, "the dsn resolved to nothing (an unset env: variable or an unreadable file:)", ""}, name},
		{place{"dbadash_repositories d20 a query's error after a connect that opened (kept)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d20'`, "dbo.Summary: mssql: Invalid object name 'dbo.Summary'.", ""}, name},
		{place{"dbadash_repositories d21 the words this file writes (kept)", `SELECT reason FROM pgvigil.dbadash_repositories WHERE repository = $1 || '-d21'`, storedDSNConnectWords, ""}, name},
		{place{"collection_log vacuum_tables a server shutting down (kept)", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'vacuum_tables'`, "vacuum_tables:postgres: connect: " + refusedSock("the database system is shutting down", "57P03"), ""}, idK},
		{place{"pooler_state a replication value refused before the sign-in", `SELECT reason FROM pgvigil.pooler_state WHERE instance_id = $1`, "connect to the pooler: " + refusedTCP(`invalid value for parameter "replication": "Tk3mark"`, "22023"), "connect to the pooler: " + storedDSNNameWords}, idK},
		{place{"actions_log failed EXPLAIN ANALYZE's explain login, a tail's value refused (a socket host)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'failed'`, "the explain login could not connect to database app: " + refusedSock(`invalid value for parameter "client_min_messages": "Tk2mark"`, "22023"), "the explain login could not connect to database app: " + storedDSNNameWords}, idK},
		// a sign-in refused at the connect with a lookup of another host before it: kept (no arm reads a lookup with
		// no '@' in its name, nor a refused sign-in)
		{place{"actions_log refused Azure two hosts, one not resolved (look-alike)", `SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1 AND outcome = 'refused'`, "the monitoring login could not connect to check the target: " + opening("admin@srv", "postgres") + nt + "lookup srv2.postgres.database.azure.com on 127.0.0.53:53: no such host" + nt + "10.0.0.4:5432 (srv.postgres.database.azure.com): server error: FATAL: password authentication failed for user \"admin@srv\" (SQLSTATE 28P01)", ""}, idI},
		// the eighth arm on the columns the DBA Dash read's prefix does not take: a name holding a line break (a bare
		// ODBC value runs to the next ';'), a name at the text's start (its '\1' puts back nothing), and another text's
		// 'provider ... not found' with no ': ' before 'provider' (kept)
		{place{"collection_log locks an authenticator's name holding a line break", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'locks'`, "locks:sql1: connect: provider Wn22\nmark not found", "locks:sql1: connect: " + storedDSNProviderWords}, idJ},
		{place{"collection_log waits an authenticator's name at the text's start", `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'waits'`, "provider Wq24mark not found", storedDSNProviderWords}, idJ},
		{place{"collection_dates locks a credential provider not found (look-alike)", `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'locks'`, "locks:sql1: connect: credential provider Wc23 not found", ""}, idJ},
	}
	for _, m := range more {
		places = append(places, m.p)
		readArg[m.p.label] = m.arg
	}
	at := time.Now().UTC().Truncate(time.Second)
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'schema', $2, 1, 'partial', $4), ($1, 'indexes', $2, 1, 'partial', $5), ($1, 'roles', $2, 1, 'error', $6)`,
			[]any{id, at, places[0].stored, places[1].stored, places[2].stored, places[3].stored}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'schema', $2, 1, 'error', $4), ($1, 'indexes', $2, 1, 'partial', $5)`,
			[]any{id, at, places[4].stored, places[5].stored, places[6].stored}},
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{id, at, places[7].stored}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES
  ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4), ($1, $2, $3, 'u', 'terminate', 12, 'r', 'failed', $5), ($1, $2, $3, 'u', 'terminate', 12, 'r', 'done', $6)`,
			[]any{id, name, at, places[8].stored, places[9].stored, places[10].stored}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES
  ($1 || '-d1', 'not read', $2, $5), ($1 || '-d2', 'not read', $3, $5), ($1 || '-d3', 'not read', $4, $5)`,
			[]any{name, places[11].stored, places[12].stored, places[13].stored, at}},
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $4, 'error', $5), ($2, $4, 'error', $6), ($3, $4, 'error', $7)`,
			[]any{idB, idC, idD, at, atPooler, dbPooler, resolvePooler}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'amcheck', $2, 1, 'partial', $4), ($1, 'roles', $2, 1, 'partial', $5), ($1, 'tables', $2, 1, 'partial', $6)`,
			[]any{idB, at, "pgbouncer: " + atPooler, atReader, joined, dial}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'schema', $2, 1, 'partial', $4), ($1, 'extensions', $2, 1, 'partial', $5)`,
			[]any{idB, at, "pgbouncer: " + dbPooler, resolveReader, realHost}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES
  ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4), ($1, $2, $3, 'u', 'terminate', 12, 'r', 'failed', $5), ($1, $2, $3, 'u', 'terminate', 12, 'r', 'done', $6)`,
			[]any{idB, name + "-b", at, dbRefused, atFailed, dbOutside}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d4', 'not read', $2, $3)`,
			[]any{name, mssqlLookup, at}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'amcheck', $2, 1, 'partial', $3), ($1, 'pgbouncer', $2, 1, 'partial', $4)`,
			[]any{idC, at, formX, "pgbouncer: " + formY}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'pgbouncer', $2, 1, 'partial', $3)`,
			[]any{idC, at, "pgbouncer: " + formZ}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4)`,
			[]any{idC, name + "-c", at, formZDial}},
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $3, 'error', $4), ($2, $3, 'error', $5)`,
			[]any{idE, idF, at, bqPooler, atBeside}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'amcheck', $3, 1, 'partial', $4), ($1, 'pgbouncer', $3, 1, 'partial', $5), ($1, 'roles', $3, 1, 'partial', $6), ($2, 'roles', $3, 1, 'partial', $7)`,
			[]any{idE, idF, at, bqEnd, "pgbouncer: " + bqFormY, pathHosts, harmlessFirst}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'schema', $2, 1, 'partial', $4)`,
			[]any{idE, at, "pgbouncer: " + bqFormZ, queryHosts}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES
  ($1, $2, $5, 'u', 'terminate', 12, 'r', 'refused', $6), ($3, $4, $5, 'u', 'terminate', 12, 'r', 'refused', $7), ($3, $4, $5, 'u', 'terminate', 12, 'r', 'failed', $8)`,
			[]any{idE, name + "-e", idF, name + "-f", at, userDial, dbDial, azure}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'tables', $2, 1, 'partial', $3)`,
			[]any{idF, at, bareLookup}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'tables', $2, 1, 'partial', $3)`,
			[]any{idF, at, bareResolve}},
	}
	// the sixth arm's places, read from the list by label
	byLabel := map[string]string{}
	for _, p := range places {
		byLabel[p.label] = p.stored
	}
	seed = append(seed, []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{idG, at, byLabel["pooler_state an upper-case scheme sent as a setting's name"]}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'indexes', $2, 1, 'partial', $4), ($1, 'amcheck', $2, 1, 'partial', $5)`,
			[]any{idG, at, byLabel["collection_log pgbouncer another scheme sent as a setting's name"], byLabel["collection_log indexes a refused setting's name with no URL"],
				byLabel["collection_log amcheck a server's refusal of a URL outside the driver's opening"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'amcheck', $2, 1, 'partial', $4)`,
			[]any{idG, at, byLabel["collection_dates pgbouncer a byte-order mark before the scheme"], byLabel["collection_dates amcheck a URL with no password part sent as a setting's name"]}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4)`,
			[]any{idG, name + "-g", at, byLabel["actions_log refused an upper-case scheme sent as a setting's name"]}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d5', 'not read', $2, $3)`,
			[]any{name, byLabel["dbadash_repositories d5 a scheme sent as a setting's name"], at}},
		// the fifth arm on one line, and 13's dot-less name
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{idH, at, byLabel["pooler_state an upper-case scheme on one line (a socket host)"]}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'pgbouncer', $2, 1, 'partial', $3), ($1, 'schema', $2, 1, 'partial', $4)`,
			[]any{idH, at, byLabel["collection_log pgbouncer another scheme on one line (a socket host)"], byLabel["collection_log schema 13's refusal of a dot-less name"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'amcheck', $2, 1, 'partial', $3)`,
			[]any{idH, at, byLabel["collection_dates amcheck an upper-case scheme on one line (a socket host)"]}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4)`,
			[]any{idH, name + "-h", at, byLabel["actions_log refused an upper-case scheme on one line (a socket host)"]}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d6', 'not read', $2, $3)`,
			[]any{name, byLabel["dbadash_repositories d6 a scheme on one line"], at}},
		// the sixth arm
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{idI, at, byLabel["pooler_state a tail's name refused at the connect"]}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'tables', $2, 1, 'partial', $3), ($1, 'indexes', $2, 1, 'partial', $4)`,
			[]any{idI, at, byLabel["collection_log tables a tail's name refused at the connect (a socket host)"], byLabel["collection_log indexes a setting refused outside a connect (look-alike)"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'roles', $2, 1, 'partial', $3)`,
			[]any{idI, at, byLabel["collection_dates roles a tail's name refused at the connect"]}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES
  ($1, $2, $3, 'u', 'terminate', 12, 'r', 'failed', $4), ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $5)`,
			[]any{idI, name + "-i", at, byLabel["actions_log failed a tail's name refused at the connect (a socket host)"], byLabel["actions_log refused Azure two hosts, one not resolved (look-alike)"]}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d7', 'not read', $2, $3)`,
			[]any{name, byLabel["dbadash_repositories d7 a tail's name refused at the connect"], at}},
		// the sixth arm's other codes
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{idJ, at, byLabel["pooler_state a tail's value refused at the connect"]}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'tables', $2, 1, 'partial', $3), ($1, 'indexes', $2, 1, 'partial', $4)`,
			[]any{idJ, at, byLabel["collection_log tables a setting the login may not set (a socket host)"], byLabel["collection_log indexes a value refused outside a connect (look-alike)"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'roles', $2, 1, 'partial', $3)`,
			[]any{idJ, at, byLabel["collection_dates roles a setting set only at the server's start"]}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail) VALUES ($1, $2, $3, 'u', 'terminate', 12, 'r', 'refused', $4)`,
			[]any{idJ, name + "-j", at, byLabel["actions_log refused a database the login may not connect to"]}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d8', 'not read', $2, $3)`,
			[]any{name, byLabel["dbadash_repositories d8 a tail's value refused at the connect"], at}},
		{`INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, reason) VALUES ($1, $2, 'error', $3)`,
			[]any{idK, at, byLabel["pooler_state a replication value refused before the sign-in"]}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES
  ($1, 'roles', $2, 1, 'partial', $3), ($1, 'extensions', $2, 1, 'partial', $4), ($1, 'vacuum_tables', $2, 1, 'partial', $5),
  ($1, 'tables', $2, 1, 'partial', $6)`,
			[]any{idK, at, byLabel["collection_log roles two errors on one line, the second a tail's name"], byLabel["collection_log extensions a library a setting names (58P01)"], byLabel["collection_log vacuum_tables a server shutting down (kept)"],
				byLabel["collection_log tables a kept connect error, then a query's error (look-alike)"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'extensions', $2, 1, 'partial', $3)`,
			[]any{idK, at, byLabel["collection_dates extensions an internal error at the connect (XX000)"]}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d9', 'not read', $2, $3)`,
			[]any{name, byLabel["dbadash_repositories d9 a database that does not exist (replaced whole)"], at}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d10', 'not read', $2, $5), ($1 || '-d11', 'not read', $3, $5), ($1 || '-d12', 'not read', $4, $5)`,
			[]any{name, byLabel["dbadash_repositories d10 a port a password's tail gave"], byLabel["dbadash_repositories d11 an authenticator a password's tail gave"], byLabel["dbadash_repositories d12 another driver's provider words (replaced whole)"], at}},
		{`INSERT INTO pgvigil.dbadash_repositories (repository, status, reason, read_at) VALUES ($1 || '-d13', 'not read', $2, $11),
  ($1 || '-d14', 'not read', $3, $11), ($1 || '-d15', 'not read', $4, $11), ($1 || '-d16', 'not read', $5, $11),
  ($1 || '-d17', 'not read', $6, $11), ($1 || '-d18', 'not read', $7, $11), ($1 || '-d19', 'not read', $8, $11),
  ($1 || '-d20', 'not read', $9, $11), ($1 || '-d21', 'not read', $10, $11)`,
			[]any{name, byLabel["dbadash_repositories d13 a tail's port the parse refused"], byLabel["dbadash_repositories d14 a tail's encrypt the parse refused"],
				byLabel["dbadash_repositories d15 a tail's user the server named"], byLabel["dbadash_repositories d16 a tail's instance name the Browser named"],
				byLabel["dbadash_repositories d17 a tail's certificate host the TLS handshake named"], byLabel["dbadash_repositories d18 a tail's database the server named (4060)"],
				byLabel["dbadash_repositories d19 no driver text (kept)"], byLabel["dbadash_repositories d20 a query's error after a connect that opened (kept)"],
				byLabel["dbadash_repositories d21 the words this file writes (kept)"], at}},
		{`INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'locks', $2, 1, 'error', $3), ($1, 'waits', $2, 1, 'error', $4)`,
			[]any{idJ, at, byLabel["collection_log locks an authenticator's name holding a line break"], byLabel["collection_log waits an authenticator's name at the text's start"]}},
		{`INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'locks', $2, 1, 'error', $3)`,
			[]any{idJ, at, byLabel["collection_dates locks a credential provider not found (look-alike)"]}},
		// EXPLAIN ANALYZE's rows: no pid, the database and the statement (0029)
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, reason, outcome, detail, datname, statement) VALUES
  ($1, $2, $3, 'u', 'explain_analyze', 'r', 'refused', $4, 'app', 'SELECT 1'), ($1, $2, $3, 'u', 'explain_analyze', 'r', 'failed', $5, 'app', 'SELECT 1')`,
			[]any{idK, name + "-k", at, byLabel["actions_log refused EXPLAIN ANALYZE's server check, a tail's name refused"], byLabel["actions_log failed EXPLAIN ANALYZE's explain login, a tail's value refused (a socket host)"]}},
	}...)
	for _, s := range seed {
		if _, err := conn.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	// triggers of the row's own: enabled (collection_dates, as the triggers of later versions are), enabled always
	// (actions_log), enabled for replication (dbadash_repositories) and disabled (pooler_state); each counts its
	// fires for this row's own rows only
	sch := pgx.Identifier{"storeddsn_" + key}.Sanitize()
	trg := map[string]string{"collection_dates": "storeddsn_o_" + key, "actions_log": "storeddsn_a_" + key,
		"pooler_state": "storeddsn_d_" + key, "dbadash_repositories": "storeddsn_r_" + key}
	ownIDs := fmt.Sprintf("NEW.instance_id IN (%d, %d, %d, %d, %d, %d, %d, %d, %d, %d, %d)", id, idB, idC, idD, idE, idF, idG, idH, idI, idJ, idK)
	own := map[string]string{
		"collection_dates":     ownIDs,
		"actions_log":          ownIDs,
		"pooler_state":         ownIDs,
		"dbadash_repositories": "NEW.repository LIKE '" + name + "-%'",
	}
	t.Cleanup(func() {
		bg := context.Background()
		for tab, tg := range trg {
			_, _ = conn.Exec(bg, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON pgvigil.%s`, pgx.Identifier{tg}.Sanitize(), tab))
		}
		_, _ = conn.Exec(bg, `DROP SCHEMA IF EXISTS `+sch+` CASCADE`)
	})
	makeTriggers := func(c *pgx.Conn) {
		t.Helper()
		for _, q := range []string{
			`CREATE SCHEMA ` + sch,
			`CREATE TABLE ` + sch + `.fires (tab text)`,
			`CREATE FUNCTION ` + sch + `.fire() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN INSERT INTO ` + sch + `.fires VALUES (TG_TABLE_NAME); RETURN NULL; END $f$`,
		} {
			if _, err := c.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		for tab, tg := range trg {
			q := fmt.Sprintf(`CREATE TRIGGER %s AFTER UPDATE ON pgvigil.%s FOR EACH ROW WHEN (%s) EXECUTE FUNCTION %s.fire()`,
				pgx.Identifier{tg}.Sanitize(), tab, own[tab], sch)
			if _, err := c.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		for _, q := range []string{
			fmt.Sprintf(`ALTER TABLE pgvigil.actions_log ENABLE ALWAYS TRIGGER %s`, pgx.Identifier{trg["actions_log"]}.Sanitize()),
			fmt.Sprintf(`ALTER TABLE pgvigil.pooler_state DISABLE TRIGGER %s`, pgx.Identifier{trg["pooler_state"]}.Sanitize()),
			fmt.Sprintf(`ALTER TABLE pgvigil.dbadash_repositories ENABLE REPLICA TRIGGER %s`, pgx.Identifier{trg["dbadash_repositories"]}.Sanitize()),
		} {
			if _, err := c.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	makeTriggers(conn)

	// apply runs the file again: its schema_version row taken out, then Migrate; on a store other packages migrate at
	// the same time, another Migrate can apply it first, so what is checked is that its row stands after, not that
	// this call applied it (the count is logged). schemaRowLock is held from the DELETE until the row stands again; on
	// a failed apply it is given back at once and the closing Migrate puts the row back
	apply := func(when string) {
		t.Helper()
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, schemaRowLock); err != nil {
			t.Fatalf("%s: the schema row lock: %v", when, err)
		}
		defer func() {
			if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, schemaRowLock); err != nil {
				t.Errorf("%s: giving back the schema row lock: %v", when, err)
			}
		}()
		if _, err := conn.Exec(ctx, `DELETE FROM pgvigil.schema_version WHERE version = $1`, storedDSNTextFile); err != nil {
			t.Fatal(err)
		}
		n, err := r.Migrate(ctx)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		t.Logf("%s: this migrate applied %d files", when, n)
		var stands bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pgvigil.schema_version WHERE version = $1)`, storedDSNTextFile).Scan(&stands); err != nil {
			t.Fatal(err)
		}
		if !stands {
			t.Errorf("%s: %s's schema_version row does not stand after the migrate", when, storedDSNTextFile)
		}
	}
	readOn := func(c *pgx.Conn) map[string]string {
		t.Helper()
		got := map[string]string{}
		for _, p := range places {
			var v string
			var arg any = id
			if strings.Contains(p.read, "dbadash_repositories") {
				arg = name
			}
			if a, ok := readArg[p.label]; ok {
				arg = a
			}
			if err := c.QueryRow(ctx, p.read, arg).Scan(&v); err != nil {
				t.Fatalf("%s: %v", p.label, err)
			}
			got[p.label] = v
		}
		return got
	}
	read := func() map[string]string {
		t.Helper()
		return readOn(conn)
	}
	triggersOn := func(c *pgx.Conn, when string) {
		t.Helper()
		for tab, want := range map[string]string{"collection_dates": "O", "actions_log": "A", "pooler_state": "D", "dbadash_repositories": "R"} {
			var got string
			if err := c.QueryRow(ctx, `SELECT tgenabled::text FROM pg_trigger WHERE tgname = $1`, trg[tab]).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s's trigger: tgenabled %q %s, want %q as before", tab, got, when, want)
			}
		}
	}
	triggersAsBefore := func(when string) {
		t.Helper()
		triggersOn(conn, when)
	}

	// A failed apply leaves every text and every trigger as it was: the file runs in one transaction, as Migrate runs
	// it, so a check that refuses the rewritten actions_log text - the fourth table, after three tables are rewritten
	// and while actions_log's own trigger is turned off - takes the whole file back. It runs on a database of its own,
	// made for this row, migrated, given the row's instances under the same ids, its texts and its four triggers, and
	// dropped when the row ends: the check takes actions_log whole and the file then takes the other four tables one
	// by one, and on the store every package of go test ./... shares, a session of another package that holds one of
	// those tables and then waits on actions_log makes a deadlock of two tests (SQLSTATE 40P01), not a fault of the
	// file. The store's own pool reads pg_locks while the check's lock on actions_log is held: no relation lock of that
	// transaction is on the store, and some are in the database of its own. The transaction is rolled back, so the file's
	// schema_version row there stands as it was. (A guard: PostgreSQL takes a trigger's ENABLE and DISABLE back with
	// the transaction, and the file's rewrite is one DO block after its one SET LOCAL, so no one line of the file
	// turns this red.)
	failDB := "storeddsnfail_" + key
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{failDB}.Sanitize()); err != nil {
		t.Fatalf("CREATE DATABASE %s: %v", failDB, err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{failDB}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("DROP DATABASE %s: %v", failDB, err)
		}
	})
	fcfg, err := pgdsn.ParsePool(dsn, "the repository dsn")
	if err != nil {
		t.Fatal(err)
	}
	fcfg.ConnConfig.Database = failDB
	fpool, err := pgdsn.NewPool(ctx, fcfg)
	if err != nil {
		t.Fatalf("the pool on %s: %v", failDB, err)
	}
	// closed after the connection below is given back, and before the database is dropped
	t.Cleanup(fpool.Close)
	if _, err := (&Repo{pool: fpool}).Migrate(ctx); err != nil {
		t.Fatalf("migrate %s: %v", failDB, err)
	}
	fc, err := fpool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fc.Release)
	failConn := fc.Conn()
	for _, in := range owned {
		if _, err := failConn.Exec(ctx, `INSERT INTO pgvigil.instances (instance_id, name, platform) VALUES ($1, $2, 'postgres')`, in.id, in.name); err != nil {
			t.Fatalf("%s's instance in %s: %v", in.name, failDB, err)
		}
	}
	for _, s := range seed {
		if _, err := failConn.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed in %s: %v", failDB, err)
		}
	}
	makeTriggers(failConn)
	var appliedAt time.Time
	if err := failConn.QueryRow(ctx, `SELECT applied_at FROM pgvigil.schema_version WHERE version = $1`, storedDSNTextFile).Scan(&appliedAt); err != nil {
		t.Fatalf("%s's schema_version row before the failed apply: %v", storedDSNTextFile, err)
	}
	body, err := migrations.ReadFile("sql/" + storedDSNTextFile)
	if err != nil {
		t.Fatal(err)
	}
	chk := "storeddsn_fail_" + key
	applyConn := failConn
	tx, err := applyConn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE pgvigil.actions_log ADD CONSTRAINT `+pgx.Identifier{chk}.Sanitize()+
		` CHECK (strpos(coalesce(detail, ''), '`+strings.ReplaceAll(storedDSNTextWords, "'", "''")+`') = 0) NOT VALID`); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	// read while the check's lock on actions_log is held: the file's error further down aborts the transaction at
	// once, and an aborted transaction holds no lock while it waits for its ROLLBACK
	var onStore, elsewhere int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE l.database = d.oid), count(*) FILTER (WHERE l.database <> d.oid)
  FROM pg_locks l, pg_database d WHERE d.datname = current_database() AND l.locktype = 'relation' AND l.pid = $1`,
		applyConn.PgConn().PID()).Scan(&onStore, &elsewhere); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("the failed apply's locks: %v", err)
	}
	_, ferr := tx.Exec(ctx, string(body))
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if onStore != 0 {
		t.Errorf("the failed apply held %d relation locks on the store every package shares, want 0 (its locks are its own database's)", onStore)
	}
	if elsewhere == 0 {
		t.Errorf("the failed apply held no relation lock in %s: the lock read finds nothing", failDB)
	}
	if ferr == nil || !strings.Contains(ferr.Error(), chk) {
		t.Errorf("the file under a check that refuses its rewrite: error %v; want the check %s's own error", ferr, chk)
	}
	afterFail := readOn(failConn)
	for _, p := range places {
		if afterFail[p.label] != p.stored {
			t.Errorf("%s after the failed apply:\n got %q\nwant %q (as stored)", p.label, afterFail[p.label], p.stored)
		}
	}
	triggersOn(failConn, "after the failed apply")
	// the file's schema_version row as it was (a guard: the file writes no schema_version row, and its transaction
	// was rolled back)
	var appliedAfter time.Time
	if err := failConn.QueryRow(ctx, `SELECT applied_at FROM pgvigil.schema_version WHERE version = $1`, storedDSNTextFile).Scan(&appliedAfter); err != nil {
		t.Errorf("%s's schema_version row after the failed apply: %v", storedDSNTextFile, err)
	} else if !appliedAfter.Equal(appliedAt) {
		t.Errorf("%s's schema_version row after the failed apply: applied at %s, was %s", storedDSNTextFile, appliedAfter, appliedAt)
	}

	// Both forms on the one seed: the file (a statement an arm a table) and the same arms nested in one statement a
	// table, kept under testdata as a second reading of the file's arms and never shipped; each runs twice in a
	// transaction of the row's own that is rolled back. Every place ends byte-equal under the two, and the second run
	// of each writes no row: no place's row moves (its ctid is the same).
	oracle, err := os.ReadFile("testdata/stored_dsn_text_one_statement.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctids := func() map[string]string {
		t.Helper()
		got := map[string]string{}
		for _, p := range places {
			var v string
			var arg any = id
			if strings.Contains(p.read, "dbadash_repositories") {
				arg = name
			}
			if a, ok := readArg[p.label]; ok {
				arg = a
			}
			from := strings.Index(p.read, " FROM")
			if from < 0 {
				t.Fatalf("%s's read holds no FROM: %q", p.label, p.read)
			}
			q := "SELECT ctid::text" + p.read[from:]
			if err := conn.QueryRow(ctx, q, arg).Scan(&v); err != nil {
				t.Fatalf("%s's ctid: %v", p.label, err)
			}
			got[p.label] = v
		}
		return got
	}
	twice := func(form string, sql string) map[string]string {
		t.Helper()
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", form, err)
		}
		got := read()
		before := ctids()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%s, the second run: %v", form, err)
		}
		for label, c := range ctids() {
			if c != before[label] {
				t.Errorf("%s: the second run wrote %s's row again (ctid %s, was %s)", form, label, c, before[label])
			}
		}
		return got
	}
	byFile := twice("the file", string(body))
	nested := twice("the arms nested in one statement", string(oracle))
	for _, p := range places {
		if byFile[p.label] != nested[p.label] {
			t.Errorf("%s under the two forms:\n  the file %q\n    nested %q", p.label, byFile[p.label], nested[p.label])
		}
	}

	// apply below takes the file's schema_version row out for a moment: a row that stops between the take and its
	// Migrate would leave a store whose schema is not current, so the row's last act is a Migrate (it runs before the
	// repository closes, and finds nothing to do when the row stands)
	t.Cleanup(func() {
		if _, err := r.Migrate(context.Background()); err != nil {
			t.Errorf("the closing migrate: %v", err)
		}
	})
	apply("the first apply")
	first := read()
	for _, p := range places {
		want := p.want
		if want == "" {
			want = p.stored
		}
		if first[p.label] != want {
			t.Errorf("%s:\n got %q\nwant %q", p.label, first[p.label], want)
		}
		for _, m := range []string{"Zq9mark", "Uq7mark", "Rd7mark", "Mn4mark", "Ac5mark", " at index ", "Pb2mark", "Pz9mark", "Hp6mid",
			"Pq7mark", "Rd8mark", "Rq7mark", "Mn9mark", "Ac6mark", "Jn4mark", "Jn5mark", "db.example.invalid", "lookup ", "127.0.0.53", "Bx7mark", "Hy7mark", "Dy7mark", "Dz7mark",
			"Pz`8mark", "Hp5mid", "De5mark", "He5mark", "Dy`8mark", "Hy8mark", "Dz`9mark", "Kx9mark", "Kt9mark", "N3mark", "X3mark", "N2mark", "Qp2mark",
			"N4mark", "X4mark", "Mk3mark", "Pb3mark", "Ls5mark", "Lr5mark", "Sc6mark", "Sc7mark", "Sc8mark", "Sc9mark", "Sd5mark", "Sb1mark",
			"So1mark", "So2mark", "So3mark", "So4mark", "So5mark", "So6mark", "Tn1mark", "Tn2mark", "Tn3mark", "Tn4mark", "Tn5mark", "my-setting",
			"Tv1mark", "Tv2mark", "client_min_messages", "log_statement", "shared_buffers", "Kx9db", "invalid value for parameter",
			"permission denied to set parameter", "cannot be changed",
			"invalid configuration parameter name", "unrecognized configuration parameter", "server error: ",
			"Wp13mark", "We14mark", "Wu15mark", "WI16MARK", "Wt17mark", "Wd18mark", "Kd9db", "Wv4mark", "45511", "Wn22", "Wq24mark",
			// a rewritten text holds no '://' (the fifth arm's key), so a later read of it never finds a URL there
			"://"} {
			// a string the place's own want holds is not looked for: that want keeps another, unrelated error whole
			// (two errors on one line), and the comparison above pins its text byte for byte
			if p.want != "" && !strings.Contains(p.want, m) && strings.Contains(first[p.label], m) {
				t.Errorf("%s: %q still holds %q", p.label, first[p.label], m)
			}
		}
	}
	var fires int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM `+sch+`.fires`).Scan(&fires); err != nil {
		t.Fatal(err)
	}
	if fires != 0 {
		t.Errorf("the rewrite fired a table's trigger %d times, want 0", fires)
	}
	triggersAsBefore("after the rewrite")

	// applied twice: one end state
	apply("the second apply")
	for label, v := range read() {
		if v != first[label] {
			t.Errorf("%s changed at the second run: %q, was %q", label, v, first[label])
		}
	}

	// A host that did not resolve, stored by this version after its upgrade, keeps its name: the file runs once, and
	// this version refuses a string that would put a password's part in a host before any connect.
	since := "tables:postgres: connect: " + opening("postgres", "postgres") + " hostname resolving error: lookup db2.example.invalid: no such host"
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.collection_dates (instance_id, collection, snapshot_at, duration_ms, status, note) VALUES ($1, 'tables', $2, 1, 'partial', $3)`,
		idC, at, since); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var kept32 string
	if err := conn.QueryRow(ctx, `SELECT note FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'tables'`, idC).Scan(&kept32); err != nil {
		t.Fatal(err)
	}
	if kept32 != since {
		t.Errorf("a lookup error stored after the upgrade: %q, want it kept %q", kept32, since)
	}
}

// The nested form under testdata is a second reading of the rewrite's arms and never ships: no migration the binary
// carries, and no file of the migrations folder, holds its nesting or its text, and the two sets are the same files.
// A guard against a copy: it finds the nesting's literal '($3)[%s]' or the file byte for byte, so a nested form
// written another way in a new migration would pass it.
func TestStoredDSNTextNestedFormNeverShips(t *testing.T) {
	oracle, err := os.ReadFile("testdata/stored_dsn_text_one_statement.sql")
	if err != nil {
		t.Fatal(err)
	}
	const nesting = "($3)[%s]"
	if !strings.Contains(string(oracle), nesting) {
		t.Fatalf("the nested form under testdata holds no %q: this row would read nothing", nesting)
	}
	embedded, err := migrations.ReadDir("sql")
	if err != nil {
		t.Fatal(err)
	}
	inBinary := map[string]bool{}
	for _, e := range embedded {
		b, err := migrations.ReadFile("sql/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		inBinary[e.Name()] = true
		if strings.Contains(string(b), nesting) || string(b) == string(oracle) {
			t.Errorf("the binary's migration %s holds the nested form", e.Name())
		}
	}
	folder, err := os.ReadDir("sql")
	if err != nil {
		t.Fatal(err)
	}
	onDisk := 0
	for _, e := range folder {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		onDisk++
		b, err := os.ReadFile("sql/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), nesting) || string(b) == string(oracle) {
			t.Errorf("the migrations folder's %s holds the nested form", e.Name())
		}
		if !inBinary[e.Name()] {
			t.Errorf("the migrations folder's %s is not in the binary's set", e.Name())
		}
	}
	if onDisk != len(embedded) {
		t.Errorf("the migrations folder holds %d files, the binary %d", onDisk, len(embedded))
	}
}
