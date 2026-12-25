package collect

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// JobCommandMax is the most of a job's command the exclusion match reads (F8's M4): RE2 is linear in the pattern times
// the command, and a pg_cron command is unbounded, so the match reads at most this many characters - the cap the
// statements reader takes (statements.go) - and a longer command is 'not matched': its job stores no result, so the
// checks match its stored command as before 0741 (docs/jobs-postgres.md names the length). No row says it: the
// exclusion's row reads 'applied by the read of ...' for that read all the same.
const JobCommandMax = 16384

// JobCommandMatch reports whether a command exclusion's pattern takes a job's command (F8's M4), as
// job_pattern_like's SQL reads a pattern (0102: an ILIKE over the pattern made LIKE's): no case, '*' any text across
// line ends, '?' one character, every other character itself - a backslash, '%' and '_' among them. A NULL command
// takes nothing. The fold is Unicode simple folding, built as an anchored RE2 with (?is) and the pattern's plain runs
// quoted; for a non-ASCII letter on a repository whose locale is C, or any repository whose locale is not C, that is
// not ILIKE's own (the docs say so). why is empty unless the command was not read whole.
func JobCommandMatch(pattern string, command *string) (taken bool, why string) {
	if command == nil {
		return false, ""
	}
	if utf8.RuneCountInString(*command) > JobCommandMax {
		return false, fmt.Sprintf("not matched: the command is over %d characters, the most the match reads", JobCommandMax)
	}
	re, err := jobPatternRE(pattern)
	if err != nil {
		return false, "not matched: " + err.Error()
	}
	return re.MatchString(*command), ""
}

// matchJobCommands stamps each job and run row with the command exclusions whose pattern takes its command as read
// (F8's road: in the collector, before the instance's text policy cuts the command), as command_exclusions - the ids,
// for import_jobs to store (0741). ex is the read's list, so a call is a read that found it, and each job and run row
// leaves with one of two states (the design's M6): a list - empty when no exclusion takes the command or none is live
// ('matched none', stored '{}') - or null for a NULL command (pgAgent's) and a command the match does not read whole
// (JobCommandMatch's 'not matched': over JobCommandMax), stored NULL, which the callers read by the stored command. A
// read whose exclusions read failed never calls this, so its rows carry no key and the store keeps each last result.
// A row of another kind is not touched.
func matchJobCommands(rows []Row, ex []repo.JobExclusion) {
	for _, r := range rows {
		if r["kind"] != "job" && r["kind"] != "run" {
			continue
		}
		r["command_exclusions"] = commandResult(r["command"], ex)
	}
}

// exclusionsRead is a matching read's own row: the ids of the command exclusions it matched against, an empty list
// when none was live, for import_jobs to store as the instance's job_exclusions_read (0741 4c: what an exclusion's row
// says on the instance). RunOnce sends it only where the exclusions were read and the match ran.
func exclusionsRead(ex []repo.JobExclusion) Row {
	seen := make([]int64, 0, len(ex))
	for _, e := range ex {
		seen = append(seen, e.ID)
	}
	return Row{"kind": "exclusions_read", "seen": seen}
}

// commandResult is one command's state for matchJobCommands: the ids that take it, or nil when it is not matched.
func commandResult(command any, ex []repo.JobExclusion) any {
	cmd, ok := command.(string)
	if !ok || utf8.RuneCountInString(cmd) > JobCommandMax {
		return nil
	}
	ids := []int64{}
	for _, e := range ex {
		taken, why := JobCommandMatch(e.Pattern, &cmd)
		if why != "" {
			return nil
		}
		if taken {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// jobPatternRE is a pattern as an anchored RE2: '*' any text, '?' one character, each plain run quoted.
func jobPatternRE(pattern string) (*regexp.Regexp, error) {
	var b, plain strings.Builder
	b.WriteString(`(?is)^`)
	flush := func() {
		if plain.Len() > 0 {
			b.WriteString(regexp.QuoteMeta(plain.String()))
			plain.Reset()
		}
	}
	for _, r := range pattern {
		switch r {
		case '*':
			flush()
			b.WriteString(`.*`)
		case '?':
			flush()
			b.WriteString(`.`)
		default:
			plain.WriteRune(r)
		}
	}
	flush()
	b.WriteString(`$`)
	return regexp.Compile(b.String())
}
