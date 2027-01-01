#!/bin/sh
# Install the latest cuwan release.
#
#   curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | sh
#
# Installs to /usr/local/bin when you can write there, otherwise to
# ~/.local/bin; it never runs sudo. Override with CUWAN_INSTALL_DIR=/some/dir.
# Install one version with CUWAN_VERSION=v0.1.0.
#
# A release is installed only when its checksums.txt is signed with the
# cuwan project's key (checksums.txt.sig), names the version asked for (or,
# without one, the tag of the newest release), and the archive matches it.
# The check needs OpenSSL 3 or perl, and sha256sum or shasum; a computer
# without them installs nothing. To check as well that an archive was built by
# the cuwan release workflow, download it and run
# `gh attestation verify FILE --repo sgnd/cuwan` (see SECURITY.md).
set -eu

REPO="sgnd/cuwan"
# The cuwan project's release keys: Ed25519 public keys in base64, with a
# space between two. The release workflow signs with the private key and
# checks the signature with this line before it publishes anything. While
# the line is empty, this script installs nothing (there is nothing to
# check a release with) and says so, and the release workflow stops before
# it publishes a release.
KEYS="4Dsz1chn+MTHddh1Lvz3n/LmlIoda69Po+HxHB12fKE="

source_hint="To use cuwan now, build it from source:
  git clone https://github.com/$REPO.git && cd cuwan && make build && ./bin/cuwan version"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux | darwin) ;;
  mingw* | msys* | cygwin*)
    echo "cuwan runs on macOS and Linux. Windows waits for a key store, so there is no Windows release." >&2
    exit 1 ;;
  *) echo "cuwan runs on macOS and Linux; there is no release for $os." >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "There is no cuwan release for this CPU ($(uname -m)): amd64 and arm64 only." >&2; exit 1 ;;
esac

# a key is 32 bytes: 44 characters of base64
keys=
for key in $KEYS; do
  if printf '%s\n' "$key" | grep -Eq '^[A-Za-z0-9+/]{43}=$'; then keys="$keys $key"; fi
done
if [ -z "$keys" ]; then
  echo "This install.sh holds no release key yet, so it cannot check that a release comes from the cuwan project; nothing was installed." >&2
  echo "cuwan is installed this way from its first signed release on; see https://github.com/$REPO/releases" >&2
  echo "$source_hint" >&2
  exit 1
fi

for tool in curl tar; do
  command -v "$tool" >/dev/null 2>&1 || { echo "The installer needs $tool. Install it, then run the line again." >&2; exit 1; }
done
if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
  echo "The installer checks the download against checksums.txt and needs sha256sum or shasum for that. This computer has neither, so nothing was installed." >&2
  echo "Install one (sha256sum is in the package coreutils, shasum in perl), then run the line again." >&2
  exit 1
fi

if [ -n "${CUWAN_INSTALL_DIR:-}" ]; then
  dir="$CUWAN_INSTALL_DIR"
  mkdir -p "$dir" 2>/dev/null || true
  if [ ! -d "$dir" ] || [ ! -w "$dir" ]; then
    echo "CUWAN_INSTALL_DIR=$dir is not a folder you can write to, and this installer never runs sudo." >&2
    echo "Choose a folder you own, or leave CUWAN_INSTALL_DIR out to use /usr/local/bin or ~/.local/bin." >&2
    echo "If cuwan must go into $dir, which needs root, run the line with 'sudo env CUWAN_INSTALL_DIR=$dir sh' in place of 'sh'." >&2
    exit 1
  fi
else
  dir="/usr/local/bin"
  if [ ! -w "$dir" ]; then
    dir="$HOME/.local/bin"
    mkdir -p "$dir"
  fi
fi

file="cuwan_${os}_${arch}.tar.gz"
# v: the version to install, asked for or the newest release's tag
v=
if [ -n "${CUWAN_VERSION:-}" ]; then
  case "$CUWAN_VERSION" in
    *[!A-Za-z0-9.+-]* | *..* | .* | -*)
      echo "CUWAN_VERSION=$CUWAN_VERSION is not a cuwan version. Write it as v0.1.0; see https://github.com/$REPO/releases" >&2
      exit 1 ;;
    v*) v=$CUWAN_VERSION ;;
    *) v=v$CUWAN_VERSION ;;
  esac
