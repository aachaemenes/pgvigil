#!/usr/bin/env bash
# web-checks.sh - the web page's gates, in one place for CI's web job (Linux, Windows in Git for Windows' bash, macOS)
# and a local run (after 'npm ci' in web/):
#   1. 'npm run check' in web/ - the type check web/package.json names;
#   2. every web/src/<name>.test.mjs run by node on web/src/<name>.ts, bundled by web's own esbuild (each test's
#      header names this form; a module with no imports bundles to itself). node runs in the bundle's own folder and is
#      given the bundle as './<name>.mjs': a test turns its argument into a file URL against node's folder, and an
#      absolute Windows path (C:/...) would read there as a URL scheme;
#   3. internal/web/dist - the page the binary embeds - equal to a fresh 'npm run build' of web/: the committed bundle
#      is the source's, byte for byte (a dist left stale or edited by hand fails, naming the files that differ). The
#      build writes internal/web/dist in place; the committed copy is kept and put back on every way out - a failed
#      check, an error, an interrupt (Ctrl-C, a cancelled job) - so the run leaves the tree as it was.
# Exit 0 when all three hold; 1 naming each that does not. Needs node, and web/node_modules from 'npm ci'.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
[[ -x web/node_modules/.bin/esbuild ]] || { echo "web-checks: web/node_modules is missing: run 'npm ci' in web/ first" >&2; exit 2; }
bad=0
tmp=$(mktemp -d)
# the committed dist, once saved, goes back on every exit; INT and TERM end the run through that same exit
restore() { if [[ -d "$tmp/dist.committed" ]]; then rm -rf internal/web/dist && cp -a "$tmp/dist.committed" internal/web/dist; fi; rm -rf -- "$tmp"; }
trap restore EXIT; trap 'exit 130' INT; trap 'exit 143' TERM

if (cd web && npm run --silent check) > "$tmp/check.out" 2>&1; then
  echo "ok   npm run check"
else
  bad=$((bad + 1)); echo "FAIL npm run check:"; head -n 20 "$tmp/check.out" | sed 's/^/     /'
fi

n=0; failed=(); shopt -s nullglob   # no test file: the loop runs zero times and the count below says so
for t in web/src/*.test.mjs; do
  name=$(basename "$t" .test.mjs); src="web/src/$name.ts"; n=$((n + 1))
  if [[ ! -f "$src" ]]; then failed+=("$name (no $src)"); continue; fi
  if ! web/node_modules/.bin/esbuild "$src" --bundle --format=esm --platform=neutral --main-fields=module,main \
       --log-level=error --outfile="$tmp/$name.mjs" > "$tmp/$name.build" 2>&1; then
    failed+=("$name (its module does not bundle)"); head -n 5 "$tmp/$name.build" | sed 's/^/     /'; continue
  fi
  if ! (cd "$tmp" && node "$root/$t" "./$name.mjs") > "$tmp/$name.out" 2>&1; then
    # its FAIL lines; else (a test that dies before its own FAIL lines prints none) the first lines naming an error,
    # which carry the thrown message, and its last line; never ends the run
    failed+=("$name")
    { grep -E '^FAIL' "$tmp/$name.out" || { grep -m 3 -E 'Error|error' "$tmp/$name.out"; tail -n 1 "$tmp/$name.out"; }; } | head -n 8 | sed 's/^/     /' || true
  fi
done
if [[ $n -eq 0 ]]; then
  bad=$((bad + 1)); echo "FAIL no web/src/*.test.mjs found"
elif [[ ${#failed[@]} -eq 0 ]]; then
  echo "ok   $n web test file(s), each on its own bundled module"
else
  bad=$((bad + 1)); echo "FAIL ${#failed[@]} of $n web test file(s): ${failed[*]}"
fi

cp -a internal/web/dist "$tmp/dist.committed"
if (cd web && npm run --silent build) > "$tmp/build.out" 2>&1; then
  if diff -rq "$tmp/dist.committed" internal/web/dist > "$tmp/dist.diff" 2>&1; then
    echo "ok   internal/web/dist equals a fresh build of web/ ($(find internal/web/dist -type f | wc -l) files)"
  else
    bad=$((bad + 1)); echo "FAIL internal/web/dist differs from a fresh build of web/ (rebuild with 'npm run build' in web/ and commit it):"
    head -n 10 "$tmp/dist.diff" | sed -e "s|$tmp/dist.committed|internal/web/dist (committed)|g" -e 's/^/     /'
  fi
else
  bad=$((bad + 1)); echo "FAIL 'npm run build' in web/:"; tail -n 10 "$tmp/build.out" | sed 's/^/     /'
fi

if [[ $bad -gt 0 ]]; then echo "web-checks: $bad of 3 checks failed"; exit 1; fi
echo "web-checks: the type check, the web tests and the committed dist all hold"
