package logparse

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// SlotType is how a placeholder of a server sentence is stored under the query-text policies normalized and none. A
// slot's type follows the argument the server's source passes for it, never the value's shape - SlotPath alone is
// typed by its value, since one sentence form ('could not open file "%s": %m') has call sites of different origin.
type SlotType int

// The slot types.
const (
	// SlotNumber is computed by the server (a number, a PID, an OID, a block, a transaction id, a duration): stored as
	// written.
	SlotNumber SlotType = iota
	// SlotPath is a file path: stored as written when DataDirPath holds it, else the slot's token.
	SlotPath
	// SlotClosed is a word of a closed list (Slot.Kind names it for ClosedWord): stored when the list holds it, else
	// the slot's token.
	SlotClosed
	// SlotOpen is supplied by a client or an application (a name, any text): the slot's token.
	SlotOpen
)

// Slot is one placeholder of a sentence: its type, its closed list's kind (SlotClosed) and the token stored in place of
// a value its type does not keep. Lead is set for a slot whose argument is either nothing or this text and one word (a
// checkpoint's flags: " immediate" or ""), so a row of such slots side by side reads one word each.
type Slot struct {
	Type  SlotType
	Kind  string
	Token string
	Lead  string
}

// roadNumbers is n number slots, for a sentence whose every slot is a number the server computes.
func roadNumbers(n int) []Slot {
	s := make([]Slot, n)
	for i := range s {
		s[i] = Slot{Type: SlotNumber}
	}
	return s
}

// roadFlags is the eight flag slots of a checkpoint or restartpoint starting line: xlog.c passes each flag as " word"
// or "" (REL_13_STABLE to REL_18_STABLE).
func roadFlags() []Slot {
	s := make([]Slot, 8)
	for i := range s {
		s[i] = Slot{Type: SlotClosed, Kind: "checkpoint flag", Token: "<flag>", Lead: " "}
	}
	return s
}

// RoadSentence is one entry of the list: a server sentence as its format reads in the server's source, one slot a
// placeholder in order, and where the sentence stands in the source at each version that has it.
type RoadSentence struct {
	Format string
	Slots  []Slot
	Source []string
}

// RoadCut is the stored message of a log event no sentence of the list takes whole, under normalized and none: the
// event keeps its kind, time, session, level and duration, and this mark stands in place of its words. It is a stored
// text, never NULL, so a reader tells a cut event from a row stored with no message, and the import's fill of a row
// read again (0079: message = coalesce(the stored message, the read one)) keeps it.
// It holds no quote, no digit and no @, so its message shape is itself (TestRoadCutIsItsOwnShape).
const RoadCut = "<not on the list of server messages>"

