package logparse

import "testing"

// TestRoadSlotSentences: the readers' sentences with a slot that is not a number alone are stored under normalized and
// none with each slot by the argument the server's source passes for it - a number as written; a file path as written
// only when it is one of the data directory's own forms; a word of a closed list (a lock mode, a signal's description,
// a checkpoint's flags, a child process's name, the reserved slots' one word) as written only when the list holds it;
// a name a client or an application supplies (a database, a role, a relation, a lock's tag) as its token. A slot at
// the line's end takes the rest of the line, so words after it go to that slot's token; words after the sentence's own
// text keep none. A failed login's user name stays off the list until its question is answered.
func TestRoadSlotSentences(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"archive command was terminated by signal 9: Killed", "archive command was terminated by signal 9: Killed", true},
		{"archive command was terminated by signal 9: Smith", "archive command was terminated by signal 9: <signal>", true},
		{"archive command was terminated by signal Smith: Killed", "", false},

		{"checkpoint starting: time", "checkpoint starting: time", true},
		{"checkpoint starting: immediate force wait", "checkpoint starting: immediate force wait", true},
		{"checkpoint starting: shutdown immediate", "checkpoint starting: shutdown immediate", true},
		{"checkpoint starting:", "checkpoint starting:", true},
		{"restartpoint starting: time", "restartpoint starting: time", true},
		{"restartpoint starting: shutdown immediate", "restartpoint starting: shutdown immediate", true},
		{"checkpoint starting: immediate Smith", "checkpoint starting: immediate <flag>", true},
		{"checkpoint starting: one two three four five six seven eight nine", "", false},

		{`database is not accepting commands to avoid wraparound data loss in database "sales"`,
			`database is not accepting commands to avoid wraparound data loss in database "<database>"`, true},
		{`database is not accepting commands that generate new MultiXactIds to avoid wraparound data loss in database "sales"`,
			`database is not accepting commands that generate new MultiXactIds to avoid wraparound data loss in database "<database>"`, true},
		{`database is not accepting commands that assign new MultiXactIds to avoid wraparound data loss in database "sales"`,
			`database is not accepting commands that assign new MultiXactIds to avoid wraparound data loss in database "<database>"`, true},
		{`database is not accepting commands that assign new transaction IDs to avoid wraparound data loss in database "sales"`,
			`database is not accepting commands that assign new transaction IDs to avoid wraparound data loss in database "<database>"`, true},
		{`database "sales" must be vacuumed within 9999 transactions`, `database "<database>" must be vacuumed within 9999 transactions`, true},
		{`database "sales" must be vacuumed before 1000 more MultiXactIds are used`,
			`database "<database>" must be vacuumed before 1000 more MultiXactIds are used`, true},
		{`database "sales" must be vacuumed before 1 more MultiXactId is used`, `database "<database>" must be vacuumed before 1 more MultiXactId is used`, true},
		{"database with OID 16384 must be vacuumed before 1 more MultiXactId is used",
			"database with OID 16384 must be vacuumed before 1 more MultiXactId is used", true},
		{`database "sales" must be vacuumed within Smith transactions`, "", false},

		{"process 4242 still waiting for ShareLock on transaction 1234 after 1000.123 ms",
			"process 4242 still waiting for ShareLock on <lock> after 1000.123 ms", true},
		{"process 4242 still waiting for AccessExclusiveLock on relation 16385 of database 16384 after 1000.072 ms",
			"process 4242 still waiting for AccessExclusiveLock on <lock> after 1000.072 ms", true},
		{"process 4242 still waiting for ExclusiveLock on advisory lock [16384,0,4711,1] after 1000.500 ms",
			"process 4242 still waiting for ExclusiveLock on <lock> after 1000.500 ms", true},
		{"process 4242 still waiting for Smith on transaction 1 after 1.000 ms",
			"process 4242 still waiting for <lock mode> on <lock> after 1.000 ms", true},
		{"process 4242 still waiting for ShareLock on transaction 1 after 1.000 ms for customer Smith", "", false},

		{"remaining connection slots are reserved for roles with the SUPERUSER attribute",
			"remaining connection slots are reserved for roles with the SUPERUSER attribute", true},
		{"remaining connection slots are reserved for roles with the Smith attribute",
			"remaining connection slots are reserved for roles with the <attribute> attribute", true},
		{`remaining connection slots are reserved for roles with privileges of the "pg_use_reserved_connections" role`,
			`remaining connection slots are reserved for roles with privileges of the "pg_use_reserved_connections" role`, true},
		{`remaining connection slots are reserved for roles with privileges of the "smith" role`,
			`remaining connection slots are reserved for roles with privileges of the "<role>" role`, true},

		{`role "smith" does not exist, skipping`, `role "<role>" does not exist, skipping`, true},
		{`skipping vacuum of "orders" --- lock not available`, `skipping vacuum of "<relation>" --- lock not available`, true},
		{`skipping analyze of "orders" --- lock not available`, `skipping analyze of "<relation>" --- lock not available`, true},
		{`skipping vacuum of "orders" --- lock not available for customer Smith`, "", false},

		{`temporary file: path "base/pgsql_tmp/pgsql_tmp4242.0", size 8192`, `temporary file: path "base/pgsql_tmp/pgsql_tmp4242.0", size 8192`, true},
		{`temporary file: path "/srv/customers/smith.dat", size 8192`, `temporary file: path "<path>", size 8192`, true},
		{`temporary file: path "base/pgsql_tmp/pgsql_tmp4242.0", size Smith`, "", false},

		{`too many connections for database "sales"`, `too many connections for database "<database>"`, true},
		{`too many connections for role "smith"`, `too many connections for role "<role>"`, true},
		{`too many connections for role "smith" for customer Smith`, "", false},

		{"server process (PID 4242) was terminated by signal 9: Killed", "server process (PID 4242) was terminated by signal 9: Killed", true},
		{"client backend (PID 83) was terminated by signal 11: Segmentation fault",
			"client backend (PID 83) was terminated by signal 11: Segmentation fault", true},
		{"checkpointer process (PID 77) was terminated by signal 6: Aborted", "checkpointer process (PID 77) was terminated by signal 6: Aborted", true},
		{"WAL summarizer process (PID 78) was terminated by signal 9: Killed", "WAL summarizer process (PID 78) was terminated by signal 9: Killed", true},
		{`background worker "logical replication launcher" (PID 5) was terminated by signal 9: Killed`,
			"<process> (PID 5) was terminated by signal 9: Killed", true},
		{"server process (PID 4242) was terminated by signal 9: Killed for customer Smith",
			"server process (PID 4242) was terminated by signal 9: <signal>", true},
		{"server process (PID Smith) was terminated by signal 9: Killed", "", false},
		{"archiver process (PID 77) exited with exit code 1", "archiver process (PID 77) exited with exit code 1", true},
		{"server process (PID 4242) exited with exit code 2", "server process (PID 4242) exited with exit code 2", true},
		{`background worker "pg_cron launcher" (PID 5) exited with exit code 1`, "<process> (PID 5) exited with exit code 1", true},
		{"archiver process (PID 77) exited with exit code 1 for customer Smith", "", false},

		// held: a failed login's user name, the question the stored name waits on
		{`role "smith" does not exist`, "", false},
	}
	for _, c := range cases {
		got, ok := RoadForm(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ROADSLOT: red - %q: got %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
