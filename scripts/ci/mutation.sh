#!/bin/sh
# Kind 7 mutation: run gremlins on the Go files given and count the mutants
# that the tests of their package catch. Run from the top of the repository:
#   sh scripts/ci/mutation.sh internal/live/guard.go [FILE...]
# A FILE is a .go file under internal/, not a _test.go file. The tool is
# open source and installed at an exact version, outside go.mod.
#
# Settings, from the environment:
#   MUTATION_DIR    scratch folder (default: a new one from mktemp -d)
#   MUTATION_OUT    report file (default: mutants.tsv in the scratch folder):
#                   one line per mutant that is not killed, tab separated:
#                   file, line, column, mutant type, status. The name
#                   ends in .tsv, and a file that git tracks is refused;
#                   any other file there is overwritten
#   MUTATION_LIMIT  limit for the whole run, in minutes, 1 to 9999
#                   (default 50)
#
# Output: counts only. The report stays in a file; the logs of the tools
# are beside it, named MUTATION_OUT.*.log. Inside GitHub Actions the script
# refuses unless CUWAN_MUTATION_PRIVATE_CI=1 says the repository is private.
#
# Exit codes:
#   0  every mutant of every FILE is killed or not viable, and each FILE
#      has a killed one
#   2  refused: an argument or a setting, or GitHub Actions as above
#   3  a mutant is neither killed nor not viable
#   4  a package's own tests do not pass without a mutant
#   5  a tool or a command of this script failed or is missing, or there is
#      no readable report
#   6  the limit ended the run
#   7  a FILE has no mutants, or none that is viable, so nothing was checked
#      in it
set -eu

GREMLINS=github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0

files=
finished=" "
planned=
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
note() { echo "- $*" >>"$summary" || :; }
say() {
  echo "$*"
  note "$*"
}
warn() {
  echo "::warning::$*"
  note "warning: $*"
}
# finish CODE: the only way to end the run with a code of the list above
finish() {
  planned=1
  exit "$1"
}
refuse() {
  echo "mutation.sh: $*" >&2
  finish 2
}
# stop CODE MESSAGE: end the run and name the files that have no result
stop() {
  code=$1
  shift
  echo "::error::$*"
  note "error: $*"
  for f in $files; do
    case $finished in *" $f "*) ;; *) say "$f: no result" ;; esac
  done
  finish "$code"
}
# a command that fails unforeseen ends the shell with a code of its own,
# which could read as another one of the list
trap 'rc=$?; [ -n "$planned" ] || stop 5 "a command of the script failed with exit code $rc"' EXIT

if [ "${GITHUB_ACTIONS:-}" = true ] && [ "${CUWAN_MUTATION_PRIVATE_CI:-}" != 1 ]; then
  refuse "not run in GitHub Actions unless CUWAN_MUTATION_PRIVATE_CI=1 (a private repository)"
fi

