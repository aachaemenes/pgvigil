package logparse

import "regexp"

// The data directory's own path forms, read from the server's source at REL_13_STABLE to REL_18_STABLE (the personal
// data mask's counting job, S3.1), each a grammar of the printed form, never a set of words and characters:
//   - relpath.c: base/<db>, base/<db>/<rel>, global/<rel>, pg_tblspc/<spc>/PG_<major>_<catversion>/<db>/<rel>; a
//     relation's fork suffix _fsm, _vm or _init (forkNames; the main fork prints none); a temporary relation's
//     t<backend>_<rel>; md.c's segment suffix .<n>;
//   - fd.c: pgsql_tmp<pid>.<n> under base/pgsql_tmp or a tablespace's pgsql_tmp; sharedfileset.c's
//     pgsql_tmp<pid>.<n>.sharedfileset (13, 14) and fileset.c's .fileset (15 on) and the names inside a set: buffile.c's
//     '%s.%d', nodeHash.c's 'i%dof%d' and 'o%dof%d', sharedtuplestore.c's '%s.p%d', worker.c's '%u-%u.subxacts' and
//     '%u-%u.changes', logtape.c's worker number;
//   - slru.c: four hexadecimal digits ('%04X'), and fifteen ('%015llX') from 17 on, under pg_xact, pg_subtrans,
//     pg_commit_ts and pg_multixact's offsets and members.
var dataDirRE = func() *regexp.Regexp {
	const (
		rel    = `(?:[0-9]+|t[0-9]+_[0-9]+)(?:_(?:fsm|vm|init))?(?:\.[0-9]+)?`
		spc    = `pg_tblspc/[0-9]+/PG_[0-9]+_[0-9]+`
		inSet  = `(?:i[0-9]+of[0-9]+|o[0-9]+of[0-9]+|[0-9]+-[0-9]+\.(?:subxacts|changes)|[0-9]+)(?:\.p[0-9]+)?(?:\.[0-9]+)?`
		tmp    = `(?:base|` + spc + `)/pgsql_tmp/pgsql_tmp[0-9]+\.[0-9]+(?:\.(?:sharedfileset|fileset)(?:/` + inSet + `)?)?`
		dbRel  = `(?:base|` + spc + `)/[0-9]+(?:/` + rel + `)?`
		global = `global/[0-9]+(?:_(?:fsm|vm|init))?(?:\.[0-9]+)?`
		slru   = `(?:pg_xact|pg_subtrans|pg_commit_ts|pg_multixact/(?:offsets|members))/(?:[0-9A-F]{4}|[0-9A-F]{15})`
	)
	return regexp.MustCompile(`^(?:` + tmp + `|` + dbRel + `|` + global + `|` + slru + `)$`)
}()

// DataDirPath reports whether a path a server message names is one of the data directory's own forms (F4 (b) of the
// personal data mask: such a path is NUMERIC, stored as written; any other path is OPEN).
func DataDirPath(p string) bool {
	return dataDirRE.MatchString(p)
}
