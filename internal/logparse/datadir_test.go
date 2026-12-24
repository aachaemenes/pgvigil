package logparse

import "testing"

// TestDataDirPathGrammar: the data directory's own path forms, read from the server's source at REL_13_STABLE to
// REL_18_STABLE (each release's own files), match as a grammar, never as a set of words
// and characters: relpath.c's base/<db>, base/<db>/<rel>, a fork's _fsm, _vm or _init (main prints none), a temporary
// relation's t<n>_<rel>, a segment's .<n> (md.c), global/<rel>, pg_tblspc/<spc>/PG_<major>_<catversion>/<db>/<rel>;
// fd.c's pgsql_tmp<pid>.<n> under base/pgsql_tmp or a tablespace's; sharedfileset.c's '.sharedfileset' (13, 14) and
// fileset.c's '.fileset' (15 on), with the names the set's callers make inside it (buffile.c's '%s.%d', nodeHash.c's
// 'i%dof%d' and 'o%dof%d', sharedtuplestore.c's '%s.p%d', worker.c's '%u-%u.subxacts' and '%u-%u.changes', logtape.c's
// worker number); slru.c's four hexadecimal digits under pg_xact, pg_subtrans, pg_commit_ts and pg_multixact's offsets
// and members, and its fifteen from 17 on. A value that passes a character set but is no listed form is OPEN.
func TestDataDirPathGrammar(t *testing.T) {
	for _, p := range []string{
		"base/16384", "base/16384/16385", "base/16384/16385_vm", "base/16384/16385_fsm", "base/16384/16385_init",
		"base/16384/16385.1", "base/16384/16385_fsm.2", "base/16384/t3_16390", "base/16384/t3_16390_vm",
		"global/1262", "global/1262_fsm", "pg_tblspc/16400/PG_18_202406281/16384/16385",
		"pg_tblspc/16400/PG_13_202007201/16384/t5_16410_init",
		"base/pgsql_tmp/pgsql_tmp123.0", "pg_tblspc/16400/PG_16_202307071/pgsql_tmp/pgsql_tmp4711.12",
		"base/pgsql_tmp/pgsql_tmp1234.0.sharedfileset/i0of4.p0.0", "base/pgsql_tmp/pgsql_tmp1234.0.fileset/i0of4.p0.0",
		"base/pgsql_tmp/pgsql_tmp1234.0.fileset/o3of8.p1.0", "base/pgsql_tmp/pgsql_tmp99.3.fileset/16400-750.subxacts.0",
		"base/pgsql_tmp/pgsql_tmp99.3.fileset/16400-750.changes.0", "base/pgsql_tmp/pgsql_tmp99.3.fileset/2.0",
		"pg_xact/0005", "pg_xact/000A", "pg_subtrans/00FF", "pg_commit_ts/0001", "pg_multixact/offsets/0000",
		"pg_multixact/members/0A1B", "pg_xact/00000000000000A",
	} {
		if !DataDirPath(p) {
			t.Errorf("DATADIR: red - %q is a listed form, read as OPEN", p)
		}
	}
	for _, p := range []string{
		"10.1.2.3", "078-05-1120", "1990-01-15", "base/16384/abc", "base/16384/16385_main", "base/16384/16385_x",
		"pg_xact/0005a", "pg_xact/5", "/home/ann/secret.txt", "base/../etc/passwd", "global/ann", "base/16384/16385/x",
		"pg_tblspc/16400/PG_18/16384/16385", "base/pgsql_tmp/ann.0", "base/pgsql_tmp/pgsql_tmp1.0.fileset/ann.0",
		"pg_wal/000000010000000000000001", "",
	} {
		if DataDirPath(p) {
			t.Errorf("DATADIR: red - %q is no listed form, read as the data directory's", p)
		}
	}
}
