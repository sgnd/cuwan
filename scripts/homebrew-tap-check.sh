#!/bin/sh
# Runs the Formulae check of sgnd/homebrew-tap on the formula files given:
# valid Ruby, only release archives of sgnd/<name> on github.com, and one
# SHA-256 for each url. The release workflow runs it before it pushes a
# formula, because a push to the tap's main runs that check only after the
# formula is live. The commands are those of the step "Check every formula"
# in the tap's .github/workflows/check.yml; change both together.
# Usage: scripts/homebrew-tap-check.sh Formula/cuwan.rb
set -u

status=0
for f in "$@"; do
  [ -e "$f" ] || { echo "homebrew-tap-check: no file $f" >&2; status=1; continue; }
  name=$(basename "$f" .rb)
  ruby -c "$f" >/dev/null || status=1
  urls=$(grep -c '^ *url "' "$f")
  shas=$(grep -cE '^ *sha256 "[0-9a-f]{64}"$' "$f")
  [ "$urls" -gt 0 ] && [ "$urls" -eq "$shas" ] || { echo "::error file=$f::$urls urls but $shas sha256 lines"; status=1; }
  if grep '^ *url "' "$f" | grep -vqE "^ *url \"https://github.com/sgnd/$name/releases/download/v[0-9]+\.[0-9]+\.[0-9]+/[A-Za-z0-9_.-]+\"$"; then
    echo "::error file=$f::a url that is not a release archive of sgnd/$name"; status=1
  fi
done
[ $# -gt 0 ] || { echo "usage: homebrew-tap-check.sh FORMULA.rb..." >&2; status=2; }
exit $status
