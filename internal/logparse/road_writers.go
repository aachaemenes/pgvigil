package logparse

// RoadWriter is one way the server's source writes a listed sentence: the level as the log prints it (elog.c's
// error_severity: COMMERROR as LOG, DEBUG1 to DEBUG5 as DEBUG) and whether only a process with no client session writes
// it at that level (the postmaster, the archiver, the checkpointer, an autovacuum worker).
type RoadWriter struct {
	Level     string
	NoSession bool
}

// RoadWho is who wrote a log event, as the road reads it: its level as printed, whether it came from a client session
// (the prefix's user, database or client is set) and its pid.
type RoadWho struct {
	Level   string
	Session bool
	PID     int
	// unchecked: the writer is not at hand (RoadFormUnchecked); a sentence whose writer is bound takes nothing
	unchecked bool
}

// bound reports whether the entry's writer must be checked before a message is taken by it: only a process with no
// client session writes it, a slot must be the writer's own pid, or it has no writer row at all.
func (c roadCompiled) bound() bool {
	if c.pidSlot > 0 || len(c.writers) == 0 {
		return true
	}
	for _, x := range c.writers {
		if x.NoSession {
			return true
		}
	}
	return false
}

// roadAny is a sentence written at these levels by any process.
func roadAny(levels ...string) []RoadWriter {
	w := make([]RoadWriter, len(levels))
	for i, l := range levels {
		w[i] = RoadWriter{Level: l}
	}
	return w
}

// roadBackground is a sentence written at these levels only by a process with no client session.
func roadBackground(levels ...string) []RoadWriter {
	w := make([]RoadWriter, len(levels))
	for i, l := range levels {
		w[i] = RoadWriter{Level: l, NoSession: true}
	}
	return w
}