fi

# status: the HTTP status of the last request, 000 when no server answered.
# It tells a missing file from another failure; curl's exit code does not:
# on a 404 curl -f ends with 22, or with 56 on some computers over HTTP/2,
# and it ends with 22 for every other HTTP error too.
status=000

# fetch URL FILE: download over HTTPS only, redirects included
fetch() {
  status=$(curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL -o "$2" -w '%{http_code}' "$1")
}

# what_now: why the last request failed, from status, and what to do
what_now() {
  case "$status" in
    [45][0-9][0-9]) echo "The server answered with HTTP $status. Wait a few minutes, then run the line again." ;;
    *) echo "Check the internet connection (and HTTPS_PROXY), then run the line again." ;;
  esac
}

# The newest release is looked up once, by the tag its page has, and every
# file comes from that tag; check_version then holds the signed version
# line to it, so the signed files of an older release cannot pass as the
# newest.
if [ -z "$v" ]; then
  rc=0
  page=$(curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL -o /dev/null -w '%{http_code} %{url_effective}' "https://github.com/$REPO/releases/latest") || rc=$?
  status=${page%% *}
  page=${page#* }
  # a 404 says there is no release yet, as when the address leads to the
  # release list
  if [ "$rc" -ne 0 ] && [ "$status" = 404 ]; then
    page=
  elif [ "$rc" -ne 0 ]; then
    echo "Could not look up the newest cuwan release. $(what_now)" >&2
    exit 1
  fi
  case "$page" in
    */releases/tag/*) ;;
    *)
      echo "There is no cuwan release for $os/$arch to download yet. See https://github.com/$REPO/releases" >&2
      echo "$source_hint" >&2
      exit 1 ;;
  esac
  v=${page##*/releases/tag/}
  # the release workflow publishes vX.Y.Z tags only
  case "$v" in
    *[!v0-9.]* | v*v* | *..* | *.) v_ok= ;;
    v[0-9]*.[0-9]*.[0-9]*) v_ok=yes ;;
    *) v_ok= ;;
  esac
  if [ -z "$v_ok" ]; then
    echo "The newest cuwan release has the tag $v, which is not a cuwan version; nothing was installed. See https://github.com/$REPO/releases" >&2
    exit 1
  fi
fi
base="https://github.com/$REPO/releases/download/$v"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/cuwan-install.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
prev=$(command -v cuwan 2>/dev/null || true)

# get URL FILE: download, or say in words why not
get() {
  if fetch "$1" "$2"; then return 0; fi
  if [ "$status" = 404 ]; then
    echo "There is no cuwan $v for $os/$arch. See https://github.com/$REPO/releases" >&2
  else
    echo "Could not download cuwan. $(what_now)" >&2
  fi
  exit 1
}

# sha256_of FILE: the sha256 of FILE, in hex (one of the two tools is
# here: checked at the start)
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# checked_by PROGRAM KEY SIGNATURE: PROGRAM finds that SIGNATURE (base64) is
# the signature of checksums.txt by KEY (base64)
checked_by() {
  case "$1" in
    openssl)
      # the key as OpenSSL reads it: the 12 bytes that say "Ed25519 public
      # key" (MCowBQYDK2VwAyEA in base64), then the key
      printf '%s\n' '-----BEGIN PUBLIC KEY-----' "MCowBQYDK2VwAyEA$2" '-----END PUBLIC KEY-----' >"$tmp/key"
      printf '%s' "$3" | openssl base64 -d -A >"$tmp/sig" 2>/dev/null || return 1
      openssl pkeyutl -verify -pubin -inkey "$tmp/key" -rawin -in "$tmp/checksums.txt" -sigfile "$tmp/sig" >/dev/null 2>&1
      ;;
    perl) perl -e "$ed25519_pl" "$2" "$3" "$tmp/checksums.txt" >/dev/null 2>&1 ;;
  esac
}

# can_check PROGRAM: PROGRAM is here and can check an Ed25519 signature
# (the openssl of macOS is LibreSSL, which cannot; OpenSSL 3 can)
can_check() {
  command -v "$1" >/dev/null 2>&1 || return 1
  case "$1" in
    openssl) openssl pkeyutl -help 2>&1 | grep -q -e -rawin ;;
    perl) perl -MMath::BigInt -MDigest::SHA -MMIME::Base64 -e 1 >/dev/null 2>&1 ;;
  esac
}

