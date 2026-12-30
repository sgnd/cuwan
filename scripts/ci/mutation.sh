#!/bin/sh
# Kind 7 mutation: run gremlins on internal/cli and internal/live within a
# time box and report the score of each package.
#   sh scripts/ci/mutation.sh
# The tool is open source and installed at an exact version, outside
# go.mod. When scripts/ci/mutation-baseline.txt exists (lines
# "PACKAGE EFFICACY", efficacy in percent), a package whose efficacy drops
# more than MAX_DROP points below it fails the run; without the file the
# run only reports. A gremlins failure other than the time box, or a run
# with no efficacy score, fails.
#
# Output: counts per status only. The tool's own log, which names the
# place of each mutant, stays in $out and is never printed or uploaded.
# Inside GitHub Actions the script refuses unless CUWAN_MUTATION_PRIVATE_CI=1
# says the repository is private.
set -eu

if [ "${GITHUB_ACTIONS:-}" = true ] && [ "${CUWAN_MUTATION_PRIVATE_CI:-}" != 1 ]; then
  echo "mutation.sh: not run in GitHub Actions unless CUWAN_MUTATION_PRIVATE_CI=1 (a private repository)" >&2
  exit 2
fi

GREMLINS=github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0
BOX_MINUTES=${BOX_MINUTES:-50}
MAX_DROP=10
baseline=scripts/ci/mutation-baseline.txt
out=${RUNNER_TEMP:-/tmp}/mutation
mkdir -p "$out"

go install "$GREMLINS"
gremlins=$(go env GOPATH)/bin/gremlins

fail=0
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
{
  echo "| Package | Efficacy | Coverage | Baseline |"
  echo "|---|---|---|---|"
} >>"$summary"
for pkg in internal/cli internal/live; do
  name=$(basename "$pkg")
  rc=0
  CUWAN_KEYCHAIN=off timeout "$((BOX_MINUTES / 2))m" \
    "$gremlins" unleash --output "$out/$name.json" "./$pkg" >"$out/$name.log" 2>&1 || rc=$?
  for st in KILLED LIVED "NOT COVERED" "TIMED OUT" "NOT VIABLE"; do
    printf '%s %s: %s\n' "$pkg" "$st" "$(grep -c "^ *$st " "$out/$name.log" || true)"
  done
  if [ "$rc" -eq 124 ]; then
    echo "::warning::$pkg: the mutation run passed its time box of $((BOX_MINUTES / 2)) minutes; no score"
    echo "| $pkg | timed out | | |" >>"$summary"
    continue
  fi
  if [ "$rc" -ne 0 ]; then
    echo "::error::$pkg: gremlins failed with exit code $rc"
    echo "| $pkg | failed ($rc) | | |" >>"$summary"
    fail=1
    continue
  fi
  eff=$(jq -er '.test_efficacy | numbers' "$out/$name.json" 2>/dev/null || true)
  cov=$(jq -r '.mutations_coverage | numbers' "$out/$name.json" 2>/dev/null || true)
  if [ -z "$eff" ]; then
    echo "::error::$pkg: no efficacy score in $out/$name.json"
    echo "| $pkg | no score | | |" >>"$summary"
    fail=1
    continue
  fi
  base=
  [ -f "$baseline" ] && base=$(awk -v p="$pkg" '$1 == p { print $2 }' "$baseline")
  echo "$pkg: efficacy $eff%, coverage ${cov:-?}%, baseline ${base:-none}"
  echo "| $pkg | $eff% | ${cov:-?}% | ${base:-none} |" >>"$summary"
  if [ -n "$base" ] && awk -v e="$eff" -v b="$base" -v m="$MAX_DROP" 'BEGIN { exit !(e < b - m) }'; then
    echo "::error::$pkg: efficacy $eff% is more than $MAX_DROP points below the baseline $base%"
    fail=1
  fi
done
exit "$fail"