// roadList is the road's list: the only server sentences whose words a log event keeps under normalized and none.
var roadList = []RoadSentence{
	{Format: "invalid page in block %u of relation %s",
		Slots: []Slot{{Type: SlotNumber}, {Type: SlotPath, Token: "<path>"}},
		Source: []string{"REL_13_STABLE src/backend/storage/buffer/bufmgr.c:938", "REL_14_STABLE src/backend/storage/buffer/bufmgr.c:1046",
			"REL_15_STABLE src/backend/storage/buffer/bufmgr.c:1056", "REL_16_STABLE src/backend/storage/buffer/bufmgr.c:1154",
			"REL_17_STABLE src/backend/storage/buffer/bufmgr.c:1558"}},
	{Format: `index "%s" contains corrupted page at block %u`,
		Slots: []Slot{{Type: SlotOpen, Token: "<relation>"}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/access/nbtree/nbtpage.c:747", "REL_14_STABLE src/backend/access/nbtree/nbtpage.c:818",
			"REL_15_STABLE src/backend/access/nbtree/nbtpage.c:818", "REL_16_STABLE src/backend/access/nbtree/nbtpage.c:821",
			"REL_17_STABLE src/backend/access/nbtree/nbtpage.c:821", "REL_18_STABLE src/backend/access/nbtree/nbtpage.c:821"}},
	{Format: "MultiXactId %u has not been created yet -- apparent wraparound",
		Slots: []Slot{{Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1288", "REL_14_STABLE src/backend/access/transam/multixact.c:1458",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1473", "REL_16_STABLE src/backend/access/transam/multixact.c:1474",
			"REL_17_STABLE src/backend/access/transam/multixact.c:1575", "REL_18_STABLE src/backend/access/transam/multixact.c:1581"}},

	// sentences with no slot, each stored as written; one said at several places names each place by its line numbers,
	// 'out of memory' (said at about sixty places a version) its memory-context allocator's first and the count
	{Format: "all server processes terminated; reinitializing",
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:4037", "REL_14_STABLE src/backend/postmaster/postmaster.c:4070",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:4028", "REL_16_STABLE src/backend/postmaster/postmaster.c:3956",
			"REL_17_STABLE src/backend/postmaster/postmaster.c:3361", "REL_18_STABLE src/backend/postmaster/postmaster.c:3201"}},
	{Format: "canceling autovacuum task",
		Source: []string{"REL_13_STABLE src/backend/tcop/postgres.c:3171", "REL_14_STABLE src/backend/tcop/postgres.c:3314",
			"REL_15_STABLE src/backend/tcop/postgres.c:3328", "REL_16_STABLE src/backend/tcop/postgres.c:3403",
			"REL_17_STABLE src/backend/tcop/postgres.c:3424", "REL_18_STABLE src/backend/tcop/postgres.c:3457"}},
	{Format: "canceling statement due to conflict with recovery",
		Source: []string{"REL_13_STABLE src/backend/storage/ipc/standby.c:690", "REL_13_STABLE src/backend/tcop/postgres.c:3180",
			"REL_14_STABLE src/backend/storage/ipc/standby.c:883", "REL_14_STABLE src/backend/tcop/postgres.c:3323",
			"REL_15_STABLE src/backend/storage/ipc/standby.c:909", "REL_15_STABLE src/backend/tcop/postgres.c:3337",
			"REL_16_STABLE src/backend/storage/ipc/standby.c:947", "REL_16_STABLE src/backend/tcop/postgres.c:3412",
			"REL_17_STABLE src/backend/storage/ipc/standby.c:946", "REL_17_STABLE src/backend/tcop/postgres.c:3201",
			"REL_18_STABLE src/backend/storage/ipc/standby.c:947", "REL_18_STABLE src/backend/tcop/postgres.c:3228"}},
	{Format: "canceling statement due to lock timeout",
		Source: []string{"REL_13_STABLE src/backend/tcop/postgres.c:3157", "REL_14_STABLE src/backend/tcop/postgres.c:3300",
			"REL_15_STABLE src/backend/tcop/postgres.c:3314", "REL_16_STABLE src/backend/tcop/postgres.c:3389",
			"REL_17_STABLE src/backend/tcop/postgres.c:3416", "REL_18_STABLE src/backend/tcop/postgres.c:3443"}},
	{Format: "canceling statement due to statement timeout",
		Source: []string{"REL_13_STABLE src/backend/tcop/postgres.c:3164", "REL_14_STABLE src/backend/tcop/postgres.c:3307",
			"REL_15_STABLE src/backend/tcop/postgres.c:3321", "REL_16_STABLE src/backend/tcop/postgres.c:3396",
			"REL_17_STABLE src/backend/tcop/postgres.c:3420", "REL_18_STABLE src/backend/tcop/postgres.c:3450"}},
	{Format: "canceling statement due to user request",
		Source: []string{"REL_13_STABLE src/backend/tcop/postgres.c:3194", "REL_14_STABLE src/backend/tcop/postgres.c:3337",
			"REL_15_STABLE src/backend/tcop/postgres.c:3351", "REL_16_STABLE src/backend/tcop/postgres.c:3426",
			"REL_17_STABLE src/backend/tcop/postgres.c:3428", "REL_18_STABLE src/backend/tcop/postgres.c:3470"}},
	{Format: "could not serialize access due to concurrent update",
		Source: []string{"REL_13_STABLE src/backend/commands/trigger.c:3079", "REL_13_STABLE src/backend/executor/nodeLockRows.c:225,234",
			"REL_13_STABLE src/backend/executor/nodeModifyTable.c:235,986,1564,1782",
			"REL_14_STABLE src/backend/commands/trigger.c:3196", "REL_14_STABLE src/backend/executor/nodeLockRows.c:229,238",
			"REL_14_STABLE src/backend/executor/nodeModifyTable.c:258,1359,2015,2261",
			"REL_15_STABLE src/backend/commands/trigger.c:3545", "REL_15_STABLE src/backend/executor/nodeLockRows.c:229,238",
			"REL_15_STABLE src/backend/executor/nodeModifyTable.c:340,1575,2412,2636,3091",
			"REL_16_STABLE src/backend/commands/trigger.c:3451", "REL_16_STABLE src/backend/executor/nodeLockRows.c:228,237",
			"REL_16_STABLE src/backend/executor/nodeModifyTable.c:340,1596,2431,2655,3110",
			"REL_17_STABLE src/backend/commands/trigger.c:3502", "REL_17_STABLE src/backend/executor/nodeLockRows.c:228,237",
			"REL_17_STABLE src/backend/executor/nodeModifyTable.c:338,1595,2428,2652,3219",
			"REL_18_STABLE src/backend/commands/trigger.c:3476", "REL_18_STABLE src/backend/executor/nodeLockRows.c:228,237",
			"REL_18_STABLE src/backend/executor/nodeModifyTable.c:392,1719,2615,2840,3414"}},
	{Format: "could not serialize access due to read/write dependencies among transactions",
		Source: []string{"REL_13_STABLE src/backend/storage/lmgr/predicate.c:4131,4167,4200,4208,4247,4489,4826,4838,4885,4923",
			"REL_14_STABLE src/backend/storage/lmgr/predicate.c:4125,4161,4194,4202,4241,4483,4820,4832,4879,4917",
			"REL_15_STABLE src/backend/storage/lmgr/predicate.c:4127,4163,4196,4204,4243,4485,4822,4834,4881,4919",
			"REL_16_STABLE src/backend/storage/lmgr/predicate.c:3940,3976,4009,4017,4056,4286,4605,4617,4664,4700",
			"REL_17_STABLE src/backend/storage/lmgr/predicate.c:3991,4027,4060,4068,4107,4337,4656,4668,4715,4751",
			"REL_18_STABLE src/backend/storage/lmgr/predicate.c:4001,4037,4070,4078,4117,4347,4666,4678,4725,4761"}},
	{Format: "deadlock detected",
		Source: []string{"REL_13_STABLE src/backend/storage/lmgr/deadlock.c:1151", "REL_14_STABLE src/backend/storage/lmgr/deadlock.c:1149",
			"REL_15_STABLE src/backend/storage/lmgr/deadlock.c:1149", "REL_16_STABLE src/backend/storage/lmgr/deadlock.c:1132",
			"REL_17_STABLE src/backend/storage/lmgr/deadlock.c:1132", "REL_18_STABLE src/backend/storage/lmgr/deadlock.c:1135"}},
	{Format: "out of memory",
		Source: []string{"REL_13_STABLE src/backend/utils/mmgr/mcxt.c:1000 (the allocator's first; 68 errmsg calls in all)",
			"REL_14_STABLE src/backend/utils/mmgr/mcxt.c:1006 (the allocator's first; 70 errmsg calls in all)",
			"REL_15_STABLE src/backend/utils/mmgr/mcxt.c:1006 (the allocator's first; 69 errmsg calls in all)",
			"REL_16_STABLE src/backend/utils/mmgr/mcxt.c:1052 (the allocator's first; 67 errmsg calls in all)",
			"REL_17_STABLE src/backend/utils/mmgr/mcxt.c:1160 (the allocator's first; 59 errmsg calls in all)",
			"REL_18_STABLE src/backend/utils/mmgr/mcxt.c:1165 (the allocator's first; 57 errmsg calls in all)"}},
	{Format: "remaining connection slots are reserved for non-replication superuser connections",
		Source: []string{"REL_13_STABLE src/backend/utils/init/postinit.c:818", "REL_14_STABLE src/backend/utils/init/postinit.c:828",
			"REL_15_STABLE src/backend/utils/init/postinit.c:888"}},
	{Format: "sorry, too many clients already",
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:2372", "REL_13_STABLE src/backend/storage/ipc/procarray.c:314",
			"REL_13_STABLE src/backend/storage/ipc/sinvaladt.c:297", "REL_13_STABLE src/backend/storage/lmgr/proc.c:362",
			"REL_14_STABLE src/backend/postmaster/postmaster.c:2387", "REL_14_STABLE src/backend/storage/ipc/procarray.c:499",
			"REL_14_STABLE src/backend/storage/ipc/sinvaladt.c:297", "REL_14_STABLE src/backend/storage/lmgr/proc.c:361",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:2442", "REL_15_STABLE src/backend/storage/ipc/procarray.c:493",
			"REL_15_STABLE src/backend/storage/ipc/sinvaladt.c:306", "REL_15_STABLE src/backend/storage/lmgr/proc.c:359",
			"REL_16_STABLE src/backend/postmaster/postmaster.c:2385", "REL_16_STABLE src/backend/storage/ipc/procarray.c:491",
			"REL_16_STABLE src/backend/storage/ipc/sinvaladt.c:306", "REL_16_STABLE src/backend/storage/lmgr/proc.c:353",
			"REL_17_STABLE src/backend/storage/ipc/procarray.c:488", "REL_17_STABLE src/backend/storage/lmgr/proc.c:357",
			"REL_17_STABLE src/backend/tcop/backend_startup.c:304",
			"REL_18_STABLE src/backend/storage/ipc/procarray.c:488", "REL_18_STABLE src/backend/storage/lmgr/proc.c:457",
			"REL_18_STABLE src/backend/tcop/backend_startup.c:358"}},
	{Format: "terminating any other active server processes",
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:3494", "REL_14_STABLE src/backend/postmaster/postmaster.c:3514",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:3513", "REL_16_STABLE src/backend/postmaster/postmaster.c:3495",
			"REL_17_STABLE src/backend/postmaster/postmaster.c:2880", "REL_18_STABLE src/backend/postmaster/postmaster.c:2800"}},
	{Format: "terminating connection because of crash of another server process",
		Source: []string{"REL_13_STABLE src/backend/tcop/postgres.c:2777", "REL_14_STABLE src/backend/tcop/postgres.c:2883",
			"REL_15_STABLE src/backend/tcop/postgres.c:2897", "REL_16_STABLE src/backend/tcop/postgres.c:2966",
			"REL_17_STABLE src/backend/tcop/postgres.c:2966", "REL_18_STABLE src/backend/tcop/postgres.c:2993"}},
	{Format: "the database system is in recovery mode",
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:2367", "REL_14_STABLE src/backend/postmaster/postmaster.c:2382",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:2437", "REL_16_STABLE src/backend/postmaster/postmaster.c:2380",
			"REL_17_STABLE src/backend/tcop/backend_startup.c:299", "REL_18_STABLE src/backend/tcop/backend_startup.c:353"}},
	{Format: "the database system is not yet accepting connections",
		Source: []string{"REL_14_STABLE src/backend/postmaster/postmaster.c:2366", "REL_15_STABLE src/backend/postmaster/postmaster.c:2421",
			"REL_16_STABLE src/backend/postmaster/postmaster.c:2364", "REL_17_STABLE src/backend/tcop/backend_startup.c:283",
			"REL_18_STABLE src/backend/tcop/backend_startup.c:335,342"}},
	{Format: "unexpected EOF on client connection with an open transaction",
		Source: []string{"REL_13_STABLE src/backend/commands/copy.c:640,661,665", "REL_13_STABLE src/backend/tcop/postgres.c:346,382,409",
			"REL_14_STABLE src/backend/commands/copyfromparse.c:277,302", "REL_14_STABLE src/backend/tcop/postgres.c:363",
			"REL_15_STABLE src/backend/commands/copyfromparse.c:278,303", "REL_15_STABLE src/backend/tcop/postgres.c:362",
			"REL_16_STABLE src/backend/commands/copyfromparse.c:278,303", "REL_16_STABLE src/backend/tcop/postgres.c:381",
			"REL_17_STABLE src/backend/commands/copyfromparse.c:278,303", "REL_17_STABLE src/backend/replication/walsender.c:778,804",
			"REL_17_STABLE src/backend/tcop/postgres.c:382",
			"REL_18_STABLE src/backend/commands/copyfromparse.c:278,303", "REL_18_STABLE src/backend/replication/walsender.c:750,776",
			"REL_18_STABLE src/backend/tcop/postgres.c:370"}},

	// sentences whose every slot is a number the server computes (a count, a time, an exit code, an OID, a WAL
	// position), each stored as written; the checkpoint and restartpoint lines in each version's form (REL_13 writes
	// the word as an argument of two literals, '"%s complete: ..."', and its line prints the text of 14's and 15's form)
	{Format: "archive command failed with exit code %d", Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/postmaster/pgarch.c:594", "REL_14_STABLE src/backend/postmaster/pgarch.c:586",
			"REL_15_STABLE src/backend/postmaster/shell_archive.c:123", "REL_16_STABLE src/backend/archive/shell_archive.c:96",
			"REL_17_STABLE src/backend/archive/shell_archive.c:98", "REL_18_STABLE src/backend/archive/shell_archive.c:98"}},
	{Format: "checkpoint complete: wrote %d buffers (%.1f%%); %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB",
		Slots: roadNumbers(18),
		Source: []string{"REL_13_STABLE src/backend/access/transam/xlog.c:8823", "REL_14_STABLE src/backend/access/transam/xlog.c:9013",
			"REL_15_STABLE src/backend/access/transam/xlog.c:6223"}},
	{Format: "checkpoint complete: wrote %d buffers (%.1f%%); %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB; lsn=%X/%X, redo lsn=%X/%X",
		Slots:  roadNumbers(22),
		Source: []string{"REL_16_STABLE src/backend/access/transam/xlog.c:6398", "REL_17_STABLE src/backend/access/transam/xlog.c:6754"}},
	{Format: "checkpoint complete: wrote %d buffers (%.1f%%), wrote %d SLRU buffers; %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB; lsn=%X/%X, redo lsn=%X/%X",
		Slots:  roadNumbers(23),
		Source: []string{"REL_18_STABLE src/backend/access/transam/xlog.c:6817"}},
	{Format: "checkpoints are occurring too frequently (%d second apart)", Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/postmaster/checkpointer.c:421", "REL_14_STABLE src/backend/postmaster/checkpointer.c:431",
			"REL_15_STABLE src/backend/postmaster/checkpointer.c:435", "REL_16_STABLE src/backend/postmaster/checkpointer.c:434",
			"REL_17_STABLE src/backend/postmaster/checkpointer.c:444", "REL_18_STABLE src/backend/postmaster/checkpointer.c:458"}},
	{Format: "checkpoints are occurring too frequently (%d seconds apart)", Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/postmaster/checkpointer.c:421", "REL_14_STABLE src/backend/postmaster/checkpointer.c:431",
			"REL_15_STABLE src/backend/postmaster/checkpointer.c:435", "REL_16_STABLE src/backend/postmaster/checkpointer.c:434",
			"REL_17_STABLE src/backend/postmaster/checkpointer.c:444", "REL_18_STABLE src/backend/postmaster/checkpointer.c:458"}},
	{Format: "database is not accepting commands that assign new MultiXactIds to avoid wraparound data loss in database with OID %u",
		Slots:  roadNumbers(1),
		Source: []string{"REL_17_STABLE src/backend/access/transam/multixact.c:1294", "REL_18_STABLE src/backend/access/transam/multixact.c:1300"}},
	{Format: "database is not accepting commands that assign new transaction IDs to avoid wraparound data loss in database with OID %u",
		Slots:  roadNumbers(1),
		Source: []string{"REL_17_STABLE src/backend/access/transam/varsup.c:163", "REL_18_STABLE src/backend/access/transam/varsup.c:163"}},
	{Format: "database is not accepting commands that generate new MultiXactIds to avoid wraparound data loss in database with OID %u",
		Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1010", "REL_14_STABLE src/backend/access/transam/multixact.c:1177",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1192", "REL_16_STABLE src/backend/access/transam/multixact.c:1193"}},
	{Format: "database is not accepting commands to avoid wraparound data loss in database with OID %u", Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/access/transam/varsup.c:134", "REL_14_STABLE src/backend/access/transam/varsup.c:136",
			"REL_15_STABLE src/backend/access/transam/varsup.c:136", "REL_16_STABLE src/backend/access/transam/varsup.c:136"}},
	{Format: "database with OID %u must be vacuumed before %u more MultiXactIds are used", Slots: roadNumbers(2),
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1040,2335", "REL_14_STABLE src/backend/access/transam/multixact.c:1207,2494",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1222,2509", "REL_16_STABLE src/backend/access/transam/multixact.c:1223,2508",
			"REL_17_STABLE src/backend/access/transam/multixact.c:1324,2680", "REL_18_STABLE src/backend/access/transam/multixact.c:1330,2686"}},
	// the same sites' singular (errmsg_plural's first form, a count of one)
	{Format: "database with OID %u must be vacuumed before %u more MultiXactId is used", Slots: roadNumbers(2),
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1040,2335", "REL_14_STABLE src/backend/access/transam/multixact.c:1207,2494",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1222,2509", "REL_16_STABLE src/backend/access/transam/multixact.c:1223,2508",
			"REL_17_STABLE src/backend/access/transam/multixact.c:1324,2680", "REL_18_STABLE src/backend/access/transam/multixact.c:1330,2686"}},
	{Format: "database with OID %u must be vacuumed within %u transactions", Slots: roadNumbers(2),
		Source: []string{"REL_13_STABLE src/backend/access/transam/varsup.c:153,451", "REL_14_STABLE src/backend/access/transam/varsup.c:155,470",
			"REL_15_STABLE src/backend/access/transam/varsup.c:155,470", "REL_16_STABLE src/backend/access/transam/varsup.c:155,470",
			"REL_17_STABLE src/backend/access/transam/varsup.c:182,497", "REL_18_STABLE src/backend/access/transam/varsup.c:182,497"}},
	{Format: "restartpoint complete: wrote %d buffers (%.1f%%); %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB",
		Slots: roadNumbers(18),
		Source: []string{"REL_13_STABLE src/backend/access/transam/xlog.c:8823", "REL_14_STABLE src/backend/access/transam/xlog.c:8993",
			"REL_15_STABLE src/backend/access/transam/xlog.c:6203"}},
	{Format: "restartpoint complete: wrote %d buffers (%.1f%%); %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB; lsn=%X/%X, redo lsn=%X/%X",
		Slots:  roadNumbers(22),
		Source: []string{"REL_16_STABLE src/backend/access/transam/xlog.c:6375", "REL_17_STABLE src/backend/access/transam/xlog.c:6731"}},
	{Format: "restartpoint complete: wrote %d buffers (%.1f%%), wrote %d SLRU buffers; %d WAL file(s) added, %d removed, %d recycled; write=%ld.%03d s, sync=%ld.%03d s, total=%ld.%03d s; sync files=%d, longest=%ld.%03d s, average=%ld.%03d s; distance=%d kB, estimate=%d kB; lsn=%X/%X, redo lsn=%X/%X",
		Slots:  roadNumbers(23),
		Source: []string{"REL_18_STABLE src/backend/access/transam/xlog.c:6793"}},
	{Format: "role with OID %u does not exist", Slots: roadNumbers(1),
		Source: []string{"REL_13_STABLE src/backend/utils/init/miscinit.c:733", "REL_14_STABLE src/backend/utils/init/miscinit.c:763",
			"REL_15_STABLE src/backend/utils/init/miscinit.c:778", "REL_16_STABLE src/backend/utils/init/miscinit.c:809",
			"REL_17_STABLE src/backend/utils/init/miscinit.c:807", "REL_18_STABLE src/backend/utils/init/miscinit.c:812"}},

	// sentences with a slot of another type, each slot typed by the argument its call passes: a lock mode, a signal's
	// description, a checkpoint's flags, a child process's name and the reserved slots' one word are closed lists; a
	// database, a role, a relation and a lock's tag are named by a client or an application (a lock's tag holds an
	// advisory lock's own keys); a temporary file's path is the data directory's own or the token
	{Format: "archive command was terminated by signal %d: %s",
		Slots: []Slot{{Type: SlotNumber}, {Type: SlotClosed, Kind: "signal", Token: "<signal>"}},
		Source: []string{"REL_13_STABLE src/backend/postmaster/pgarch.c:610", "REL_14_STABLE src/backend/postmaster/pgarch.c:602",
			"REL_15_STABLE src/backend/postmaster/shell_archive.c:139", "REL_16_STABLE src/backend/archive/shell_archive.c:112",
			"REL_17_STABLE src/backend/archive/shell_archive.c:114", "REL_18_STABLE src/backend/archive/shell_archive.c:114"}},
	// REL_13 writes the word as an argument of two literals ('"%s starting:..."', restartpoint ? "restartpoint" :
	// "checkpoint"), so its line prints this text
	{Format: "checkpoint starting:%s%s%s%s%s%s%s%s", Slots: roadFlags(),
		Source: []string{"REL_13_STABLE src/backend/access/transam/xlog.c:8764", "REL_14_STABLE src/backend/access/transam/xlog.c:8933", "REL_15_STABLE src/backend/access/transam/xlog.c:6143",
			"REL_16_STABLE src/backend/access/transam/xlog.c:6310", "REL_17_STABLE src/backend/access/transam/xlog.c:6666",
			"REL_18_STABLE src/backend/access/transam/xlog.c:6728"}},
	{Format: "restartpoint starting:%s%s%s%s%s%s%s%s", Slots: roadFlags(),
		Source: []string{"REL_13_STABLE src/backend/access/transam/xlog.c:8764", "REL_14_STABLE src/backend/access/transam/xlog.c:8921", "REL_15_STABLE src/backend/access/transam/xlog.c:6131",
			"REL_16_STABLE src/backend/access/transam/xlog.c:6298", "REL_17_STABLE src/backend/access/transam/xlog.c:6654",
			"REL_18_STABLE src/backend/access/transam/xlog.c:6716"}},
	{Format: `%s (PID %d) exited with exit code %d`,
		Slots: []Slot{{Type: SlotClosed, Kind: "child process", Token: "<process>"}, {Type: SlotNumber}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:3749", "REL_14_STABLE src/backend/postmaster/postmaster.c:3767",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:3751", "REL_16_STABLE src/backend/postmaster/postmaster.c:3671",
			"REL_17_STABLE src/backend/postmaster/postmaster.c:3068", "REL_18_STABLE src/backend/postmaster/postmaster.c:2833"}},
	{Format: `%s (PID %d) was terminated by signal %d: %s`,
		Slots: []Slot{{Type: SlotClosed, Kind: "child process", Token: "<process>"}, {Type: SlotNumber}, {Type: SlotNumber},
			{Type: SlotClosed, Kind: "signal", Token: "<signal>"}},
		Source: []string{"REL_13_STABLE src/backend/postmaster/postmaster.c:3770", "REL_14_STABLE src/backend/postmaster/postmaster.c:3788",
			"REL_15_STABLE src/backend/postmaster/postmaster.c:3772", "REL_16_STABLE src/backend/postmaster/postmaster.c:3692",
			"REL_17_STABLE src/backend/postmaster/postmaster.c:3089", "REL_18_STABLE src/backend/postmaster/postmaster.c:2854"}},
	{Format: `database is not accepting commands that assign new MultiXactIds to avoid wraparound data loss in database "%s"`,
		Slots:  []Slot{{Type: SlotOpen, Token: "<database>"}},
		Source: []string{"REL_17_STABLE src/backend/access/transam/multixact.c:1287", "REL_18_STABLE src/backend/access/transam/multixact.c:1293"}},
	{Format: `database is not accepting commands that assign new transaction IDs to avoid wraparound data loss in database "%s"`,
		Slots:  []Slot{{Type: SlotOpen, Token: "<database>"}},
		Source: []string{"REL_17_STABLE src/backend/access/transam/varsup.c:156", "REL_18_STABLE src/backend/access/transam/varsup.c:156"}},
	{Format: `database is not accepting commands that generate new MultiXactIds to avoid wraparound data loss in database "%s"`,
		Slots: []Slot{{Type: SlotOpen, Token: "<database>"}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1003", "REL_14_STABLE src/backend/access/transam/multixact.c:1170",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1185", "REL_16_STABLE src/backend/access/transam/multixact.c:1186"}},
	{Format: `database is not accepting commands to avoid wraparound data loss in database "%s"`,
		Slots: []Slot{{Type: SlotOpen, Token: "<database>"}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/varsup.c:127", "REL_14_STABLE src/backend/access/transam/varsup.c:129",
			"REL_15_STABLE src/backend/access/transam/varsup.c:129", "REL_16_STABLE src/backend/access/transam/varsup.c:129"}},
	{Format: `database "%s" must be vacuumed before %u more MultiXactIds are used`,
		Slots: []Slot{{Type: SlotOpen, Token: "<database>"}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1031,2326", "REL_14_STABLE src/backend/access/transam/multixact.c:1198,2485",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1213,2500", "REL_16_STABLE src/backend/access/transam/multixact.c:1214,2499",
			"REL_17_STABLE src/backend/access/transam/multixact.c:1315,2671", "REL_18_STABLE src/backend/access/transam/multixact.c:1321,2677"}},
	{Format: `database "%s" must be vacuumed before %u more MultiXactId is used`,
		Slots: []Slot{{Type: SlotOpen, Token: "<database>"}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/multixact.c:1031,2326", "REL_14_STABLE src/backend/access/transam/multixact.c:1198,2485",
			"REL_15_STABLE src/backend/access/transam/multixact.c:1213,2500", "REL_16_STABLE src/backend/access/transam/multixact.c:1214,2499",
			"REL_17_STABLE src/backend/access/transam/multixact.c:1315,2671", "REL_18_STABLE src/backend/access/transam/multixact.c:1321,2677"}},
	{Format: `database "%s" must be vacuumed within %u transactions`,
		Slots: []Slot{{Type: SlotOpen, Token: "<database>"}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/access/transam/varsup.c:146,444", "REL_14_STABLE src/backend/access/transam/varsup.c:148,463",
			"REL_15_STABLE src/backend/access/transam/varsup.c:148,463", "REL_16_STABLE src/backend/access/transam/varsup.c:148,463",
			"REL_17_STABLE src/backend/access/transam/varsup.c:175,490", "REL_18_STABLE src/backend/access/transam/varsup.c:175,490"}},
	{Format: "process %d still waiting for %s on %s after %ld.%03d ms",
		Slots: []Slot{{Type: SlotNumber}, {Type: SlotClosed, Kind: "lock mode", Token: "<lock mode>"}, {Type: SlotOpen, Token: "<lock>"},
			{Type: SlotNumber}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/storage/lmgr/proc.c:1506", "REL_14_STABLE src/backend/storage/lmgr/proc.c:1627",
			"REL_15_STABLE src/backend/storage/lmgr/proc.c:1601", "REL_16_STABLE src/backend/storage/lmgr/proc.c:1540",
			"REL_17_STABLE src/backend/storage/lmgr/proc.c:1606", "REL_18_STABLE src/backend/storage/lmgr/proc.c:1651"}},
	{Format: `remaining connection slots are reserved for roles with privileges of the "%s" role`,
		Slots: []Slot{{Type: SlotClosed, Kind: "reserved role", Token: "<role>"}},
		Source: []string{"REL_16_STABLE src/backend/utils/init/postinit.c:957", "REL_17_STABLE src/backend/utils/init/postinit.c:968",
			"REL_18_STABLE src/backend/utils/init/postinit.c:950"}},
	{Format: "remaining connection slots are reserved for roles with the %s attribute",
		Slots: []Slot{{Type: SlotClosed, Kind: "reserved attribute", Token: "<attribute>"}},
		Source: []string{"REL_16_STABLE src/backend/utils/init/postinit.c:951", "REL_17_STABLE src/backend/utils/init/postinit.c:962",
			"REL_18_STABLE src/backend/utils/init/postinit.c:944"}},
	{Format: `role "%s" does not exist, skipping`, Slots: []Slot{{Type: SlotOpen, Token: "<role>"}},
		Source: []string{"REL_13_STABLE src/backend/commands/user.c:1045", "REL_14_STABLE src/backend/commands/user.c:1045",
			"REL_15_STABLE src/backend/commands/user.c:958", "REL_16_STABLE src/backend/commands/user.c:1141",
			"REL_17_STABLE src/backend/commands/user.c:1140", "REL_18_STABLE src/backend/commands/user.c:1140"}},
	{Format: `skipping analyze of "%s" --- lock not available`, Slots: []Slot{{Type: SlotOpen, Token: "<relation>"}},
		Source: []string{"REL_13_STABLE src/backend/commands/vacuum.c:701,781", "REL_14_STABLE src/backend/commands/vacuum.c:728,808",
			"REL_15_STABLE src/backend/commands/vacuum.c:728,808", "REL_16_STABLE src/backend/commands/vacuum.c:856,937",
			"REL_17_STABLE src/backend/commands/vacuum.c:854,935", "REL_18_STABLE src/backend/commands/vacuum.c:871,956"}},
	{Format: `skipping vacuum of "%s" --- lock not available`, Slots: []Slot{{Type: SlotOpen, Token: "<relation>"}},
		Source: []string{"REL_13_STABLE src/backend/commands/vacuum.c:680,776", "REL_14_STABLE src/backend/commands/vacuum.c:707,803",
			"REL_15_STABLE src/backend/commands/vacuum.c:707,803", "REL_16_STABLE src/backend/commands/vacuum.c:835,932",
			"REL_17_STABLE src/backend/commands/vacuum.c:833,930", "REL_18_STABLE src/backend/commands/vacuum.c:850,951"}},
	{Format: `temporary file: path "%s", size %lu`, Slots: []Slot{{Type: SlotPath, Token: "<path>"}, {Type: SlotNumber}},
		Source: []string{"REL_13_STABLE src/backend/storage/file/fd.c:1408", "REL_14_STABLE src/backend/storage/file/fd.c:1447",
			"REL_15_STABLE src/backend/storage/file/fd.c:1527", "REL_16_STABLE src/backend/storage/file/fd.c:1493",
			"REL_17_STABLE src/backend/storage/file/fd.c:1539", "REL_18_STABLE src/backend/storage/file/fd.c:1543"}},
	{Format: `too many connections for database "%s"`, Slots: []Slot{{Type: SlotOpen, Token: "<database>"}},
		Source: []string{"REL_13_STABLE src/backend/utils/init/postinit.c:379", "REL_14_STABLE src/backend/utils/init/postinit.c:379",
			"REL_15_STABLE src/backend/utils/init/postinit.c:386", "REL_16_STABLE src/backend/utils/init/postinit.c:389",
			"REL_17_STABLE src/backend/utils/init/postinit.c:389", "REL_18_STABLE src/backend/utils/init/postinit.c:398"}},
	{Format: `too many connections for role "%s"`, Slots: []Slot{{Type: SlotOpen, Token: "<role>"}},
		Source: []string{"REL_13_STABLE src/backend/utils/init/miscinit.c:799", "REL_14_STABLE src/backend/utils/init/miscinit.c:829",
			"REL_15_STABLE src/backend/utils/init/miscinit.c:844", "REL_16_STABLE src/backend/utils/init/miscinit.c:875",
			"REL_17_STABLE src/backend/utils/init/miscinit.c:874", "REL_18_STABLE src/backend/utils/init/miscinit.c:879"}},
}