// roadWho is roadList's writers, one row an entry in the list's order: the head of the entry's format (checked by
// TestRoadWritersCoverTheList), its writers, and the slot that is the writing process's own pid (1-based, else 0). Each
// row is read from the entry's call sites at REL_13_STABLE to REL_18_STABLE: the call's level and the function it stands
// in; a call that passes its level in a variable is read at its callers (pgarch_archiveXlog and shell_archive_file:
// FATAL when the command died on a signal, else LOG; LogChildExit: LOG, DEBUG1 or DEBUG2; vacuum_open_relation: WARNING
// outside an autovacuum worker, LOG in one). quickdie's WARNING_CLIENT_ONLY never reaches the log. elog.c prints an
// ERROR as PANIC inside a critical section and as FATAL when no handler is set (a backend's startup) or in proc_exit;
// a row lists those levels where its sentence is met so (out of memory), while a RAISE EXCEPTION stays ERROR.
var roadWho = []struct {
	head    string
	writers []RoadWriter
	pidSlot int
}{
	{"invalid page in block", roadAny("ERROR"), 0},
	{`index "%s" contains corrupted page`, roadAny("ERROR"), 0},
	{"MultiXactId %u has not been created", roadAny("ERROR"), 0},
	{"all server processes terminated", roadBackground("LOG"), 0},         // the postmaster
	{"canceling autovacuum task", roadBackground("ERROR"), 0},             // an autovacuum worker
	{"canceling statement due to conflict", roadAny("ERROR"), 0},          // a session on a standby, or a parallel worker
	{"canceling statement due to lock", roadAny("ERROR"), 0},              //
	{"canceling statement due to statement", roadAny("ERROR"), 0},         //
	{"canceling statement due to user", roadAny("ERROR"), 0},              //
	{"could not serialize access due to concurrent", roadAny("ERROR"), 0}, // GetTupleForTrigger, ExecLockRows, ...
	{"could not serialize access due to read/write", roadAny("ERROR"), 0}, //
	{"deadlock detected", roadAny("ERROR"), 0},                            // DeadLockReport: no slot to check
	{"out of memory", roadAny("LOG", "ERROR", "FATAL", "PANIC"), 0},       // the allocators; the postmaster at LOG
	{"remaining connection slots are reserved for non-replication", roadAny("FATAL"), 0},
	{"sorry, too many clients already", roadAny("FATAL"), 0},
	{"terminating any other active server processes", roadBackground("LOG"), 0}, // the postmaster's HandleChildCrash
	{"terminating connection because of crash", roadAny("WARNING"), 0},          // quickdie, in every process
	{"the database system is in recovery mode", roadAny("FATAL"), 0},
	{"the database system is not yet accepting connections", roadAny("FATAL"), 0},
	{"unexpected EOF on client connection", roadAny("LOG", "ERROR"), 0}, // COMMERROR prints as LOG
	{"archive command failed with exit code", roadBackground("LOG", "FATAL"), 0},
	{"checkpoint complete: wrote %d buffers (%.1f%%); ", roadBackground("LOG"), 0},
	{"checkpoint complete: wrote %d buffers (%.1f%%); ", roadBackground("LOG"), 0},
	{"checkpoint complete: wrote %d buffers (%.1f%%), wrote", roadBackground("LOG"), 0},
	{"checkpoints are occurring too frequently (%d second ", roadBackground("LOG"), 0},
	{"checkpoints are occurring too frequently (%d seconds", roadBackground("LOG"), 0},
	{"database is not accepting commands that assign new MultiXactIds", roadAny("ERROR"), 0},
	{"database is not accepting commands that assign new transaction", roadAny("ERROR"), 0},
	{"database is not accepting commands that generate", roadAny("ERROR"), 0},
	{"database is not accepting commands to avoid", roadAny("ERROR"), 0},
	{"database with OID %u must be vacuumed before %u more MultiXactIds", roadAny("WARNING"), 0},
	{"database with OID %u must be vacuumed before %u more MultiXactId ", roadAny("WARNING"), 0},
	{"database with OID %u must be vacuumed within", roadAny("WARNING"), 0},
	{"restartpoint complete: wrote %d buffers (%.1f%%); ", roadBackground("LOG"), 0},
	{"restartpoint complete: wrote %d buffers (%.1f%%); ", roadBackground("LOG"), 0},
	{"restartpoint complete: wrote %d buffers (%.1f%%), wrote", roadBackground("LOG"), 0},
	{"role with OID %u does not exist", roadAny("FATAL"), 0},
	{"archive command was terminated by signal", roadBackground("LOG", "FATAL"), 0},
	{"checkpoint starting:", roadBackground("LOG"), 0}, // the checkpointer, or the startup process at the end of recovery
	{"restartpoint starting:", roadBackground("LOG"), 0},
	{"%s (PID %d) exited with exit code", roadBackground("LOG", "DEBUG"), 0},    // the postmaster's LogChildExit: the
	{"%s (PID %d) was terminated by signal", roadBackground("LOG", "DEBUG"), 0}, // PID is the child's, not the writer's
	{"database is not accepting commands that assign new MultiXactIds", roadAny("ERROR"), 0},
	{"database is not accepting commands that assign new transaction", roadAny("ERROR"), 0},
	{"database is not accepting commands that generate", roadAny("ERROR"), 0},
	{"database is not accepting commands to avoid", roadAny("ERROR"), 0},
	{`database "%s" must be vacuumed before %u more MultiXactIds`, roadAny("WARNING"), 0},
	{`database "%s" must be vacuumed before %u more MultiXactId `, roadAny("WARNING"), 0},
	{`database "%s" must be vacuumed within`, roadAny("WARNING"), 0},
	{"process %d still waiting for", roadAny("LOG"), 1}, // ProcSleep: the waiting process is the writer
	{"remaining connection slots are reserved for roles with privileges", roadAny("FATAL"), 0},
	{"remaining connection slots are reserved for roles with the", roadAny("FATAL"), 0},
	{`role "%s" does not exist, skipping`, roadAny("NOTICE"), 0},
	{`skipping analyze of "%s"`, append(roadAny("WARNING"), roadBackground("LOG")...), 0}, // LOG in an autovacuum worker
	{`skipping vacuum of "%s"`, append(roadAny("WARNING"), roadBackground("LOG")...), 0},
	{`temporary file: path`, roadAny("LOG"), 0},
	{`too many connections for database`, roadAny("FATAL"), 0},
	{`too many connections for role`, roadAny("FATAL"), 0},
}

// fits reports whether who could have written this entry: at one of its writers' levels, and from a process with no
// client session where that writer is one.
func (c roadCompiled) fits(w RoadWho) bool {
	for _, x := range c.writers {
		if x.Level == w.Level && (!x.NoSession || !w.Session) {
			return true
		}
	}
	return false
}