[ "$#" -gt 0 ] || refuse "name one or more .go files under internal/"
for f in "$@"; do
  # first, so that a name with a line break or a space is never printed
  case $f in
    '' | *[!A-Za-z0-9_./-]*) refuse "a file name is empty or has a character other than letters, digits and _ . / -" ;;
  esac
  case $f in
    *..* | *//* | */./*) refuse "$f: write the plain path from the top of the repository" ;;
    *_test.go) refuse "$f: a test file is not mutated" ;;
    internal/*/*.go) ;;
    *) refuse "$f: not a .go file of a package under internal/" ;;
  esac
  [ -f "$f" ] || refuse "$f: no such file"
done
files=$(printf '%s\n' "$@" | LC_ALL=C sort -u)

limit=${MUTATION_LIMIT:-50}
case $limit in
  *[!0-9]* | 0* | ?????*) refuse "MUTATION_LIMIT is a whole number of minutes from 1 to 9999" ;;
esac
case ${MUTATION_OUT:-mutants.tsv} in
  *.tsv) ;;
  *) refuse "MUTATION_OUT is a file name that ends in .tsv" ;;
esac
deadline=$(($(date +%s) + limit * 60))

dir=${MUTATION_DIR:-$(mktemp -d)}
mkdir -p "$dir" || refuse "cannot make the folder MUTATION_DIR"
dir=$(cd "$dir" && pwd)
out=${MUTATION_OUT:-$dir/mutants.tsv}
if [ -e "$out" ] && git --literal-pathspecs -C "$(dirname -- "$out")" \
  ls-files --error-unmatch -- "$(basename -- "$out")" >/dev/null 2>&1; then
  refuse "MUTATION_OUT is a file that git tracks"
fi
(: >"$out") 2>/dev/null || refuse "cannot write the file MUTATION_OUT"

# limited LOG COMMAND...: run a command in the time that is left, with its
# output in LOG
limited() {
  to=$1
  shift
  left=$((deadline - $(date +%s)))
  [ "$left" -gt 0 ] || return 124
  timeout -k 30 "$left" "$@" >>"$to" 2>&1
}

# check_limit CODE: stop when the command that ended with CODE met the limit
check_limit() {
  if [ "$1" -eq 124 ] || { [ "$1" -ne 0 ] && [ "$(date +%s)" -ge "$deadline" ]; }; then
    stop 6 "the limit of $limit minutes ended the run"
  fi
}

say "report file: $out"
for tool in go jq timeout; do
  command -v "$tool" >/dev/null || stop 5 "$tool is not installed"
done

# the settings CI gives "make test", with and without a mutant
export CGO_ENABLED=0 CUWAN_KEYCHAIN=off
log=$out.install.log
: >"$log"
rc=0
limited "$log" env "GOBIN=$dir/bin" go install "$GREMLINS" || rc=$?
check_limit "$rc"
[ "$rc" -eq 0 ] || stop 5 "installing gremlins failed with exit code $rc; log: $log"
workers=$(getconf _NPROCESSORS_ONLN)

survivors=0
empty=0
for pkg in $(for f in $files; do dirname "$f"; done | LC_ALL=C sort -u); do
  name=$(echo "$pkg" | tr / -)
  log=$out.$name.log
  json=$dir/$name.json
  all=$dir/$name.mutants # not .tsv, which MUTATION_OUT may be
  : >"$log"
  # a report left by an earlier run must not count for this one
  rm -f "$json"

  rc=0
  limited "$log" go test -count=1 "./$pkg" || rc=$?
  check_limit "$rc"
  [ "$rc" -eq 0 ] || stop 4 "$pkg: its own tests fail without a mutant, exit code $rc; log: $log"
  # the time go test prints for the package leaves out the build
  secs=$(awk '$1 == "ok" { t = $3 } END { if (sub(/s$/, "", t) && t ~ /^[0-9.]+$/) print t }' "$log")
  [ -n "$secs" ] || stop 4 "$pkg: go test found no tests; log: $log"

  # gremlins takes a folder, so the other files in it are left out by name
  for f in $files; do echo "${f#"$pkg"/}"; done >"$dir/keep"
  others=$(find "$pkg" -name '*.go' ! -name '*_test.go' | sed "s|^$pkg/||" |
    grep -vxF -f "$dir/keep" | sed 's/[.]/\\./g' | paste -s -d '|' -)
  set -- unleash --workers "$workers" --output "$json"
  [ -z "$others" ] || set -- "$@" --exclude-files "^($others)\$"
  rc=0
  # A mutant can make a loop that never ends and fills the memory, and the
  # computer then ends the whole run. So each process gets 4 GiB of address
  # space at most: such a test fails, which kills its mutant. macOS has no
  # such limit.
  (
    # shellcheck disable=SC3045 # dash and bash have it
    ulimit -v 4194304 2>/dev/null || :
    limited "$log" "$dir/bin/gremlins" "$@" "./$pkg"
  ) || rc=$?
  check_limit "$rc"
  # 19: no mutant that ran was killed or lived; the report is written and
  # says what became of each
  case $rc in
    0 | 19) ;;
    *) stop 5 "$pkg: gremlins failed with exit code $rc; log: $log" ;;
  esac
  # with no mutant at all gremlins says so and writes no report
  if [ "$rc" -eq 0 ] && [ ! -e "$json" ] && grep -q '^No mutants in scope' "$log"; then
    echo '{"files":[],"elapsed_time":0}' >"$json"
  fi
  jq -e '(.elapsed_time | type == "number") and (.files | type == "array") and
    all(.files[]; (.file_name | type == "string") and (.mutations | type == "array") and
      all(.mutations[]; (.line | type == "number") and (.column | type == "number") and
        (.type | type == "string") and (.status | type == "string")))' \
    "$json" >/dev/null 2>>"$log" ||
    stop 5 "$pkg: gremlins ended with exit code $rc and no readable report; log: $log"
  # a file name in the report is relative to the folder gremlins was given
  jq -r '.files[] | .file_name as $f | .mutations[] | [$f, .line, .column, .type, .status] | @tsv' "$json" >"$all"
  took=$(jq -r .elapsed_time "$json")

  for f in $files; do
    [ "$(dirname "$f")" = "$pkg" ] || continue
    awk -F '\t' -v OFS='\t' -v name="${f#"$pkg"/}" -v file="$f" \
      '$1 == name { $1 = file; print }' "$all" >"$dir/file.mutants"
    awk -F '\t' '$5 != "KILLED"' "$dir/file.mutants" >>"$out"
    counts=$(awk -F '\t' '{ n[$5]++ } END {
      k = n["KILLED"]; l = n["LIVED"]; c = n["NOT COVERED"]; t = n["TIMED OUT"]; v = n["NOT VIABLE"]
      printf "%d %d %d %d %d %d %d", NR, k, l, c, t, v, NR - k - l - c - t - v }' "$dir/file.mutants")
    # shellcheck disable=SC2086 # seven numbers
    set -- $counts
    finished="$finished$f "
    if [ "$1" -eq 0 ]; then
      empty=1
      say "$f: no mutants in the report, so this is not a pass"
      continue
    fi
    say "$f: $1 mutants: $2 killed, $3 lived, $4 not covered, $5 timed out, $6 not viable, $7 other"
    [ "$1" -eq $(($2 + $6)) ] || survivors=1
    if [ "$1" -eq "$6" ]; then
      empty=1
      say "$f: no mutant could be judged, none is viable, so this is not a pass"
    fi
  done

  total=$(awk 'END { print NR }' "$all")
  # a mutant that is not covered or is skipped costs no test run
  ran=$(awk -F '\t' '$5 != "NOT COVERED" && $5 != "SKIPPED" { n++ } END { print n + 0 }' "$all")
  say "$pkg: $total mutants, $ran run; tests without a mutant $secs s, mutation run $took s, $workers workers"
  short=$(awk -v n="$ran" -v t="$secs" -v w="$workers" -v e="$took" 'BEGIN { print (e < n * t / w / 10) }')
  if [ "$short" = 1 ]; then
    warn "$pkg: the mutation run was too short for its mutants and test time; check the counts by hand"
  fi
done

for f in $files; do
  case $finished in *" $f "*) ;; *) stop 5 "the run skipped a file" ;; esac
done
[ "$survivors" -eq 0 ] || finish 3
[ "$empty" -eq 0 ] || finish 7
finish 0
