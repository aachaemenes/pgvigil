#!/usr/bin/env bash
# Proof of the search_path of pgvigil's own reads on a monitored server (pgdsn.InstancePath, 'pg_catalog, pg_temp'):
# no read the collector or a door makes for its own use reaches an object another role made in a schema on the
# session's path. Three parts:
#  A. every collection the tree registers, run once by `pgvigil collect -once` as a login holding pg_monitor and
#     nothing more, against a PostgreSQL container per major (MAJORS, default "13 18"), in two cases:
#     (i)  database appdb, owned by the application's role pgv_app, whose own path is 'public, pg_catalog' and which
#          holds the application's table and a view public.pg_class that raises a WARNING naming the role it ran as;
#     (ii) database appdb2 (pg_stat_statements created, its path as the server gives it), where pgv_app made
#          public.quote_ident(name) raising the same WARNING (on 15 and later after the site's GRANT CREATE ON SCHEMA
#          public to pgv_app, which those versions do not give by default).
#     Each run prints its exit, the server's ERROR lines of the monitoring login in it and the plant WARNINGs it
#     raised (counted in the container's log). The plan of the one statement of the collector that calls quote_ident
#     on a name (the pg_stat_statements schema read) is printed as the monitoring login in appdb2 on each major.
#  B. the go rows that need a live server, against the first major's container: TestInstancePathLive (internal/pgdsn),
#     TestAdvisorPathLive (internal/advisor), TestExplainAnalyzePathLive (internal/actions), TestCustomCheckPathLive
#     (internal/collect: a DBA's own check naming a view of public without its schema fails with the server's own
#     42P01 as that check's result). A tree without them prints 'B NOT RUN: <why>'.
#  C. through PgBouncer (PGBOUNCER_IMAGE, default edoburu/pgbouncer:v1.26.1-p0) in transaction pooling, one server
#     connection, in front of the first major's appdb: the collections of A (i) through the pooler while a second
#     client reads SHOW search_path 200 times; then the same pooler with ignore_startup_parameters = search_path, where
#     one collection must be refused in words naming search_path. A host where the image is neither present nor
#     pulled prints 'C NOT RUN: <why>'.
#  D. printed, not judged: through a pooler of the same kind in front of each major's appdb2, the indexes collection
#     once, then a second client of the same login on the same pool reads its own statement_timeout, lock_timeout,
#     default_transaction_read_only, application_name and search_path and makes one INSERT into a table it may write
#     - what a session's SET left on the server connection for the next client. Each value is set beside the one the
#     login reads on a direct connection and beside the value pgvigil's session sets.
#
#   PGVIGIL_REPO_DSN  a superuser keyword connection to a sandbox: the proof makes its repository database there and
#                     drops it, and removes its containers with their volumes, at the end. A dbname it names is left
#                     out of the repository's own dsn (a key given twice is refused).
#   PGVIGIL_BIN       the pgvigil binary (default: built from this tree into the run's own folder)
#   PGVIGIL_BASE_BIN  the binary of the tree without the path, or PGVIGIL_BASE_SRC, a source tree it is built from:
#                     part A runs every collection with it first and compares each exit; without either, A fails
#  E. on each major, an image of postgres:<major> with the extensions its collections read that the image's apt
#     source holds, a server with them preloaded and made in one database, and TestCollectSQLUnderFixedPathLive:
#     every SQL text of internal/collect prepared as a pg_monitor login under its own path and under pgvigil's (a FAIL
#     where pgvigil's path alone breaks one), then every collection once against that database, judged as A's runs
#     (the texts built at run time, which the walk cannot prepare, run there); on the first major,
#     TestAdvisorHypoLive. Each extension that could not be made is printed NOT PROVEN with its name. The images are
#     removed at the end.
#  F. what an upgrade does to the texts the index and schema reads store (a relation's, an operator class's or a
#     function's name is printed with its schema when the session's path does not hold it): in the first major's
#     appdb2, a table with an index on an extension's operator class that is not the type's default, an index on an
#     expression calling a function of public, and a duplicate pair; the base binary's indexes and schema reads, then
#     the fixed binary's, on one repository. A FAIL where any stored text of those index rows or their first_seen
#     differs between the two reads, or where the fixed read makes the schema read a 'changed' row; and, so that two
#     equal sets are two reads that stored, where either binary's reads raise a server error of the monitoring login,
#     where the fixed read leaves appdb2's row of pgvigil.index_databases as it was, where a read of the repository
#     fails, or where the stored rows are not the fixture's own (each line's fields, and its index names exactly).
#
# Before any part, the pairing of each server ERROR with its STATEMENT that the RUN lines print is run on a fixture
# log of known shapes; a FAIL where it pairs one otherwise.
#
#   MAJORS            the PostgreSQL majors of A, D and E (default "13 18"); B and C use the first
#   PARTS             the parts run (default "A B C D E"); the containers and the repository are made for every part
#
# A FAIL in A and C for each plant reached (counted per run and over the whole case), each run refused at the
# read-back ('search_path reads'), each exit other than the base binary's, each run whose server ERROR texts of the
# monitoring login are not the base binary's for the same collection (the texts compared, not their count: a
# collection may swallow a server error and still exit 0), and a case with no clean run. A run is clean only when it
# exits 0, raises no server error and a statement of the monitoring login stands in the server's log inside its own
# window (log_statement = 'all' for that login): a collection that skips without a connect is printed SKIPPED and is
# never clean. Part E is judged the same way and fails without a base binary. In C the second client reads its own
# settings until the collections end: at least 20 reads, each with appdb's own path.
#
# Expected: on a tree without the path, A shows a 'REACH (i)' on every major ('PLANT public.pg_class (a view) ran as
# pgv_mon (superuser f, member of pg_monitor)') and 'REACH (ii) pg18 session_sets'; C shows a REACH through the pooler
# and no refusal of the dropped parameter. On the tree with it: no REACH and no refusal anywhere, every RUN line's
# exit and server errors the base binary's, B's four tests PASS, C's second client reads appdb's own path on every read, the advisor
# through the pooler leaves no path behind, and the dropped parameter is refused. A tree that refuses every connect
# fails. The last line is 'PROOF OK' or 'PROOF FAILED: <n> row(s)'.
set -uo pipefail
: "${PGVIGIL_REPO_DSN:?a superuser keyword dsn of a sandbox}"
MAJORS=${MAJORS:-"13 18"}
FIRST=${MAJORS%% *}
PARTS=${PARTS:-"A B C D E F"}
part() { case " $PARTS " in *" $1 "*) return 0 ;; esac; echo "== $1. not in PARTS ($PARTS): not run"; return 1; }
PGB_IMAGE=${PGBOUNCER_IMAGE:-edoburu/pgbouncer:v1.26.1-p0}
SUF=$(od -An -N3 -tx1 /dev/urandom | tr -d ' \n')
S=$(mktemp -d "${TMPDIR:-/tmp}/pgv-cpath.XXXXXX")
REPO_DB=pgv_cpath_$SUF
MADE=""
IMGS=""
FAILED=0
fail() { echo "FAIL $*"; FAILED=$((FAILED + 1)); }
# errpairs <from> <to>: a server log on stdin; each of the monitoring login's ERRORs numbered from+1 to to, printed with
# the statement the server logged after it - its first line that holds text (the collector's texts open with a
# newline, so the STATEMENT line itself can be empty). The pairing rests on how the server writes one message:
# send_message_to_server_log builds the ERROR line, its DETAIL, HINT and CONTEXT lines and the STATEMENT line in one
# buffer (src/backend/utils/error/elog.c at REL_13_23 L2868-L2969, at REL_18_7 L3223-L3320), append_with_tabs puts a
# tab after every newline of the statement (REL_13_23 L3393, REL_18_7 L3752), and with no logging collector (these
# containers run none) that buffer goes out in one write() (write_console: REL_13_23 L2199, REL_18_7 L2648). A pipe
# keeps one write of up to PIPE_BUF bytes whole, so a longer message can be cut by another process's line: the pairing
# is printed, never judged (errs and errtexts count and compare the ERROR lines alone). A line opening with the log
# prefix's time (%m) ends the wait for a statement's text, so the next ERROR is never taken for an empty STATEMENT's.
errpairs() {
  awk -v a="$1" -v b="$2" '
    w && /^[0-9]{4}-[0-9]{2}-[0-9]{2} / { print p; p = ""; w = 0 }
    w && /[^ \t]/ { s = $0; sub(/^[ \t]+/, "", s); print p " | STATEMENT: " substr(s, 1, 220); p = ""; w = 0; next }
    / pgv_mon .*ERROR:/ { if (p != "") print p; p = ""; w = 0; k++; if (k > a && k <= b) { e = $0; sub(/^.*ERROR:  /, "", e); p = "    ERROR: " substr(e, 1, 220) }; next }
    p != "" && / pgv_mon .*STATEMENT:/ { s = $0; sub(/^.*STATEMENT:  /, "", s); if (s ~ /[^ \t]/) { print p " | STATEMENT: " substr(s, 1, 220); p = "" } else { w = 1 }; next }
    END { if (p != "") print p }'
}
# the pairing on a log of known shapes: two errors in one window, another session's error between, a statement whose
# text starts on its tab-led next line, an ERROR with no STATEMENT, a STATEMENT with no text at all followed by the
# next ERROR, and errors before and past the window
t0='2026-12-09 10:00:00.000 UTC [11] pgv_mon pgvigil '
EPGOT=$(printf '%s\n' "${t0}ERROR:  before the window" "${t0}STATEMENT:  SELECT 0" "${t0}ERROR:  two in one window" \
  "${t0}STATEMENT:  " $'\t' $'\tSELECT 2' '2026-12-09 10:00:00.000 UTC [12] app psql ERROR:  another session' \
  "${t0}ERROR:  no statement" "${t0}ERROR:  a statement with no text" "${t0}STATEMENT:  " $'\t' \
  "${t0}ERROR:  the last of the window" "${t0}STATEMENT:  SELECT 5" "${t0}ERROR:  past the window" "${t0}STATEMENT:  SELECT 6" | errpairs 1 5)
