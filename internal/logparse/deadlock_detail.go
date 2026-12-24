package logparse

import (
	"regexp"
	"strings"
)

// The deadlock report's own lines, as the server's source words them (REL_13_STABLE to REL_18_STABLE):
//   - deadlock.c DeadLockReport: first every wait line, "Process %d waits for %s on %s; blocked by process %d.", one a
//     process in the order of the cycle, each blocked by the next and the last by the first; then, in the server's log
//     alone, one "Process %d: %s" line a process in the same order, its statement (which may run over several lines);
//   - lmgr.c DescribeLockTag: the lock tags (16 and later add 'remote transaction');
//   - lmgr.c XactLockTableWaitErrorCb: the eight CONTEXT sentences that name a tuple and its relation.
var (
	dlWaitLineRE  = regexp.MustCompile(`^Process ([0-9]{1,10}) waits for ([A-Za-z]+) on (.+); blocked by process ([0-9]{1,10})\.$`)
	dlWaitShapeRE = regexp.MustCompile(`^Process [0-9]+ waits for `)
	dlTagRE       = regexp.MustCompile(`^(?:` + dlTags(`[0-9]{1,10}`, `[0-9]{1,5}`) + `)$`)
	// the two tags whose fields are the application's own numbers (an account number is a common advisory lock key);
	// a field already stored as its token reads as itself
	dlAdvisoryRE = regexp.MustCompile(`^advisory lock \[(?:[0-9]+|<field>)(?:,(?:[0-9]+|<field>)){3}\]$`)
	dlUserLockRE = regexp.MustCompile(`^user lock \[(?:[0-9]+|<field>)(?:,(?:[0-9]+|<field>)){2}\]$`)
	dlContextRE  = regexp.MustCompile(`^(while (?:(?:updating|deleting|locking|inserting index|checking uniqueness of|rechecking updated) tuple ` + dlTuple +
		`|locking updated version ` + dlTuple + ` of tuple` +
		`|checking exclusion constraint on tuple ` + dlTuple + `) in relation )".*"$`)
	dlTupleRE = regexp.MustCompile(dlTuple)
	// a report on one line (the demo's rows): its lines start at their heads
	dlOneLineRE = regexp.MustCompile(`\s+(Process [0-9]+(?: waits for |:)|CONTEXT: )`)
	// a wait line of an earlier version's normalized form: every number '?', the sentence's full stop gone with it
	dlFoldedRE = regexp.MustCompile(`^\s*Process \? waits for ([A-Za-z]+) on (` + dlTags(`\?`, `\?`) +
		`|advisory lock \[\?,\?,\?,\?\]|user lock \[\?,\?,\?\]); blocked by process \?\.?(?:\s|$)`)
)

// dlTuple is a CONTEXT sentence's tuple, as the server writes it or as it is stored.
const dlTuple = `\((?:[0-9]+,[0-9]+|\?,\?)\)`

// dlTags are the lock tags whose every value the server computes: an OID, a block, a transaction id (num, at most ten
// digits), an offset in a page (off, at most five).
func dlTags(num, off string) string {
	return strings.NewReplacer("N", num, "M", off).Replace(`(?:extension of )?relation N of database N` +
		`|pg_database\.datfrozenxid of database N` +
		`|page N of relation N of database N` +
		`|tuple \(N,M\) of relation N of database N` +
		`|transaction N` +
		`|virtual transaction -?N/N` +
		`|speculative token N of transaction N` +
		`|object N of class N of database N` +
		`|remote transaction N of subscription N of database N` +
		`|unrecognized locktag type -?N`)
}

// DeadlockFieldToken and DeadlockRelationToken stand for an advisory or user lock's field and for the relation a CONTEXT
// sentence names, in a deadlock's detail stored under normalized and none.
const (
	DeadlockFieldToken    = "<field>"
	DeadlockRelationToken = "<relation>"
)

