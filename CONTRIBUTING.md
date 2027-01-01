# Contributing

Thank you for helping. Please write issues, pull requests and docs in English.

Cuwan is open source under the [AGPL-3.0](LICENSE), and is also sold under a
[commercial license](COMMERCIAL_LICENSE.md). Before your first pull request
is merged, please sign the [Contributor License Agreement](CLA.md): the
person who opens the pull request signs in its description, every other
commit author in a comment on it, and a check looks for it. You
keep the copyright of what you wrote.

Cuwan is a local-first command line for CEX/DEX grid bots. It follows the
same architecture ideas as [Komando](https://github.com/sgnd/komando): one
static binary, a sealed local store, secrets out of sight, safe by default,
for people and AI agents.

## Report a bug or suggest a feature

Open an issue on [github.com/sgnd/cuwan](https://github.com/sgnd/cuwan).
For a security problem, see [SECURITY.md](SECURITY.md) instead.

## Build and test

You need [Go](https://go.dev/dl/) (the version in [`go.mod`](go.mod) or newer),
`make` and `git`.

```bash
make build    # compile ./bin/cuwan
make test     # unit tests
make race     # the same with the race detector
```

`make help` lists everything.

The end-to-end tests in `internal/e2e` run the built binary through each
workflow against a stub exchange inside the test, on Linux. CI runs them on
every pull request. The golden files in `internal/e2e/testdata/golden` hold
the expected output; rewrite them when a change to the output is meant:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-X github.com/sgnd/cuwan/internal/cli.Version=e2e" -o bin/cuwan ./cmd/cuwan
CUWAN_E2E_BIN=$PWD/bin/cuwan go test ./internal/e2e -update
```

## Before you add something

- It fits local trading / grid work, or the shared foundation (store, secrets, output).
- It works as a command for a person and for an AI agent: no prompt an agent can meet.
- Prefer no new dependency; if needed, keep it small and permissively licensed (MIT/BSD/Apache). Pure Go (`CGO_ENABLED=0`).
- Code adapted from an outside project, and a new dependency, gets its entry in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) in the same pull request.

## Merging outside pull requests

For maintainers. When a co-author signs by a comment, re-run the CLA check
on the pull request: it runs on pull request events, not on comments.
GitHub maps a commit to a login by its email, which it does not verify; the
person who opened the pull request must still sign, so nothing unsigned is
merged.

Squash-merge a pull request from outside, and add one trailer per signer to
the merge commit, so git keeps the CLA record:

```
CLA-Signed-By: <login> (#<number>, <YYYY-MM-DD>)
```

Never delete the `cla-signatures` branch: it holds the signatures given to
the old bot before 2026-11-23.

## Make a release

For maintainers. The [release workflow](.github/workflows/release.yml)
runs on a tag `vX.Y.Z` that points at a commit on `main`. It runs every
check of CI again, builds the archives for macOS and Linux (amd64 and
arm64), signs `checksums.txt`, stores build provenance and publishes the
release with the tag as its title. On the highest version it then writes
the Homebrew formula (see "The Homebrew formula"). It stops before it
publishes anything when a check fails, the tag is not on `main`,
`CHANGELOG.md` has no section for the tag, or the signing key is missing
(see "The release signing key").

1. In a pull request, rename `## Unreleased` in `CHANGELOG.md` to
   `## vX.Y.Z - YYYY-MM-DD`; the release notes are that section. Merge it.
2. Wait until CI on `main` is green for that merge commit.
3. Tag that commit (its full SHA in place of `COMMIT`) and push the tag:

   ```bash
   git fetch origin && git tag -a vX.Y.Z -m vX.Y.Z COMMIT
   git push origin vX.Y.Z
   ```
4. When the workflow is green, check the release as
   [SECURITY.md](SECURITY.md#check-a-release) says, and install it with the
   line in the README.

## The Homebrew formula

For maintainers. `brew install sgnd/tap/cuwan` reads `Formula/cuwan.rb` in
[sgnd/homebrew-tap](https://github.com/sgnd/homebrew-tap). The
[release workflow](.github/workflows/release.yml) writes that file on
every tag that is the highest version, with
[`scripts/homebrew-formula.sh`](scripts/homebrew-formula.sh) and the
`checksums.txt` it has just signed. Before it pushes, it runs
[`scripts/homebrew-tap-check.sh`](scripts/homebrew-tap-check.sh), the
same commands as the tap's own Formulae check (valid Ruby, only release
archives of `sgnd/cuwan`, one SHA-256 per url); a formula that fails is
not pushed. When the tap's check changes, change that script with it.

The push uses a deploy key that can write to the tap only. Its private
half is the secret `HOMEBREW_TAP_DEPLOY_KEY` of the environment
`release`. Nobody edits the formula by hand. The workflow tries the clone
and the push three times, each from a fresh clone; when all three fail,
the release is out but the formula is not. Then, in a clone of
sgnd/homebrew-tap, write the formula with
`scripts/homebrew-formula.sh vX.Y.Z checksums.txt >Formula/cuwan.rb` from
that release's `checksums.txt` and open a pull request on the tap, where
its own check runs. Push release tags one at a time: two Cuwan release runs never
overlap, but GitHub keeps only one waiting run. To make a new key:
`ssh-keygen -t ed25519 -N "" -f KEY`, add `KEY.pub` as a deploy key with
write access on the tap, store `KEY` with
`gh secret set HOMEBREW_TAP_DEPLOY_KEY --repo sgnd/cuwan --env release < KEY`,
then delete both files.

## The release signing key

For maintainers. [`install.sh`](install.sh) installs a release only when
its `checksums.txt` is signed with a key whose public half is on the
`KEYS="..."` line of `install.sh`. While that line is empty, `install.sh`
installs nothing and says to build from source. The private half is the
secret `RELEASE_SIGNING_KEY` of the GitHub environment `release`, which
only `v*` tags may use; it is never a repository secret. The release
workflow signs with it and writes `checksums.txt.sig`; it stops before it
publishes anything when the secret is missing or its public key is not on
the `KEYS` line.

This was done for v1.0.0, and `KEYS` holds its key. To set it up again,
run these steps in a terminal in this repository (Go and `gh` installed,
`gh auth login` done). The private key never appears on
the screen, on a command line or in a file of the repository:

1. Make the key. The private key goes into the file you name:

   ```bash
   go run ./scripts/releasesig new ~/cuwan-release.key
   ```

   It prints the public key (44 characters ending in `=`). Put it on the
   `KEYS="..."` line of `install.sh` with a pull request, merged before the
   tag.
2. Make the environment `release`, usable only by `v*` tags:

   ```bash
   gh api -X PUT repos/sgnd/cuwan/environments/release -F 'deployment_branch_policy[protected_branches]=false' -F 'deployment_branch_policy[custom_branch_policies]=true'
   gh api -X POST repos/sgnd/cuwan/environments/release/deployment-branch-policies -f name='v*' -f type=tag
   ```

   Check it: `gh api repos/sgnd/cuwan/environments/release/deployment-branch-policies`
   lists one policy, `v*` of type `tag`.
3. Store the private key as the environment's secret, read from the file:

   ```bash
   gh secret set RELEASE_SIGNING_KEY --env release --repo sgnd/cuwan < ~/cuwan-release.key
   ```
4. Check that the key is not a repository secret too. A repository secret
   reaches every workflow run, not only the release job of a `v*` tag:

   ```bash
   gh secret list --repo sgnd/cuwan
   ```

   lists the repository's secrets: `RELEASE_SIGNING_KEY` must not be among
   them (remove it with `gh secret delete RELEASE_SIGNING_KEY --repo
   sgnd/cuwan` if it is). `gh secret list --env release --repo sgnd/cuwan`
   lists it once. Check again whenever the key is changed.
5. Keep a copy of the key file in a password manager, then delete the file.
   GitHub never shows the secret again. Without the key, no later release
   can be signed with the key that `install.sh` holds.

To change the key, make a new one, put both public keys on the `KEYS` line
(a space between them) and both private keys in the secret (one per line)
for one release, then remove the old ones.
