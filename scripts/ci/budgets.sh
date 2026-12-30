#!/bin/sh
# Kind 8 budgets: fail when the linux amd64 binary passes its size or start
# time limit. Run from the top of the repository on ubuntu-latest:
#   sh scripts/ci/budgets.sh
#
# The limits come from v1.0.3, built as the release builds (make build uses
# the same flags as make dist):
#   size: 8159392 bytes, the raw cuwan binary extracted from
#         cuwan_linux_amd64.tar.gz of v1.0.3 (the archive itself is 3702366
#         bytes); limit 9000000 bytes, about 10% above
#   start: `cuwan version`, median of 21 runs after 3 warm-up runs; limit
#         50 ms. A static Go binary starts in a few ms; the margin covers a
#         slow shared runner. The run prints the measured median: lower the
#         limit to about twice that once a few runs on main have shown it.
# Raise a limit only in a pull request that says why the binary grew.
set -eu

SIZE_LIMIT=9000000
START_LIMIT_MS=50
RUNS=21
bin=bin/cuwan

[ -x "$bin" ] || make build
size=$(wc -c <"$bin" | tr -d ' ')

for _ in 1 2 3; do "$bin" version >/dev/null; done
times=$(mktemp)
trap 'rm -f "$times"' EXIT
i=0
while [ "$i" -lt "$RUNS" ]; do
  a=$(date +%s%N)
  "$bin" version >/dev/null
  b=$(date +%s%N)
  echo $(((b - a) / 1000)) >>"$times"
  i=$((i + 1))
done
median_us=$(sort -n "$times" | sed -n "$(((RUNS + 1) / 2))p")

echo "size: $size bytes (limit $SIZE_LIMIT)"
echo "start: median $median_us us of $RUNS runs (limit ${START_LIMIT_MS} ms)"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  {
    echo "| Budget | Measured | Limit |"
    echo "|---|---|---|"
    echo "| binary size (linux amd64) | $size bytes | $SIZE_LIMIT bytes |"
    echo "| start time (\`cuwan version\`, median of $RUNS) | $median_us us | $START_LIMIT_MS ms |"
  } >>"$GITHUB_STEP_SUMMARY"
fi

fail=0
if [ "$size" -gt "$SIZE_LIMIT" ]; then
  echo "::error::the binary is $size bytes, over the limit of $SIZE_LIMIT"
  fail=1
fi
if [ "$median_us" -gt $((START_LIMIT_MS * 1000)) ]; then
  echo "::error::cuwan version takes $median_us us (median), over the limit of $START_LIMIT_MS ms"
  fail=1
fi
exit "$fail"