// DeadlockDetail is a deadlock event's detail (Event.Detail: the DETAIL lines, then "CONTEXT: " and the CONTEXT lines)
// as the query-text policies normalized and none store it, one line a sentence:
//   - the wait lines, each the server's sentence whole: its process ids, transaction ids, OIDs, blocks and offsets as
//     written (the server computes them), its lock mode from the closed list, an advisory or user lock's
//     fields as DeadlockFieldToken;
//   - the CONTEXT sentence that names a tuple, its words alone: the tuple as (?,?), its relation as
//     DeadlockRelationToken.
//
// Wait lines of which one is no such sentence whole, or that do not close a cycle (each blocked by the next, the last by
// the first), are not the server's report, or are cut, and the detail is "". Any other line is dropped, never kept in
// part.
//
// No statement is kept. A statement holds any text, line breaks too, so no line of one may pass for a line of the
// server's: the wait lines are read from the top while they last, and none after them. From the first CONTEXT line on
// nothing is kept but that one sentence, and none where two lines read like it.
//
// What the shape cannot tell: an application's own RAISE that words a whole report as the server does. The numbers it
// wrote in the wait lines are stored, in the server's ranges, and no word.
//
// The form of a form is itself.
func DeadlockDetail(detail string) string {
	var out, pids, blockers []string
	ctx, contexts := "", 0
	inWaits, inContext := true, false
	lines := deadlockLines(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(detail))
	for _, raw := range lines {
		if isDeadlockContext(raw) {
			inContext = true
		}
		l := strings.TrimRight(raw, " \t")
		if inContext {
			if m := dlContextRE.FindStringSubmatch(strings.TrimPrefix(l, "CONTEXT: ")); m != nil {
				ctx = dlTupleRE.ReplaceAllString(m[1], "(?,?)") + `"` + DeadlockRelationToken + `"`
				contexts++
			}
			continue
		}
		if inWaits {
			if dlWaitShapeRE.MatchString(l) {
				w, pid, blocker := deadlockWait(l)
				if w == "" {
					return ""
				}
				out, pids, blockers = append(out, w), append(pids, pid), append(blockers, blocker)
				continue
			}
			inWaits = false
		}
	}
	for i, b := range blockers {
		if b != pids[(i+1)%len(pids)] {
			return ""
		}
	}
	if len(out) == 0 {
		return ""
	}
	if contexts == 1 {
		out = append(out, "CONTEXT: "+ctx)
	}
	return strings.Join(out, "\n")
}

// deadlockLines are a report's lines; one written on a single line (its CONTEXT beside it or on a line of its own) is
// split at the heads of its lines.
func deadlockLines(d string) []string {
	head, rest := d, ""
	if i := strings.Index(d, "\nCONTEXT:"); i >= 0 {
		head, rest = d[:i], d[i:]
	}
	if !strings.Contains(head, "\n") {
		head = dlOneLineRE.ReplaceAllString(head, "\n$1")
	}
	return strings.Split(head+rest, "\n")
}

// isDeadlockContext: the line opens the CONTEXT lines, one with nothing after its colon too.
func isDeadlockContext(l string) bool {
	return strings.HasPrefix(l, "CONTEXT: ") || l == "CONTEXT:"
}

// deadlockWait is one wait line's stored form with its process and the one that blocks it, "" when it is not the
// server's sentence whole.
func deadlockWait(l string) (form, pid, blocker string) {
	m := dlWaitLineRE.FindStringSubmatch(l)
	if m == nil || !ClosedWord("lock mode", m[2]) {
		return "", "", ""
	}
	tag := m[3]
	switch {
	case dlTagRE.MatchString(tag):
	case dlAdvisoryRE.MatchString(tag):
		tag = "advisory lock [" + DeadlockFieldToken + strings.Repeat(","+DeadlockFieldToken, 3) + "]"
	case dlUserLockRE.MatchString(tag):
		tag = "user lock [" + DeadlockFieldToken + strings.Repeat(","+DeadlockFieldToken, 2) + "]"
	default:
		return "", "", ""
	}
	return "Process " + m[1] + " waits for " + m[2] + " on " + tag + "; blocked by process " + m[4] + ".", m[1], m[4]
}

// DeadlockFoldedWaits are the wait lines, one a line, at the head of a detail that an earlier version stored under
// normalized: that version put the whole report through the statement normalizer as one text, so its numbers are '?', its
// lines stand on one, and a statement the server had cut inside a literal could leave the next one's words in it. The
// wait lines are the server's own words from a closed list; nothing after them is read.
func DeadlockFoldedWaits(detail string) string {
	var out []string
	for {
		m := dlFoldedRE.FindStringSubmatch(detail)
		if m == nil || !ClosedWord("lock mode", m[1]) {
			return strings.Join(out, "\n")
		}
		out = append(out, "Process ? waits for "+m[1]+" on "+m[2]+"; blocked by process ?")
		detail = detail[len(m[0]):]
	}
}
