# dsn.sh - sourced by the proof scripts: dsn_set <keyword dsn> <key=value>... prints the dsn with each given key set
# once, its earlier value taken out (database is dbname's other name). pgvigil refuses a keyword string that gives one key twice, so a proof that aims an
# admin dsn at a database or a login of its own replaces the key. Values are the proofs' own: single-quoted, or no blank.
dsn_set() {
  local d=" $1 " kv k
  shift
  for kv in "$@"; do
    k=${kv%%=*}
    [[ $k == dbname ]] && k='(dbname|database)'
    while [[ $d =~ (.*)\ $k=(\'[^\']*\'|[^\ ]*)\ (.*) ]]; do d="${BASH_REMATCH[1]} ${BASH_REMATCH[-1]}"; done
    d="${d% } $kv "
  done
  d=${d# }
  printf '%s' "${d% }"
}