# Ed25519 (RFC 8032) in perl, for a computer without OpenSSL 3: ends with 0
# when the signature (base64) of the file is by the key (base64).
# shellcheck disable=SC2016 # perl's variables, not the shell's
ed25519_pl='
use strict; use warnings;
use Math::BigInt; use Digest::SHA qw(sha512); use MIME::Base64;
my ($key, $sig) = map { decode_base64($_) } @ARGV[0, 1];
exit 1 unless length($key) == 32 && length($sig) == 64;
open(my $fh, "<:raw", $ARGV[2]) or exit 1;
my $msg = do { local $/; <$fh> };
my $two255 = Math::BigInt->new(2)->bpow(255);
my $p = $two255 - 19;
my $L = Math::BigInt->new(2)->bpow(252) + Math::BigInt->new("27742317777372353535851937790883648493");
my $d = (Math::BigInt->new(-121665) * Math::BigInt->new(121666)->bmodinv($p)) % $p;
my $sqrtm1 = Math::BigInt->new(2)->bmodpow(($p - 1) / 4, $p);
# a number from its bytes, lowest first
sub num { Math::BigInt->new("0x" . unpack("H*", scalar reverse $_[0])) }
# the point with this y whose x is odd (sign 1) or even (sign 0), if any
sub point {
  my ($y, $sign) = @_;
  return if $y >= $p;
  my $xx = (($y * $y - 1) * (($d * $y * $y + 1) % $p)->bmodinv($p)) % $p;
  my $x = $xx->copy->bmodpow(($p + 3) / 8, $p);
  $x = ($x * $sqrtm1) % $p if ($x * $x - $xx) % $p != 0;
  return if ($x * $x - $xx) % $p != 0;
  return if $x == 0 && $sign == 1;
  $x = $p - $x if $x % 2 != $sign;
  return [$x, $y, Math::BigInt->new(1), ($x * $y) % $p];
}
sub add {
  my ($P, $Q) = @_;
  my $A = (($P->[1] - $P->[0]) * ($Q->[1] - $Q->[0])) % $p;
  my $B = (($P->[1] + $P->[0]) * ($Q->[1] + $Q->[0])) % $p;
  my $C = (2 * $P->[3] * $Q->[3] * $d) % $p;
  my $D = (2 * $P->[2] * $Q->[2]) % $p;
  my ($E, $F, $G, $H) = ($B - $A, $D - $C, $D + $C, $B + $A);
  return [($E * $F) % $p, ($G * $H) % $p, ($F * $G) % $p, ($E * $H) % $p];
}
sub mul {
  my ($n, $P) = @_;
  my $Q = [Math::BigInt->new(0), Math::BigInt->new(1), Math::BigInt->new(1), Math::BigInt->new(0)];
  for my $bit (split //, substr($n->as_bin, 2)) {
    $Q = add($Q, $Q);
    $Q = add($Q, $P) if $bit;
  }
  return $Q;
}
sub bytes {
  my $P = shift;
  my $zi = $P->[2]->copy->bmodinv($p);
  my ($x, $y) = (($P->[0] * $zi) % $p, ($P->[1] * $zi) % $p);
  $y = $y + $two255 if $x % 2 == 1;
  my $h = substr($y->as_hex, 2);
  return scalar reverse pack("H*", ("0" x (64 - length $h)) . $h);
}
my $base = point((4 * Math::BigInt->new(5)->bmodinv($p)) % $p, 0);
my $ky = num($key);
my $A = point($ky % $two255, $ky >= $two255 ? 1 : 0) or exit 1;
my $s = num(substr($sig, 32));
exit 1 if $s >= $L;
my $h = num(sha512(substr($sig, 0, 32) . $key . $msg)) % $L;
my $negA = [($p - $A->[0]) % $p, $A->[1], $A->[2], ($p - $A->[3]) % $p];
exit(bytes(add(mul($s, $base), mul($h, $negA))) eq substr($sig, 0, 32) ? 0 : 1);
'

refused="nothing was installed. Do not install it another way: someone may have replaced the release's files.
Run the line again; if it happens again, report it privately at https://github.com/$REPO/security"