// a printf placeholder of a server format
var roadPH = regexp.MustCompile(`%[-+ #0]*[0-9]*(?:\.[0-9]+)?(?:hh|h|ll|l|z|j|t|L)?[diouxXeEfgGcsm%]`)

type roadCompiled struct {
	re  *regexp.Regexp
	lit []string // the format's own text around the slots, one more than the slots
	s   RoadSentence
	// writers and pidSlot are the entry's row of roadWho; an entry with no row has no writer and fits no event
	writers []RoadWriter
	pidSlot int
}

// roadCompileOne makes an entry's whole-sentence match: its own text as written, each slot a group its conversion
// allows, anchored at both ends.
func roadCompileOne(s RoadSentence) (roadCompiled, error) {
	var b, cur strings.Builder
	var lit []string
	b.WriteString("^")
	n, last := 0, 0
	for _, m := range roadPH.FindAllStringIndex(s.Format, -1) {
		cur.WriteString(s.Format[last:m[0]])
		b.WriteString(regexp.QuoteMeta(s.Format[last:m[0]]))
		last = m[1]
		conv := s.Format[m[1]-1]
		if conv == '%' {
			cur.WriteString("%")
			b.WriteString("%")
			continue
		}
		lit = append(lit, cur.String())
		cur.Reset()
		switch conv {
		case 'd', 'i':
			b.WriteString(`(-?[0-9]+)`)
		case 'u', 'o':
			b.WriteString(`([0-9]+)`)
		case 'x', 'X':
			b.WriteString(`([0-9A-Fa-f]+)`)
		case 'e', 'E', 'f', 'g', 'G':
			b.WriteString(`(-?[0-9][0-9.eE+-]*)`)
		case 'c':
			b.WriteString(`(.)`)
		default: // s, m
			if n < len(s.Slots) && s.Slots[n].Lead != "" {
				b.WriteString(`((?:` + regexp.QuoteMeta(s.Slots[n].Lead) + `[^ ]+)?)`)
			} else {
				b.WriteString(`(.*?)`)
			}
		}
		n++
	}
	cur.WriteString(s.Format[last:])
	b.WriteString(regexp.QuoteMeta(s.Format[last:]))
	lit = append(lit, cur.String())
	b.WriteString("$")
	if n != len(s.Slots) {
		return roadCompiled{}, fmt.Errorf("%d placeholders and %d slots", n, len(s.Slots))
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return roadCompiled{}, err
	}
	return roadCompiled{re: re, lit: lit, s: s}, nil
}