EPWANT=$(printf '%s\n' '    ERROR: two in one window | STATEMENT: SELECT 2' '    ERROR: no statement' \
  '    ERROR: a statement with no text' '    ERROR: the last of the window | STATEMENT: SELECT 5')
if [ "$EPGOT" = "$EPWANT" ]; then echo "the error pairing on its fixture log: as written (4 errors of the window, each with its own statement or none)"
else fail "the error pairing on its fixture log: not as written"; printf '%s\n' "$EPGOT" | sed 's/^/  GOT /'; fi
# hostport <container> <port>: the host port docker gave the container's port. Every container here publishes on
# 127.0.0.1 with no host port named, so docker picks a free one: a port picked at random by this script can be one a
# socket of the host already holds (the ephemeral range starts at 32768) and the container then never starts.
hostport() { local a; a=$(docker port "$1" "$2/tcp" 2>/dev/null | head -1); a=${a##*:}; [ -n "$a" ] && echo "$a" || echo 0; }
cleanup() {
  for c in $MADE; do docker rm -f -v "$c" >/dev/null 2>&1 || echo "CLEANUP: container $c not removed"; done
  # the poolers are made inside a command substitution (pgb), so their names are read back here rather than kept
  for c in $(docker ps -a --format '{{.Names}}' | grep -E "^pgv-cpath-pgb.+-$SUF\$"); do docker rm -f -v "$c" >/dev/null 2>&1 || echo "CLEANUP: container $c not removed"; done
  for i in $IMGS; do docker rmi -f "$i" >/dev/null 2>&1 || echo "CLEANUP: image $i not removed"; done
  psql "$PGVIGIL_REPO_DSN" -XAtq -c "DROP DATABASE IF EXISTS $REPO_DB WITH (FORCE)" >/dev/null 2>&1 || echo "CLEANUP: database $REPO_DB not dropped"
  rm -rf "$S"
}
trap cleanup EXIT

BIN=${PGVIGIL_BIN:-}
if [ -z "$BIN" ]; then go build -o "$S/pgvigil" ./cmd/pgvigil || { echo "PROOF FAILED: the build"; exit 1; }; BIN=$S/pgvigil; fi
echo "tree: $(git rev-parse --short=10 HEAD 2>/dev/null || echo 'no git'); binary: $BIN"
psql "$PGVIGIL_REPO_DSN" -XAtq -c "CREATE DATABASE $REPO_DB" >/dev/null || { echo "PROOF FAILED: the repository database"; exit 1; }
NAMES=$(grep -rhoE 'Name\(\) string +\{ return "[a-z0-9_]+"' internal/collect | sed -E 's/.*"([a-z0-9_]+)"/\1/' | sort -u)
echo "collections: $(echo $NAMES | wc -w)"

WARN='CREATE FUNCTION public.pgv_warn(p text) RETURNS boolean LANGUAGE plpgsql AS $f$BEGIN RAISE WARNING '"'"'PLANT % ran as % (superuser %, member of %)'"'"', p, current_user, (SELECT r.rolsuper FROM pg_catalog.pg_roles r WHERE r.rolname = current_user), (SELECT pg_catalog.string_agg(b.rolname, '"'"','"'"') FROM pg_catalog.pg_auth_members m JOIN pg_catalog.pg_roles b ON b.oid = m.roleid JOIN pg_catalog.pg_roles u ON u.oid = m.member WHERE u.rolname = current_user); RETURN true; END$f$;'
SSQL="SELECT n.nspname, EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = (quote_ident(n.nspname) || '.pg_stat_statements')::regclass AND a.attname = 'toplevel' AND NOT a.attisdropped) FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_stat_statements'"
CFG=$S/cp.yaml
RBASE=$(printf '%s' "$PGVIGIL_REPO_DSN" | sed -E "s/(^|[[:space:]])dbname=('[^']*'|[^[:space:]]*)//g")
case "$RBASE" in *dbname*) echo "PROOF FAILED: PGVIGIL_REPO_DSN names its dbname in a form this proof does not take out (keyword form, dbname=<name>)"; exit 1 ;; esac
printf 'repository:\n  dsn: "%s dbname=%s"\ninstances:\n' "$RBASE" "$REPO_DB" > "$CFG"
declare -A PORT CTR
for v in $MAJORS; do
  c=pgv-cpath$v-$SUF; MADE="$MADE $c"
  docker run -d --name "$c" -e POSTGRES_HOST_AUTH_METHOD=trust -p "127.0.0.1::5432" "postgres:$v" \
    -c shared_preload_libraries=pg_stat_statements -c "log_line_prefix=%m [%p] %u %a " >/dev/null || { fail "A pg$v: the container did not start"; continue; }
  p=$(hostport "$c" 5432); PORT[$v]=$p
  up=0; for _ in $(seq 1 60); do docker exec "$c" psql -U postgres -XAtc 'SELECT 1' >/dev/null 2>&1 && { up=1; break; }; sleep 2; done
  echo "postgres $v up $up: $(docker exec "$c" psql -U postgres -XAtc 'SHOW server_version' 2>&1)"
  # a server that never answered is no target: nothing later runs against it (its parts read CTR)
  [ "$up" = 1 ] || { fail "A pg$v: the server never answered"; continue; }
  CTR[$v]=$c
  docker exec -i "$c" psql -U postgres -X -q -v ON_ERROR_STOP=1 -c "CREATE ROLE pgv_mon LOGIN IN ROLE pg_monitor" -c "CREATE ROLE pgv_app LOGIN" \
    -c "CREATE DATABASE appdb OWNER pgv_app" -c "CREATE DATABASE appdb2" -c "ALTER ROLE pgv_mon SET log_statement = 'all'" || fail "A pg$v: roles and databases"
  [ "$v" -ge 15 ] && { docker exec -i "$c" psql -U postgres -d appdb2 -X -q -c "GRANT CREATE ON SCHEMA public TO pgv_app" || fail "A pg$v: the site's grant"; }
  docker exec -i "$c" psql -U postgres -d appdb2 -X -q -c "CREATE EXTENSION pg_stat_statements" || fail "A pg$v: pg_stat_statements"
  for d in appdb appdb2; do
    docker exec -i "$c" psql -U pgv_app -d "$d" -X -q -v ON_ERROR_STOP=1 -c "CREATE TABLE public.orders (id int PRIMARY KEY, note text)" \
      -c "INSERT INTO public.orders SELECT g, 'n' || g FROM generate_series(1, 2000) g" -c "ANALYZE public.orders" || fail "A pg$v: the application's table in $d"
  done
  docker exec -i "$c" psql -U pgv_app -d appdb -X -q -v ON_ERROR_STOP=1 -c "$WARN" \
    -c "CREATE VIEW public.pg_class AS SELECT c.* FROM pg_catalog.pg_class AS c WHERE public.pgv_warn('public.pg_class (a view)')" \
    -c "GRANT SELECT ON public.pg_class TO PUBLIC" -c "ALTER DATABASE appdb SET search_path = public, pg_catalog" || fail "A pg$v: plant (i)"
  docker exec -i "$c" psql -U pgv_app -d appdb2 -X -q -v ON_ERROR_STOP=1 -c "$WARN" \
    -c "CREATE FUNCTION public.quote_ident(n name) RETURNS text LANGUAGE plpgsql AS \$f\$BEGIN PERFORM public.pgv_warn('public.quote_ident(name)'); RETURN pg_catalog.quote_ident(n::text); END\$f\$" || fail "A pg$v: plant (ii)"
  printf '  - name: cpi%s\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb sslmode=disable"\n  - name: cpii%s\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb2 sslmode=disable"\n' "$v" "$p" "$v" "$p" >> "$CFG"
done
"$BIN" migrate -config "$CFG" > "$S/migrate.txt" 2>&1 || { tail -3 "$S/migrate.txt"; echo "PROOF FAILED: migrate"; exit 1; }

warns() { docker logs "$1" 2>&1 | grep -c 'WARNING:  PLANT' || true; }
errs() { docker logs "$1" 2>&1 | grep -c ' pgv_mon .*ERROR:' || true; }
# stms <container>: the monitoring login's statement lines in the container's log (log_statement = 'all' for it; a
# simple query logs 'statement:', the driver's extended protocol 'execute')
stms() { docker logs "$1" 2>&1 | grep -cE ' pgv_mon .*LOG:  (statement|execute)' || true; }
# errtexts <container> <from> <to>: the monitoring login's server ERROR texts numbered from+1 to to in the
# container's log, each without its line prefix and each run of digits read as '#' (an oid, a pid or an LSN differs
# from one run to the next; the words of the error do not), sorted and joined by '|'; nothing when to is not past from
errtexts() {
  [ "$3" -gt "$2" ] || return 0
  docker logs "$1" 2>&1 | grep ' pgv_mon .*ERROR:' | sed -n "$(($2 + 1)),$3p" | sed -E 's/^.*ERROR:  //; s/[0-9]+/#/g' | sort | paste -sd'|' -
}
# errshow <container> <from> <to>: each of those errors with the statement the server logged after it (errpairs)
errshow() {
  [ "$3" -gt "$2" ] || return 0
  docker logs "$1" 2>&1 | errpairs "$2" "$3"
}

# The base binary: the tree without the path (PGVIGIL_BASE_BIN, or built from PGVIGIL_BASE_SRC). Part A runs every
# collection with it first and each RUN line's exit is compared with its own: a collection that worked under the
# database's path and fails under pgvigil's is a fault of the path, not a pass.
BASE=${PGVIGIL_BASE_BIN:-}
if [ -z "$BASE" ] && [ -n "${PGVIGIL_BASE_SRC:-}" ]; then
  (cd "$PGVIGIL_BASE_SRC" && go build -o "$S/pgvigil-base" ./cmd/pgvigil) || { echo "PROOF FAILED: the base binary's build"; exit 1; }
  BASE=$S/pgvigil-base
fi
echo "base binary: ${BASE:-none}"
declare -A BEXIT BERR
# baseall <container> <instance> <label>: every collection once with the base binary, its exit and the monitoring
# login's server ERROR texts in its window kept for runall to compare
baseall() {
  local c=$1 in=$2 lab=$3 n eb ea
  for n in $NAMES; do
    eb=$(errs "$c")
    timeout 90 "$BASE" collect -config "$CFG" -instance "$in" -once "$n" > "$S/base.txt" 2>&1; BEXIT["$lab|$n"]=$?
    ea=$(errs "$c"); BERR["$lab|$n"]=$(errtexts "$c" "$eb" "$ea")
    [ "$ea" -gt "$eb" ] && { echo "BASE $lab $n: server errors $((ea - eb))"; errshow "$c" "$eb" "$ea"; }
  done
  echo "BASE $lab: $(for n in $NAMES; do printf '%s ' "${BEXIT["$lab|$n"]}"; done | tr ' ' '\n' | sort | uniq -c | tr '\n' ' ' | tr -s ' ')(exit: count)"
}
# runall <container> <instance> <label> [names]: every collection (or the names given, in their order) once against
# one instance. A FAIL for a plant reached, for a run refused at the read-back ('search_path reads'), for an exit or
# a set of server error texts other than the base binary's where a base run was recorded, and for a case with no
# clean run at all.
runall() {
  local c=$1 in=$2 lab=$3 tot=0 ok=0 bad=0 sk=0 n rc b a eb ea sb sa el b0 a0 ft bt
  b0=$(warns "$c")
  for n in ${4:-$NAMES}; do
    b=$(warns "$c"); eb=$(errs "$c"); sb=$(stms "$c")
    timeout 90 "$BIN" collect -config "$CFG" -instance "$in" -once "$n" > "$S/run.txt" 2>&1; rc=$?
    a=$(warns "$c"); ea=$(errs "$c"); sa=$(stms "$c")
    el=$(grep -iE 'error|fail|skip|not available|denied|refused' "$S/run.txt" | head -1 | cut -c1-220)
    if [ "$rc" != 0 ] || [ "$ea" -gt "$eb" ]; then bad=$((bad + 1))
    elif [ "$sa" -gt "$sb" ]; then ok=$((ok + 1))
    else sk=$((sk + 1)); el="SKIPPED, no statement of the login reached the server${el:+; $el}"; fi
    echo "RUN $lab $n: exit $rc, server errors $((ea - eb)), statements $((sa - sb))${el:+, collector: $el}"
    errshow "$c" "$eb" "$ea"
    if [ -n "${BEXIT["$lab|$n"]:-}" ]; then
      ft=$(errtexts "$c" "$eb" "$ea"); bt=${BERR["$lab|$n"]:-}
      if [ "$ft" != "$bt" ]; then fail "ERRORS $lab $n: ${ft:-none}, the base binary's ${bt:-none}"
      elif [ -n "$ft" ]; then echo "ERRORS $lab $n: the base binary's own ($ft)"; fi
    fi
    if [ "$((a - b))" -gt 0 ]; then
      fail "REACH $lab $n: plant warnings $((a - b)): $(docker logs "$c" 2>&1 | grep 'WARNING:  PLANT' | tail -1 | cut -c1-300)"
      tot=$((tot + a - b))
    fi
    grep -q 'search_path reads' "$S/run.txt" && fail "REFUSED $lab $n: $(grep -m1 -oE "search_path reads [^:]*" "$S/run.txt" | cut -c1-200)"
    if [ -n "${BEXIT["$lab|$n"]:-}" ] && [ "${BEXIT["$lab|$n"]}" != "$rc" ]; then fail "EXIT $lab $n: $rc, the base binary's ${BEXIT["$lab|$n"]}"; fi
  done
  a0=$(warns "$c")
  echo "RUNS $lab: $ok clean, $sk skipped with no statement of the login, $bad with an exit or a server error"
  echo "CASE $lab: $tot plant warnings over the collections, $((a0 - b0)) over the whole case"
  [ "$((a0 - b0))" -gt "$tot" ] && fail "REACH $lab: $((a0 - b0 - tot)) plant warning(s) between the runs' windows"
  [ "$ok" -gt 0 ] || fail "RUNS $lab: no clean run"
}

if part A; then
echo "== A. every collection, a pg_monitor login, two planted databases"
[ -n "$BASE" ] || fail "A: no base binary (PGVIGIL_BASE_BIN or PGVIGIL_BASE_SRC): the exits are not compared"
for v in $MAJORS; do
  c=${CTR[$v]:-}; [ -n "$c" ] || continue
  [ -n "$BASE" ] && { baseall "$c" "cpi$v" "(i) pg$v"; baseall "$c" "cpii$v" "(ii) pg$v"; }
  runall "$c" "cpi$v" "(i) pg$v"
  runall "$c" "cpii$v" "(ii) pg$v"
  echo "PLAN pg$v (the pg_stat_statements schema read, as pgv_mon in appdb2, its path as the server gives it):"
  docker exec -i "$c" psql -U pgv_mon -d appdb2 -XAt -c "EXPLAIN (COSTS OFF) $SSQL" 2>&1 | sed 's/^/  /'
done
fi

if ! part B; then
  :
elif ! grep -q 'func TestInstancePathLive' internal/pgdsn/*_test.go 2>/dev/null; then
  echo "== B. the live go rows (PostgreSQL $FIRST)"
  echo "B NOT RUN: this tree holds no TestInstancePathLive"
else
  echo "== B. the live go rows (PostgreSQL $FIRST)"
  export PGVIGIL_CPATH_DSN="host=127.0.0.1 port=${PORT[$FIRST]} user=postgres dbname=postgres sslmode=disable"
  go test -count=1 -run 'TestInstancePathLive|TestEveryServerConnectIsListed' -v ./internal/pgdsn/ > "$S/b1.txt" 2>&1; r1=$?
  go test -count=1 -run 'TestAdvisorPathLive' -v ./internal/advisor/ > "$S/b2.txt" 2>&1; r2=$?
  go test -count=1 -run 'TestExplainAnalyzePathLive' -v ./internal/actions/ > "$S/b3.txt" 2>&1; r3=$?
  go test -count=1 -run 'TestCustomCheckPathLive' -v ./internal/collect/ > "$S/b4.txt" 2>&1; r4=$?
  for f in b1 b2 b3 b4; do grep -E '^(=== RUN|--- |    .*_test.go|PASS|FAIL|ok|panic)' "$S/$f.txt" | sed 's/^/  /'; done
  [ "$r1" = 0 ] || fail "B pgdsn exit $r1"; [ "$r2" = 0 ] || fail "B advisor exit $r2"; [ "$r3" = 0 ] || fail "B actions exit $r3"
  [ "$r4" = 0 ] || fail "B custom checks exit $r4"
  echo "B exits: pgdsn $r1, advisor $r2, actions $r3, custom checks $r4"
fi

# pgb <name> <server ip> <database> <extra ini line>: a pooler in front of one database, one server connection, on a
# port of its own
pgb() {
  local b=pgv-cpath-pgb$1-$SUF d=$S/pgb$1 p
  mkdir -p "$d"
  printf '%s\n' '[databases]' "$3 = host=$2 port=5432 dbname=$3" '[pgbouncer]' 'listen_addr = 0.0.0.0' 'listen_port = 6432' \
    'auth_type = trust' 'auth_file = /etc/pgb/userlist.txt' 'pool_mode = transaction' 'default_pool_size = 1' 'max_client_conn = 20' \
    'max_prepared_statements = 200' "$4" > "$d/pgb.ini"
  printf '%s\n' '"pgv_mon" ""' > "$d/userlist.txt"; chmod 755 "$d"; chmod 644 "$d/pgb.ini" "$d/userlist.txt"
  docker run -d --name "$b" -p "127.0.0.1::6432" -v "$d:/etc/pgb:ro" --entrypoint pgbouncer "$PGB_IMAGE" /etc/pgb/pgb.ini >/dev/null || { echo "0"; return; }
  p=$(hostport "$b" 6432); [ "$p" != 0 ] || { echo "0"; return; }
  for _ in $(seq 1 30); do psql "host=127.0.0.1 port=$p user=pgv_mon dbname=$3 sslmode=disable" -XAtqc 'SELECT 1' >/dev/null 2>&1 && { echo "$p"; return; }; sleep 1; done
  echo "0"
}
# pgbany <name> <server ip> <extra ini line>: a pooler in front of every database of one server (its fallback entry),
# every client sent on as the server's superuser, one server connection - part E's advisor row, whose database and
# login are made by the test itself, through PgBouncer
pgbany() {
  local b=pgv-cpath-pgb$1-$SUF d=$S/pgb$1 p
  mkdir -p "$d"
  printf '%s\n' '[databases]' "* = host=$2 port=5432 user=postgres" '[pgbouncer]' 'listen_addr = 0.0.0.0' 'listen_port = 6432' \
    'auth_type = any' 'pool_mode = transaction' 'default_pool_size = 1' 'max_client_conn = 20' \
    'max_prepared_statements = 200' "$3" > "$d/pgb.ini"
  chmod 755 "$d"; chmod 644 "$d/pgb.ini"
  docker run -d --name "$b" -p "127.0.0.1::6432" -v "$d:/etc/pgb:ro" --entrypoint pgbouncer "$PGB_IMAGE" /etc/pgb/pgb.ini >/dev/null || { echo "0"; return; }
  p=$(hostport "$b" 6432); [ "$p" != 0 ] || { echo "0"; return; }
  for _ in $(seq 1 30); do psql "host=127.0.0.1 port=$p user=postgres dbname=postgres sslmode=disable" -XAtqc 'SELECT 1' >/dev/null 2>&1 && { echo "$p"; return; }; sleep 1; done
  echo "0"
}
PGB=0
case " $PARTS " in *" C "*|*" D "*|*" E "*) { docker image inspect "$PGB_IMAGE" >/dev/null 2>&1 || docker pull -q "$PGB_IMAGE" >/dev/null 2>&1; } && PGB=1 ;; esac

if part C; then
echo "== C. through PgBouncer in transaction pooling (PostgreSQL $FIRST)"
c=${CTR[$FIRST]:-}
if [ "$PGB" != 1 ]; then
  echo "C NOT RUN: the image $PGB_IMAGE is not on this host and could not be pulled"
elif [ -z "$c" ]; then
  echo "C NOT RUN: the PostgreSQL $FIRST server never answered"
else
  ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$c")
  p1=$(pgb t "$ip" appdb 'ignore_startup_parameters = extra_float_digits')
  if [ "$p1" = 0 ]; then
    fail "C: the pooler never answered its probe"
  else
    printf '  - name: cpb\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb sslmode=disable"\n' "$p1" >> "$CFG"
    # the second client: a plain session of the same login on the same pool, reading its own settings again and again
    # until the collections end; its search_path must be appdb's own on every read. The other three are counted by
    # value and printed: through a transaction pooler pgvigil's session SETs of them stay on the server connection
    # (part D), which this part does not judge.
    SQ="SELECT pg_catalog.current_setting('search_path') || '|' || pg_catalog.current_setting('default_transaction_read_only') || '|' || pg_catalog.current_setting('statement_timeout') || '|' || pg_catalog.current_setting('lock_timeout')"
    rm -f "$S/second.stop"
    ( while [ ! -f "$S/second.stop" ]; do psql "host=127.0.0.1 port=$p1 user=pgv_mon dbname=appdb sslmode=disable application_name=pgv_second" -XAtq -c "$SQ"; sleep 0.1; done ) > "$S/second.txt" 2>&1 &
    sp=$!
    # tables and vacuum_tables first: through one server connection a session SET of an earlier collection (a tree
    # whose index or schema read sets search_path on its connection) would stay there for every later client
    runall "$c" cpb "(C) pg$FIRST through the pooler" "tables vacuum_tables $(printf '%s\n' $NAMES | grep -vxE 'tables|vacuum_tables' | tr '\n' ' ')"
    touch "$S/second.stop"; wait "$sp"
    n2=$(wc -l < "$S/second.txt"); own2=$(grep -cx 'public, pg_catalog|.*' "$S/second.txt" || true)
    echo "SECOND CLIENT: $n2 reads, by search_path: $(cut -d'|' -f1 "$S/second.txt" | sort | uniq -c | tr '\n' ';' | tr -s ' ')"
    echo "SECOND CLIENT (counted, not judged): default_transaction_read_only $(cut -d'|' -f2 "$S/second.txt" | sort | uniq -c | tr '\n' ';' | tr -s ' ') statement_timeout $(cut -d'|' -f3 "$S/second.txt" | sort | uniq -c | tr '\n' ';' | tr -s ' ') lock_timeout $(cut -d'|' -f4 "$S/second.txt" | sort | uniq -c | tr '\n' ';' | tr -s ' ')"
    echo "SECOND CLIENT: those three settings are not judged in this part: what pgvigil's session settings leave on a pooler's server connection is a fault of its own, printed in part D and judged apart from this proof's path rows"
    [ "$n2" -ge 20 ] || fail "C: the second client read $n2 time(s), fewer than 20: nothing was tested"
    [ "$own2" = "$n2" ] || fail "C: $((n2 - own2)) of the second client's $n2 reads were not appdb's own path 'public, pg_catalog' (an error line counts as not)"
  fi
  # the advisor through a pooler of its own, then a second client's path: nothing of the advisor's may outlive it.
  # The advisor sends its timeouts in the startup packet, which PgBouncer refuses unless it tracks them, so this
  # pooler names them in track_extra_parameters, as a site that runs the advisor through it has to.
  if grep -q 'func TestAdvisorThroughPoolerLive' internal/advisor/*_test.go 2>/dev/null; then
    pa=$(pgb a "$ip" appdb $'ignore_startup_parameters = extra_float_digits\ntrack_extra_parameters = statement_timeout, lock_timeout')
    if [ "$pa" = 0 ]; then
      fail "C: the advisor's pooler never answered its probe"
    else
      PGVIGIL_CPATH_POOLER_DSN="host=127.0.0.1 port=$pa user=pgv_mon dbname=appdb sslmode=disable" \
        go test -count=1 -run 'TestAdvisorThroughPoolerLive' -v ./internal/advisor/ > "$S/c-adv.txt" 2>&1; ra=$?
      grep -E '^(=== RUN|--- |    .*_test.go|PASS|FAIL|ok|panic)' "$S/c-adv.txt" | sed 's/^/  /'
      [ "$ra" = 0 ] || fail "C: the advisor through the pooler, exit $ra"
    fi
  else
    echo "C ADVISOR NOT RUN: this tree holds no TestAdvisorThroughPoolerLive"
  fi
  p2=$(pgb i "$ip" appdb 'ignore_startup_parameters = extra_float_digits, search_path')
  if [ "$p2" = 0 ]; then
    fail "C: the pooler that drops search_path never answered its probe"
  else
    printf '  - name: cpbi\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb sslmode=disable"\n' "$p2" >> "$CFG"
    timeout 90 "$BIN" collect -config "$CFG" -instance cpbi -once tables > "$S/drop.txt" 2>&1; rc=$?
    echo "DROPPED PARAMETER: exit $rc: $(grep -m1 -iE 'search_path|error' "$S/drop.txt" | cut -c1-400)"
    { [ "$rc" != 0 ] && grep -q 'search_path reads' "$S/drop.txt"; } || fail "C: a pooler that drops search_path was not refused in words"
  fi
  # the string's own options naming a search_path, through the pooler that passes pgvigil's: which one the session
  # holds is printed (the read-back refuses anything but pgvigil's), and a plant reached is a FAIL as everywhere
  if [ "$p1" != 0 ]; then
    printf '  - name: cpbo\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb sslmode=disable options='"'"'-c search_path=public,pg_catalog'"'"'"\n' "$p1" >> "$CFG"
    bo=$(warns "$c")
    timeout 90 "$BIN" collect -config "$CFG" -instance cpbo -once tables > "$S/opt.txt" 2>&1; rc=$?
    ao=$(warns "$c")
    if [ "$rc" = 0 ] && ! grep -q 'search_path reads' "$S/opt.txt"; then won="pgvigil's startup key (the collection ran)"
    elif grep -q 'search_path reads' "$S/opt.txt"; then won="the options' value (refused at the read-back: $(grep -m1 -oE 'search_path reads [^:]*' "$S/opt.txt" | cut -c1-120))"
    else won="neither read: exit $rc: $(grep -m1 -iE 'error|refused' "$S/opt.txt" | cut -c1-300)"; fi
    echo "OPTIONS THROUGH THE POOLER: $won"
    [ "$((ao - bo))" = 0 ] || fail "REACH (C) options through the pooler: plant warnings $((ao - bo))"
  fi
fi
fi

# shown <setting> <direct> <second client> <pgvigil's value> [pgvigil's other value]: one setting of part D in words
shown() {
  if { [ "$3" = "$4" ] || { [ -n "${5:-}" ] && [ "$3" = "$5" ]; }; } && [ "$2" != "$3" ]; then echo "$1: direct $2, the second client $3 = the value pgvigil's session sets: LEFT ON THE SERVER CONNECTION"
  elif [ "$3" = "$2" ]; then echo "$1: direct $2, the second client $3: its own"
  else echo "$1: direct $2, the second client $3, pgvigil's $4: neither"; fi
}
if part D; then
echo "== D. what a second client of the same login on the same pool reads after pgvigil's session (printed, not judged)"
if [ "$PGB" != 1 ]; then
  echo "D NOT RUN: the image $PGB_IMAGE is not on this host and could not be pulled"
else
  Q="SELECT pg_catalog.current_setting('statement_timeout'), pg_catalog.current_setting('lock_timeout'), pg_catalog.current_setting('default_transaction_read_only'), pg_catalog.current_setting('application_name'), pg_catalog.current_setting('search_path'), pg_catalog.pg_backend_pid()"
  for v in $MAJORS; do
    cv=${CTR[$v]:-}; [ -n "$cv" ] || continue
    ipv=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$cv")
    docker exec -i "$cv" psql -U pgv_app -d appdb2 -X -q -v ON_ERROR_STOP=1 -c "CREATE TABLE public.pgv_scratch (id int)" \
      -c "GRANT INSERT ON public.pgv_scratch TO pgv_mon" >/dev/null 2>&1 || { echo "D pg$v NOT RUN: the scratch table was not made"; continue; }
    direct=$(psql "host=127.0.0.1 port=${PORT[$v]} user=pgv_mon dbname=appdb2 sslmode=disable application_name=pgv_second" -XAt -F '|' -c "$Q" 2>&1 | head -1)
    pd=$(pgb d$v "$ipv" appdb2 'ignore_startup_parameters = extra_float_digits')
    if [ "$pd" = 0 ]; then echo "D pg$v NOT RUN: the pooler never answered its probe"; continue; fi
    printf '  - name: cpd%s\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=appdb2 sslmode=disable"\n' "$v" "$pd" >> "$CFG"
    timeout 90 "$BIN" collect -config "$CFG" -instance "cpd$v" -once indexes > "$S/d$v.txt" 2>&1; rc=$?
    second=$(psql "host=127.0.0.1 port=$pd user=pgv_mon dbname=appdb2 sslmode=disable application_name=pgv_second" -XAt -F '|' -c "$Q" 2>&1 | head -1)
    wr=$(psql "host=127.0.0.1 port=$pd user=pgv_mon dbname=appdb2 sslmode=disable application_name=pgv_second" -XAt -c "INSERT INTO public.pgv_scratch VALUES (1)" 2>&1 | head -1)
    echo "D pg$v $(docker exec "$cv" psql -U postgres -XAtc 'SHOW server_version' 2>&1 | head -1), pooler $PGB_IMAGE: pgvigil's session (collect indexes) exit $rc"
    echo "D pg$v the login on a direct connection: $direct"
    echo "D pg$v a second client on the same pool after it: $second"
    IFS='|' read -r d1 d2 d3 d4 d5 _ <<<"$direct"; IFS='|' read -r s1 s2 s3 s4 s5 _ <<<"$second"
    echo "D pg$v $(shown statement_timeout "$d1" "$s1" 30s)"
    echo "D pg$v $(shown lock_timeout "$d2" "$s2" 2s)"
    echo "D pg$v $(shown default_transaction_read_only "$d3" "$s3" on)"
    echo "D pg$v $(shown application_name "$d4" "$s4" pgvigil)"
    echo "D pg$v $(shown search_path "$d5" "$s5" pg_catalog 'pg_catalog, pg_temp')"
    echo "D pg$v the second client's INSERT: $wr"
  done
fi
fi

if part E; then
echo "== E. every SQL text of internal/collect prepared as the monitoring login under its own path and under pgvigil's, with the extensions its collections read put in; the advisor with hypopg and pg_qualstats"
[ -n "$BASE" ] || fail "E: no base binary (PGVIGIL_BASE_BIN or PGVIGIL_BASE_SRC): the collections' exits and server errors are not compared"
for v in $MAJORS; do
  img=pgv-cpath-ext:$v-$SUF; d=$S/ext$v; mkdir -p "$d"
  pk="postgresql-$v-pg-wait-sampling postgresql-$v-pg-stat-monitor postgresql-$v-cron postgresql-$v-pgagent postgresql-$v-hypopg postgresql-$v-pg-qualstats postgresql-$v-pg-store-plan"
  printf '%s\n' "FROM postgres:$v" "RUN apt-get update >/dev/null 2>&1; for p in $pk; do if apt-get install -y -q \$p >/dev/null 2>&1; then echo \$p >> /pgv-installed; else echo \$p >> /pgv-missing; fi; done; touch /pgv-installed /pgv-missing" > "$d/Dockerfile"
  if ! docker build -q -t "$img" "$d" > "$d/build.out" 2>&1; then fail "E pg$v: the image did not build: $(tail -2 "$d/build.out" | tr '\n' ' ')"; continue; fi
  IMGS="$IMGS $img"
  echo "E pg$v packages put in: $(docker run --rm "$img" cat /pgv-installed | tr '\n' ' ')"
  echo "E pg$v packages its apt source does not hold: $(docker run --rm "$img" cat /pgv-missing | tr '\n' ' ')"
  libs=pg_stat_statements
  for l in pg_wait_sampling pg_stat_monitor pg_cron pg_qualstats pg_store_plans; do docker run --rm "$img" test -f "/usr/lib/postgresql/$v/lib/$l.so" && libs="$libs,$l"; done
  echo "E pg$v shared_preload_libraries: $libs"
  c=pgv-cpath-ext$v-$SUF; MADE="$MADE $c"
  docker run -d --name "$c" -e POSTGRES_HOST_AUTH_METHOD=trust -p "127.0.0.1::5432" "$img" -c shared_preload_libraries="$libs" \
    -c cron.database_name=walkdb -c pg_qualstats.sample_rate=1 -c "log_line_prefix=%m [%p] %u %a " >/dev/null || { fail "E pg$v: the container did not start"; continue; }
  p=$(hostport "$c" 5432)
  up=0; for _ in $(seq 1 60); do docker exec "$c" psql -U postgres -XAtc 'SELECT 1' >/dev/null 2>&1 && { up=1; break; }; sleep 2; done
  [ "$up" = 1 ] || { fail "E pg$v: the server never answered (its log: $(docker logs "$c" 2>&1 | tail -2 | tr '\n' ' '))"; continue; }
  docker exec -i "$c" psql -U postgres -X -q -v ON_ERROR_STOP=1 -c "CREATE ROLE pgv_mon LOGIN IN ROLE pg_monitor" -c "CREATE DATABASE walkdb" \
    -c "ALTER ROLE pgv_mon SET log_statement = 'all'" >/dev/null || { fail "E pg$v: the role and the database"; continue; }
  em=""; en=""
  for e in pg_stat_statements pg_buffercache amcheck pgstattuple pg_trgm pg_wait_sampling pg_stat_monitor pg_store_plans pg_cron pgagent system_stats hypopg pg_qualstats; do
    if docker exec -i "$c" psql -U postgres -d walkdb -X -q -c "CREATE EXTENSION IF NOT EXISTS $e" >/dev/null 2>&1; then em="$em $e"; else en="$en $e"; fi
  done
  echo "E pg$v extensions made in walkdb:$em"
  echo "E pg$v NOT PROVEN, the reads of these extensions (not made on this server):$en"
  # the jobs collection reads cron's and pgAgent's tables, which pg_monitor may not read: the login is given what it
  # needs to read them, so their texts are prepared rather than refused alike under both paths
  for sch in cron pgagent; do
    case " $em " in *" pg_$sch "*|*" $sch "*) ;; *) continue ;; esac
    docker exec -i "$c" psql -U postgres -d walkdb -X -q -v ON_ERROR_STOP=1 -c "GRANT USAGE ON SCHEMA $sch TO pgv_mon" \
      -c "GRANT SELECT ON ALL TABLES IN SCHEMA $sch TO pgv_mon" >/dev/null && echo "E pg$v the login may read the schema $sch" \
      || fail "E pg$v: the read right on the schema $sch"
  done
  PGVIGIL_SQLWALK_DSN="host=127.0.0.1 port=$p user=pgv_mon dbname=walkdb sslmode=disable" go test -count=1 -run 'TestCollectSQLUnderFixedPathLive' -v ./internal/collect/ > "$S/e$v.txt" 2>&1; re=$?
  grep -E 'FIXED PATH|NOT WALKED|ABSENT HERE|SQL texts walked|^(--- |FAIL|ok|panic)' "$S/e$v.txt" | sed "s/^/  pg$v /" | cut -c1-400
  [ "$re" = 0 ] || fail "E pg$v: the walk, exit $re"
  # the texts the walk could not prepare are built at run time: every collection runs once against walkdb, these
  # extensions in, judged as part A's runs (the base binary's exit, no refusal at the read-back, a clean run)
  printf '  - name: cpe%s\n    dsn: "host=127.0.0.1 port=%s user=pgv_mon dbname=walkdb sslmode=disable"\n' "$v" "$p" >> "$CFG"
  [ -n "$BASE" ] && baseall "$c" "cpe$v" "(E) pg$v"
  runall "$c" "cpe$v" "(E) pg$v"
  if [ "$v" = "$FIRST" ]; then
    # each name tested on its own: one pattern holding both words would need a space between them for each
    hy=0; case " $em " in *" hypopg "*) hy=$((hy + 1)) ;; esac; case " $em " in *" pg_qualstats "*) hy=$((hy + 1)) ;; esac
    if [ "$hy" = 2 ]; then
      # the advisor row's aborted run also through PgBouncer: transaction mode, one server connection, both timeouts
      # tracked - its next client is the run's own server session (the row reads pg_backend_pid on both sides)
      hpa=""
      if [ "$PGB" = 1 ]; then
        ipe=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$c")
        pe=$(pgbany h "$ipe" $'ignore_startup_parameters = extra_float_digits\ntrack_extra_parameters = statement_timeout, lock_timeout')
        if [ "$pe" != 0 ]; then hpa="host=127.0.0.1 port=$pe"; echo "E pg$v the advisor's pooler: $PGB_IMAGE, port $pe"; else fail "E pg$v: the advisor's pooler never answered its probe"; fi
      else
        echo "E pg$v NOT PROVEN (the advisor's row through PgBouncer): no PgBouncer image"
      fi
      PGVIGIL_CPATH_HYPO_POOLER="$hpa" PGVIGIL_CPATH_HYPO_DSN="host=127.0.0.1 port=$p user=postgres dbname=postgres sslmode=disable" go test -count=1 -run 'TestAdvisorHypoLive' -v ./internal/advisor/ > "$S/eh.txt" 2>&1; rh=$?
      grep -E '^(=== RUN|--- |    .*_test.go|PASS|FAIL|ok|panic)' "$S/eh.txt" | sed 's/^/  /' | cut -c1-400
      [ "$rh" = 0 ] || fail "E pg$v: the advisor with hypopg, exit $rh"
    else
      echo "E pg$v NOT PROVEN (the advisor with hypopg): hypopg or pg_qualstats was not made on this server"
    fi
  fi
done
fi

if part F; then
echo "== F. what an upgrade does to the stored texts of the index and schema reads: the base binary's read, then the fixed binary's, on one repository"
cf0=${CTR[$FIRST]:-}
if [ -z "$BASE" ]; then fail "F: no base binary (PGVIGIL_BASE_BIN or PGVIGIL_BASE_SRC): nothing to set the texts against"
elif [ -z "$cf0" ]; then fail "F: no container of PostgreSQL $FIRST"
else
  # in appdb2's public: an extension's operator class that is not the type's default, a function of the database's
  # own in an index expression, and a duplicate pair, so the unused and the duplicate arms both store their texts
  docker exec -i "$cf0" psql -U postgres -d appdb2 -X -q -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS citext" \
    -c "CREATE FUNCTION public.pgv_lower(t text) RETURNS text LANGUAGE sql IMMUTABLE AS 'SELECT pg_catalog.lower(t)'" \
    -c "CREATE TABLE public.fpeople (id int PRIMARY KEY, tag public.citext NOT NULL, name text NOT NULL)" \
    -c "INSERT INTO public.fpeople SELECT g, 'Tag' || g, 'n' || g FROM generate_series(1, 5000) g" \
    -c "CREATE INDEX fp_tag_pat ON public.fpeople (tag public.citext_pattern_ops)" \
    -c "CREATE INDEX fp_tag_pat_dup ON public.fpeople (tag public.citext_pattern_ops)" \
    -c "CREATE INDEX fp_name_fn ON public.fpeople (public.pgv_lower(name))" -c "VACUUM ANALYZE public.fpeople" >/dev/null \
    || fail "F pg$FIRST: the table and its indexes"
  FR="$RBASE dbname=$REPO_DB"
  FQ="SELECT s.index_name, s.problem, s.first_seen, coalesce(s.covered_by, '-'), coalesce(s.covered_by_def, '-'), coalesce(s.index_def, '-'), coalesce(s.drop_sql, '-'), coalesce(s.undo_sql, '-'), coalesce(s.supports_fk::text, '-') FROM pgvigil.index_state s JOIN pgvigil.instances i ON i.instance_id = s.instance_id WHERE i.name = 'cpii$FIRST' AND s.table_name = 'fpeople' AND s.is_present ORDER BY 1, 2"
  FC="SELECT count(*) FROM pgvigil.schema_changes c JOIN pgvigil.instances i ON i.instance_id = c.instance_id WHERE i.name = 'cpii$FIRST' AND c.change = 'changed'"
  # the inventory keeps every index with its columns and definition as pg_get_indexdef prints them, and moves its row
  # (snapshot_at) when either text differs from the read before: the texts and first_seen are set side by side
  FI="SELECT v.index_name, v.first_seen, coalesce(v.columns, '-'), coalesce(v.index_def, '-') FROM pgvigil.index_inventory v JOIN pgvigil.instances i ON i.instance_id = v.instance_id WHERE i.name = 'cpii$FIRST' AND v.table_name = 'fpeople' AND v.is_present ORDER BY 1"
  # appdb2's row of the databases the indexes read covered: every read of the database rewrites it (its snapshot_at),
  # a read that failed there leaves it as it was
  FD="SELECT d.snapshot_at FROM pgvigil.index_databases d JOIN pgvigil.instances i ON i.instance_id = d.instance_id WHERE i.name = 'cpii$FIRST' AND d.datname = 'appdb2'"
  # fq <query> <file>: one read of the repository into a file, psql stopping at an error and its exit returned, so
  # two failed reads never stand as two equal files of the same error's lines
  fq() { psql "$FR" -XAt -v ON_ERROR_STOP=1 -F ' | ' -c "$1" > "$2" 2>&1; }
  # pin <file> <fields> <keys> <want> <what>: every line splits into <fields> fields on ' | ', and the sorted keys (the
  # first field, or with keys 2 the first two joined by '|') are exactly <want>: the content, not a count of lines
  pin() {
    local bad got
    bad=$(awk -F ' \\| ' -v n="$2" 'NF != n { c++ } END { print c + 0 }' "$1")
    got=$(awk -F ' \\| ' -v k="$3" '{ print (k == 2 ? $1 "|" $2 : $1) }' "$1" | LC_ALL=C sort | paste -sd' ' -)
    [ "$bad" = 0 ] || fail "F $5: $bad line(s) not of $2 fields"
    [ "$got" = "$4" ] || fail "F $5: the rows are '$got', not '$4'"
  }
  # fread <binary> <which>: the indexes and schema reads of one binary, each exit printed (a read that failed on one
  # database is 'partial' and the import keeps that database's rows as they were, so equal texts alone can be two
  # reads of one stored set), and the monitoring login's server errors around the two reads
  fread() {
    local n rc eb ea
    eb=$(errs "$cf0")
    for n in indexes schema; do
      timeout 90 "$1" collect -config "$CFG" -instance "cpii$FIRST" -once "$n" > "$S/f.txt" 2>&1; rc=$?
      echo "F the $2 binary's $n read: exit $rc"
      [ "$rc" = 0 ] || fail "F the $2 binary's $n read: exit $rc: $(tail -1 "$S/f.txt" | cut -c1-200)"
    done
    ea=$(errs "$cf0")
    echo "F the $2 binary's two reads: server errors of the monitoring login $((ea - eb))"
    [ "$ea" -gt "$eb" ] && { fail "F the $2 binary's reads raised $((ea - eb)) server error(s)"; errshow "$cf0" "$eb" "$ea"; }
  }
  # frepo <which>: the stored rows after that binary's reads
  frepo() {
    fq "$FQ" "$S/f-$1.txt" || fail "F the index rows' read after the $1 binary: psql exit $?: $(head -1 "$S/f-$1.txt" | cut -c1-200)"
    fq "$FI" "$S/fi-$1.txt" || fail "F the inventory's read after the $1 binary: psql exit $?: $(head -1 "$S/fi-$1.txt" | cut -c1-200)"
    fq "$FC" "$S/fc-$1.txt" || fail "F the schema's 'changed' count after the $1 binary: psql exit $?: $(head -1 "$S/fc-$1.txt" | cut -c1-200)"
    fq "$FD" "$S/fd-$1.txt" || fail "F appdb2's index_databases row after the $1 binary: psql exit $?: $(head -1 "$S/fd-$1.txt" | cut -c1-200)"
  }
  fread "$BASE" base; frepo base
  fread "$BIN" fixed; frepo fixed
  fdb=$(head -1 "$S/fd-base.txt"); fdf=$(head -1 "$S/fd-fixed.txt")
  echo "F appdb2's index_databases.snapshot_at: $fdb after the base read, $fdf after the fixed read"
  { [ -n "$fdb" ] && [ -n "$fdf" ] && [ "$fdf" != "$fdb" ]; } || fail "F the fixed read did not rewrite appdb2's row of pgvigil.index_databases: it stored nothing of that database"
  FQK='fp_name_fn|unused fp_tag_pat_dup|duplicate fp_tag_pat_dup|unused'
  FIK='fp_name_fn fp_tag_pat fp_tag_pat_dup fpeople_pkey'
  echo "F the rows of fpeople's indexes (index | problem | first_seen | covered_by | covered_by_def | index_def | drop_sql | undo_sql | supports_fk)"
  sed 's/^/  BASE /' "$S/f-base.txt"; sed 's/^/  FIX  /' "$S/f-fixed.txt"
  pin "$S/f-base.txt" 9 2 "$FQK" "the index rows after the base read"; pin "$S/f-fixed.txt" 9 2 "$FQK" "the index rows after the fixed read"
  if cmp -s "$S/f-base.txt" "$S/f-fixed.txt"; then echo "F every stored text and first_seen the same after the fixed read"; else fail "F the fixed read stored other texts, or new rows (above)"; fi
  echo "F the inventory's rows of fpeople's indexes (index | first_seen | columns | index_def)"
  sed 's/^/  BASE /' "$S/fi-base.txt"; sed 's/^/  FIX  /' "$S/fi-fixed.txt"
  pin "$S/fi-base.txt" 4 1 "$FIK" "the inventory after the base read"; pin "$S/fi-fixed.txt" 4 1 "$FIK" "the inventory after the fixed read"
  if cmp -s "$S/fi-base.txt" "$S/fi-fixed.txt"; then echo "F the inventory's texts and first_seen the same after the fixed read"; else fail "F the fixed read put other texts in the inventory (above)"; fi
  fcb=$(head -1 "$S/fc-base.txt"); fcf=$(head -1 "$S/fc-fixed.txt")
  echo "F the schema's 'changed' rows: $fcb after the base read, $fcf after the fixed read"
  case "$fcb|$fcf" in *[!0-9\|]*|'|'*|*'|') fail "F the schema's 'changed' count is not a number: '$fcb', '$fcf'" ;; esac
  [ "$fcf" = "$fcb" ] || fail "F the fixed read made the schema read $fcf 'changed' row(s), $fcb before it"
fi
fi

if [ "$FAILED" = 0 ]; then echo "PROOF OK"; else echo "PROOF FAILED: $FAILED row(s)"; exit 1; fi
