#!/bin/sh
# Kind 9 release and operations: install a published release with
# install.sh, check it, roll back to the release before, and open a store
# written by the new version with the old one.
#   sh scripts/ci/release-check.sh vX.Y.Z vX.Y.W
# $1 is the release to check, $2 the release before it. Run from a
# checkout of main with tags, on ubuntu-latest, inside dbus-run-session:
# the script starts an unlocked Secret Service there (gnome-keyring, a
# throwaway password), so the store can be written. It talks to GitHub
# only: no exchange, never --live.
set -eu

step() { echo "== $*"; }
fail() { echo "::error::$*"; exit 1; }

new=$1
old=$2
repo=sgnd/cuwan
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
bindir="$work/bin"
export CUWAN_HOME="$work/home"
export CUWAN_INSTALL_DIR="$bindir"
cuwan="$bindir/cuwan"
[ -n "${DBUS_SESSION_BUS_ADDRESS:-}" ] || fail "run inside dbus-run-session"
printf '%s' ci-throwaway | gnome-keyring-daemon --unlock --components=secrets >/dev/null
# install.sh as it was in the release to check, with its KEYS line
installer="$work/install.sh"
git show "$new:install.sh" >"$installer" || fail "no install.sh at $new"

# install VERSION: install.sh refuses a release whose checksums.txt is not
# signed with a key on its KEYS line or whose archive does not match it
install() {
  CUWAN_VERSION=$1 sh "$installer"
  got=$("$cuwan" version)
  echo "$got"
  case "$got" in *"$1"*) ;; *) fail "cuwan version says '$got', not $1" ;; esac
}

# check VERSION: the signature and checksum, by hand, the way install.sh
# checks them, so a change to install.sh cannot skip the check unseen
check() {
  d="$work/check-$1"
  mkdir -p "$d"
  for f in checksums.txt checksums.txt.sig cuwan_linux_amd64.tar.gz; do
    curl --proto '=https' --tlsv1.2 -fsSL -o "$d/$f" "https://github.com/$repo/releases/download/$1/$f"
  done
  head -1 "$d/checksums.txt" | grep -q "^cuwan-release $1 " || fail "$1: checksums.txt does not name $1"
  keys=$(sed -n 's/^KEYS="\(.*\)"$/\1/p' "$installer")
  ok=
  while read -r sig; do
    for key in $keys; do
      printf '%s\n' '-----BEGIN PUBLIC KEY-----' "MCowBQYDK2VwAyEA$key" '-----END PUBLIC KEY-----' >"$d/key"
      printf '%s' "$sig" | openssl base64 -d -A >"$d/sig" 2>/dev/null || continue
      if openssl pkeyutl -verify -pubin -inkey "$d/key" -rawin -in "$d/checksums.txt" -sigfile "$d/sig" >/dev/null 2>&1; then
        ok=yes
        cp "$d/key" "$d/good.key"
        cp "$d/sig" "$d/good.sig"
      fi
    done
  done <"$d/checksums.txt.sig"
  [ -n "$ok" ] || fail "$1: checksums.txt.sig is not a signature by a key of install.sh"
  want=$(awk '$2 == "cuwan_linux_amd64.tar.gz" { print $1 }' "$d/checksums.txt")
  have=$(sha256sum "$d/cuwan_linux_amd64.tar.gz" | cut -d' ' -f1)
  [ -n "$want" ] && [ "$want" = "$have" ] || fail "$1: the archive does not match checksums.txt"
  # a changed checksums.txt must fail with the key and signature that passed
  printf 'x' >>"$d/checksums.txt"
  if openssl pkeyutl -verify -pubin -inkey "$d/good.key" -rawin -in "$d/checksums.txt" -sigfile "$d/good.sig" >/dev/null 2>&1; then
    fail "$1: a changed checksums.txt still passed the signature check"
  fi
  echo "$1: signature and checksum good"
}

# run: the commands a person runs first, on a fresh or the current home
run() {
  "$cuwan" version
  out=$("$cuwan" exchange list) || fail "exchange list failed: $out"
  echo "$out"
}

step "check $new and $old"
check "$new"
check "$old"

step "install $new, fresh home"
install "$new"
run

step "$new writes the store"
printf '%s' ci-not-a-key | "$cuwan" secret set release_check
"$cuwan" secret list | grep -q release_check || fail "$new does not list the secret it wrote"

step "roll back to $old"
install "$old"
run

step "$old opens the store written by $new"
out=$("$cuwan" secret list) || fail "$old cannot open the store of $new: $out"
echo "$out"
echo "$out" | grep -q release_check || fail "$old does not list the secret written by $new"

step "forward again to $new"
install "$new"
"$cuwan" secret list | grep -q release_check || fail "$new does not list the secret after the round trip"
echo "release check passed: $new, rollback to $old"