// roadCompile reports whether an entry makes a match (the list's own row reads it for every entry).
func roadCompile(s RoadSentence) error {
	_, err := roadCompileOne(s)
	return err
}

var roadCompiledList = sync.OnceValue(func() []roadCompiled {
	out := make([]roadCompiled, 0, len(roadList))
	for i, s := range roadList {
		if c, err := roadCompileOne(s); err == nil {
			if i < len(roadWho) && strings.HasPrefix(s.Format, roadWho[i].head) {
				c.writers, c.pidSlot = roadWho[i].writers, roadWho[i].pidSlot
			}
			out = append(out, c)
		}
	}
	return out
})

// a number slot's value, whatever its conversion: digits, hexadecimal digits and a number's own signs
var roadNumber = regexp.MustCompile(`^-?[0-9A-Fa-f][0-9A-Fa-f./:+-]*$`)

// form is the stored form of a matched message: the sentence's own text, each slot by its type.
func (c roadCompiled) form(vals []string) (string, bool) {
	var b strings.Builder
	for i, v := range vals {
		b.WriteString(c.lit[i])
		sl := c.s.Slots[i]
		switch sl.Type {
		case SlotNumber:
			if !roadNumber.MatchString(v) {
				return "", false
			}
			b.WriteString(v)
		case SlotPath:
			if DataDirPath(v) {
				b.WriteString(v)
			} else {
				b.WriteString(sl.Token)
			}
		case SlotClosed:
			w, lead := v, ""
			if sl.Lead != "" {
				if v == "" {
					continue
				}
				w, lead = strings.TrimPrefix(v, sl.Lead), sl.Lead
			}
			b.WriteString(lead)
			if ClosedWord(sl.Kind, w) {
				b.WriteString(w)
			} else {
				b.WriteString(sl.Token)
			}
		default:
			b.WriteString(sl.Token)
		}
	}
	b.WriteString(c.lit[len(vals)])
	return b.String(), true
}

