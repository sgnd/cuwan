#!/bin/sh
# Writes the Homebrew formula of one cuwan release to stdout, from the
# release's checksums.txt. The release workflow runs it on every tag that is
# the highest version and pushes the result to sgnd/homebrew-tap
# (Formula/cuwan.rb).
# Usage: scripts/homebrew-formula.sh vX.Y.Z dist/checksums.txt
set -eu

tag=$1
sums=$2
# the tag goes into URLs and Ruby strings: nothing but vX.Y.Z
printf '%s\n' "$tag" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+' || {
  echo "homebrew-formula: $tag is not vX.Y.Z" >&2
  exit 2
}

# sha prints the SHA-256 of one archive, as checksums.txt names it.
sha() {
  s=$(awk -v f="$1" '$2 == f { print $1 }' "$sums")
  if printf '%s\n' "$s" | grep -Eqx '[0-9a-f]{64}'; then
    echo "$s"
    return
  fi
  echo "homebrew-formula: $sums has no SHA-256 for $1" >&2
  exit 1
}

base="https://github.com/sgnd/cuwan/releases/download/$tag"
darwin_arm64=$(sha cuwan_darwin_arm64.tar.gz)
darwin_amd64=$(sha cuwan_darwin_amd64.tar.gz)
linux_arm64=$(sha cuwan_linux_arm64.tar.gz)
linux_amd64=$(sha cuwan_linux_amd64.tar.gz)

cat <<EOF
# Written by the release workflow of sgnd/cuwan (scripts/homebrew-formula.sh)
# from the signed checksums.txt of $tag. Do not edit by hand.
class Cuwan < Formula
  desc "Local command-line tool for grid trading bots on crypto exchanges"
  homepage "https://github.com/sgnd/cuwan"
  license "AGPL-3.0-only"

  on_macos do
    on_arm do
      url "$base/cuwan_darwin_arm64.tar.gz"
      sha256 "$darwin_arm64"
    end
    on_intel do
      url "$base/cuwan_darwin_amd64.tar.gz"
      sha256 "$darwin_amd64"
    end
  end

  on_linux do
    on_arm do
      url "$base/cuwan_linux_arm64.tar.gz"
      sha256 "$linux_arm64"
    end
    on_intel do
      url "$base/cuwan_linux_amd64.tar.gz"
      sha256 "$linux_amd64"
    end
  end

  def install
    bin.install "cuwan"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/cuwan version")
  end
end
EOF