# check_signature: stop unless checksums.txt is signed with one of keys
check_signature() {
  rc=0
  fetch "$base/checksums.txt.sig" "$tmp/checksums.txt.sig" 2>/dev/null || rc=$?
  if [ "$rc" -ne 0 ] && [ "$status" = 404 ]; then
    echo "This release has no signature (checksums.txt.sig), so the installer cannot tell it comes from the cuwan project; $refused" >&2
    exit 1
  elif [ "$rc" -ne 0 ]; then
    echo "Could not download the release's signature (checksums.txt.sig), so nothing was installed. $(what_now)" >&2
    exit 1
  fi
  # a signature is 64 bytes: 88 characters of base64, one signature a line
  sigs=$(tr -d '\r' <"$tmp/checksums.txt.sig" | head -n 8 | grep -E '^[A-Za-z0-9+/]{86}==$' || true)
  if [ -z "$sigs" ]; then
    echo "This release has no signature (its checksums.txt.sig holds none), so the installer cannot tell it comes from the cuwan project; $refused" >&2
    exit 1
  fi
  able=
  for program in openssl perl; do
    can_check "$program" || continue
    able=yes
    for key in $keys; do
      for sig in $sigs; do
        if checked_by "$program" "$key" "$sig"; then return 0; fi
      done
    done
  done
  if [ -z "$able" ]; then
    echo "The installer checks that a release is signed by the cuwan project, and needs OpenSSL 3 or perl (with Math::BigInt) for that. This computer has neither, so nothing was installed." >&2
    echo "Install one (the package is named openssl or perl), then run the line again." >&2
    exit 1
  fi
  echo "This release is not signed with the cuwan project's key; $refused" >&2
  exit 1
}

# check_version: stop unless the signed checksums.txt is the release of
# tag v: its first line names that version. Without this the signed files
# of an older release, put under a newer tag, would install.
check_version() {
  # shellcheck disable=SC2046 # the line's words, one argument each
  set -- $(head -n 1 "$tmp/checksums.txt" | tr -d '\r')
  if [ $# -ne 3 ] || [ "$1" != cuwan-release ]; then
    echo "This release does not name its version, though every signed release does; $refused" >&2
    exit 1
  fi
  if [ "$2" != "$v" ]; then
    echo "The release under $v holds cuwan $2; $refused" >&2
    exit 1
  fi
  echo "Installing cuwan $2 (released $3)"
}

echo "Downloading $file ..."
get "$base/$file" "$tmp/$file"
get "$base/checksums.txt" "$tmp/checksums.txt"

echo "Verifying signature ..."
check_signature
check_version

echo "Verifying checksum ..."
expected=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/checksums.txt")
actual=$(sha256_of "$tmp/$file")
if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
  echo "The download does not match checksums.txt of its release; nothing was installed." >&2
  echo "Run the line again; if it happens again, report it at https://github.com/$REPO/issues" >&2
  exit 1
fi

tar --no-same-owner -xzf "$tmp/$file" -C "$tmp"

new="$dir/.cuwan.new.$$"
trap 'rm -rf "$tmp"; rm -f "$new"' EXIT
cp "$tmp/cuwan" "$new"
chmod 755 "$new"
mv -f "$new" "$dir/cuwan"

echo "Installed: $dir/cuwan"
case ":$PATH:" in
  *":$dir:"*) ;;
  *)
    case "${SHELL:-}" in
      */zsh) rc="$HOME/.zshrc" ;;
      */bash) if [ "$os" = darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
      *) rc="your shell's startup file" ;;
    esac
    echo
    echo "Your terminal does not look in $dir yet. Run this line now,"
    echo "and add it to $rc so it stays:"
    echo
    echo "  export PATH=\"$dir:\$PATH\""
    ;;
esac
hash -r 2>/dev/null || true
now=$(command -v cuwan 2>/dev/null || true)
if [ -n "$now" ] && [ "$now" != "$dir/cuwan" ]; then
  echo
  echo "Note: your terminal runs another cuwan first: $now"
  echo "Remove that one, or install into its folder:"
  echo "  curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | CUWAN_INSTALL_DIR=${now%/*} sh"
fi
echo
if [ -n "$prev" ]; then
  echo "Updated. Try: cuwan version"
else
  echo "Next:"
  echo "  cuwan doctor"
  echo "  cuwan guide"
fi
echo "Help: cuwan --help, or https://github.com/$REPO"