// RoadStored is what a log event stores of its first message line under normalized and none: the line's form when a
// listed sentence takes it whole (RoadForm), else RoadCut.
func RoadStored(msg string) string {
	if f, ok := RoadForm(msg); ok {
		return f
	}
	return RoadCut
}

// roadPos is the error position the server writes after a message on the same log line: elog.c's
// send_message_to_server_log appends ' at character %d' from the error's cursor or internal position (REL_13_STABLE
// src/backend/utils/error/elog.c L2888-2893, REL_18_STABLE L3241-3246). It is the server's own text and a number it
// computes, never a part of a sentence.
var roadPos = regexp.MustCompile(` at character [0-9]+$`)

// RoadForm is a server message's stored form under the query-text policies normalized and none, and whether the
// message is a whole sentence of the list. A message no sentence takes whole keeps no word (the caller stores the cut
// mark); a message two sentences read two ways keeps none either - a doubt cuts. A message that ends in the error
// position is read twice, whole and without the position (the position then kept after the sentence's form): one
// reading that takes it is its form; where both take it, the reading without the position is (a slot at the line's
// end reads the position into its value the other way, and the bare reading's slots are each of their types).
func RoadForm(msg string) (string, bool) { return roadForm(msg, nil) }

// RoadFormBy is RoadForm for a log event whose writer is known: a sentence takes the message only where its writer
// could have written it (roadWho) - at one of the sentence's levels, from a process with no client session where only
// such a process writes it, and with the event's own pid in a slot that is the writer's pid. An application's RAISE
// that copies a listed sentence from a session is cut; the server's own lines read as RoadForm reads them.
func RoadFormBy(msg string, w RoadWho) (string, bool) { return roadForm(msg, &w) }

// RoadFormUnchecked is RoadForm for a message whose writer is not at hand: a detail stored under full and read after
// its instance moved to normalized or none (the web's read rule). A sentence whose writer is bound (roadCompiled.bound:
// only a process with no client session writes it, or a slot must be the writer's own pid) cannot be checked there, so
// a message it takes keeps no form - a doubt cuts. Every other sentence reads as RoadForm reads it.
func RoadFormUnchecked(msg string) (string, bool) { return roadForm(msg, &RoadWho{unchecked: true}) }

// RoadStoredBy is RoadStored for a log event whose writer is known (RoadFormBy).
func RoadStoredBy(msg string, w RoadWho) string {
	if f, ok := RoadFormBy(msg, w); ok {
		return f
	}
	return RoadCut
}

func roadForm(msg string, w *RoadWho) (string, bool) {
	whole, ok, doubt := roadMatch(msg, w)
	if doubt {
		return "", false
	}
	loc := roadPos.FindStringIndex(msg)
	if loc == nil {
		return whole, ok
	}
	bare, bareOK, bareDoubt := roadMatch(msg[:loc[0]], w)
	if bareDoubt {
		return "", false
	}
	if bareOK {
		bare += msg[loc[0]:]
	}
	switch {
	case bareOK:
		return bare, true
	case ok:
		return whole, true
	}
	return "", false
}

// roadMatch is the list's one reading of a message: its form when one sentence, or several giving the same form, take
// it whole; doubt when a sentence takes it and a slot's value is not of its type, or two sentences give two forms. With
// a writer, a sentence the writer could not have written takes nothing (roadWho).
func roadMatch(msg string, w *RoadWho) (form string, found, doubt bool) {
	for _, c := range roadCompiledList() {
		if w != nil && !w.unchecked && !c.fits(*w) {
			continue
		}
		m := c.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		// no writer at hand: a sentence whose writer is bound cannot be checked, and a doubt cuts
		if w != nil && w.unchecked && c.bound() {
			return "", false, true
		}
		if w != nil && !w.unchecked && c.pidSlot > 0 && m[c.pidSlot] != strconv.Itoa(w.PID) {
			continue
		}
		f, ok := c.form(m[1:])
		if !ok || (found && f != form) {
			return "", false, true
		}
		form, found = f, true
	}
	return form, found, false
}
