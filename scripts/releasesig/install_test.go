//go:build !windows

package main

// These tests run install.sh itself, with a stand-in curl that serves a
// release from a folder, and with only the checking program under test on
// PATH. Nothing reaches the network.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readScript(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// withKey is install.sh trusting pub.
func withKey(t *testing.T, pub string) string {
	t.Helper()
	s := readScript(t)
	if !keysLine.MatchString(s) {
		t.Fatal(`install.sh has no KEYS="..." line`)
	}
	return keysLine.ReplaceAllLiteralString(s, `KEYS="`+pub+`"`)
}

// the programs install.sh may use, besides the one that checks a signature
var installTools = []string{"sh", "tar", "gzip", "uname", "tr", "grep", "cut", "awk", "sed", "head", "wc", "cat",
	"mktemp", "rm", "cp", "mv", "chmod", "mkdir", "sha256sum", "shasum", "env", "basename", "dirname"}

// checkers are the programs install.sh can check a signature with.
var checkers = []string{"openssl", "perl"}

// canCheck: this computer's copy of the program can check an Ed25519
// signature (macOS's own openssl, LibreSSL, cannot).
func canCheck(checker string) bool {
	p, err := exec.LookPath(checker)
	if err != nil {
		return false
	}
	if checker == "openssl" {
		out, _ := exec.Command(p, "pkeyutl", "-help").CombinedOutput()
		return bytes.Contains(out, []byte("-rawin"))
	}
	return exec.Command(p, "-MMath::BigInt", "-MDigest::SHA", "-MMIME::Base64", "-e", "1").Run() == nil
}

// noChecker skips a test on a computer that cannot check a signature; in
// CI, where one always can, a green run must mean the check ran.
func noChecker(t *testing.T) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatal("neither OpenSSL 3 nor perl with Math::BigInt is here: the signature check was not tested")
	}
	t.Skip("neither OpenSSL 3 nor perl with Math::BigInt is on this computer")
}

type release struct {
	archive []byte // nil = the release has no archive for this computer
	sums    string // "" = the release has no checksums.txt
	sig     string // "" = the release has no checksums.txt.sig
}

func archiveFile() string { return "cuwan_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz" }

// tarball is a release archive whose cuwan is a script that prints mark.
func tarball(t *testing.T, mark string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho " + mark + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: "cuwan", Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// newRelease is release tag for this computer whose cuwan is a script that
// prints mark.
func newRelease(t *testing.T, tag, mark string) release {
	t.Helper()
	archive := tarball(t, mark)
	sum := sha256.Sum256(archive)
	return release{archive: archive, sums: versionLine(tag, "2026-12-21") + hex.EncodeToString(sum[:]) + "  " + archiveFile() + "\n"}
}

func signed(t *testing.T, priv string, rel release) release {
	t.Helper()
	line, err := signLine(priv, []byte(rel.sums))
	if err != nil {
		t.Fatal(err)
	}
	rel.sig = line
	return rel
}

type result struct {
	out       string // what the script printed
	ok        bool   // the script ended with 0
	installed string // the file it installed ("" = nothing)
	downloads int    // how often it called curl
}

// runInstall runs script against rel with only checker (and the plain
// tools) on PATH.
func runInstall(t *testing.T, script string, rel release, checker string, env ...string) result {
	t.Helper()
	dir := t.TempDir()
	served, bin, dest := filepath.Join(dir, "release"), filepath.Join(dir, "bin"), filepath.Join(dir, "dest")
	for _, d := range []string{served, bin, dest} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	if rel.archive != nil {
		write(filepath.Join(served, archiveFile()), string(rel.archive), 0o644)
	}
	if rel.sums != "" {
		write(filepath.Join(served, "checksums.txt"), rel.sums, 0o644)
	}
	if rel.sig != "" {
		write(filepath.Join(served, "checksums.txt.sig"), rel.sig, 0o644)
	}
	// curl: the last word is the URL, -o names the file; a file the
	// release does not have fails as curl -f does on a 404
	log := filepath.Join(dir, "curl.log")
	write(filepath.Join(bin, "curl"), `#!/bin/sh
out=
while [ $# -gt 1 ]; do
  [ "$1" = -o ] && out=$2
  shift
done
echo "$1" >>"$CURL_LOG"
[ -n "$out" ] && [ -f "$SERVED/${1##*/}" ] || exit 22
cp "$SERVED/${1##*/}" "$out"
`, 0o755)
	for _, tool := range append(append([]string{}, installTools...), checker) {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := filepath.Join(dir, "install.sh")
	write(path, script, 0o644)
	cmd := exec.Command("/bin/sh", path)
	cmd.Env = append([]string{"PATH=" + bin, "HOME=" + dir, "SHELL=/bin/sh", "CUWAN_INSTALL_DIR=" + dest,
		"SERVED=" + served, "CURL_LOG=" + log, "TMPDIR=" + dir}, env...)
	b, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(filepath.Join(dest, "cuwan"))
	calls, _ := os.ReadFile(log)
	return result{out: string(b), ok: err == nil, installed: string(got), downloads: strings.Count(string(calls), "\n")}
}

func TestInstallScriptChecksTheSignature(t *testing.T) {
	pub, priv, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	_, other, _ := newKey()
	script := withKey(t, pub)
	ran := 0
	for _, checker := range checkers {
		if !canCheck(checker) {
			continue
		}
		ran++
		good := signed(t, priv, newRelease(t, "v0.1.0", "good"))

		// someone who can write the release's files replaces the archive
		// and checksums.txt together; they cannot sign the new one
		replaced := newRelease(t, "v0.1.0", "replaced")
		replaced.sig = good.sig

		// the signed checksums.txt is the real one, the archive is not
		swapped := good
		swapped.archive = tarball(t, "swapped")

		foreign := signed(t, other, newRelease(t, "v0.1.0", "foreign"))
		unsigned := newRelease(t, "v0.1.0", "unsigned")
		junk := newRelease(t, "v0.1.0", "junk")
		junk.sig = "hello\n"

		two := newRelease(t, "v0.1.0", "two")
		two.sig = signed(t, other, two).sig + signed(t, priv, two).sig

		crlf := signed(t, priv, newRelease(t, "v0.1.0", "crlf"))
		crlf.sig = strings.TrimSuffix(crlf.sig, "\n") + "\r\n"

		noVersion := newRelease(t, "v0.1.0", "no version")
		noVersion.sums = noVersion.sums[strings.IndexByte(noVersion.sums, '\n')+1:]
		noVersion = signed(t, priv, noVersion)

		for _, c := range []struct {
			name    string
			rel     release
			env     []string
			install bool
			say     string // what a refusal must say
		}{
			{"a signed release installs", good, nil, true, ""},
			{"a signed release asked for by version", good, []string{"CUWAN_VERSION=v0.1.0"}, true, ""},
			{"a version asked for without its v", good, []string{"CUWAN_VERSION=0.1.0"}, true, ""},
			{"one signature of two is ours", two, nil, true, ""},
			{"Windows line ends", crlf, nil, true, ""},
			{"archive and checksums.txt replaced together", replaced, nil, false, "not signed with the cuwan project's key"},
			{"an archive that does not match the signed checksums.txt", swapped, nil, false, "does not match checksums.txt"},
			{"signed by another key", foreign, nil, false, "not signed with the cuwan project's key"},
			{"no signature file", unsigned, nil, false, "has no signature"},
			{"an unsigned release asked for by version", unsigned, []string{"CUWAN_VERSION=v0.1.0"}, false, "has no signature"},
			{"a signature file without a signature", junk, nil, false, "has no signature"},
			{"a signed release under another version", good, []string{"CUWAN_VERSION=v0.2.0"}, false, "holds cuwan v0.1.0"},
			{"a signed release that names no version", noVersion, nil, false, "does not name its version"},
		} {
			t.Run(checker+"/"+c.name, func(t *testing.T) {
				r := runInstall(t, script, c.rel, checker, c.env...)
				if c.install {
					if !r.ok || !strings.Contains(r.installed, "echo") {
						t.Fatalf("not installed (ok=%v):\n%s", r.ok, r.out)
					}
					return
				}
				if r.ok || r.installed != "" {
					t.Fatalf("installed %q (ok=%v), want a refusal:\n%s", r.installed, r.ok, r.out)
				}
				if !strings.Contains(r.out, c.say) || !strings.Contains(r.out, "nothing was installed") {
					t.Errorf("the refusal does not say %q and \"nothing was installed\":\n%s", c.say, r.out)
				}
			})
		}
	}
	if ran == 0 {
		noChecker(t)
	}
}

// While the KEYS line holds no public key (as it does until the maintainer
// puts the release key there), install.sh downloads nothing, installs
// nothing, says why, and says how to build cuwan from source.
func TestInstallScriptWithoutAReleaseKey(t *testing.T) {
	_, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	for _, keys := range []string{"", "RELEASE-PUBLIC-KEY", "  "} {
		r := runInstall(t, withKey(t, keys), rel, "perl")
		if r.ok || r.installed != "" {
			t.Fatalf("KEYS=%q: installed without a release key:\n%s", keys, r.out)
		}
		if r.downloads != 0 {
			t.Errorf("KEYS=%q: called curl %d times before it refused", keys, r.downloads)
		}
		for _, say := range []string{"holds no release key yet", "nothing was installed", "make build"} {
			if !strings.Contains(r.out, say) {
				t.Errorf("KEYS=%q: the refusal does not say %q:\n%s", keys, say, r.out)
			}
		}
	}
}

// Between the merge of the release key and the first release, there is
// nothing to download: install.sh says so and points to the source.
func TestInstallScriptBeforeTheFirstRelease(t *testing.T) {
	pub, _, _ := newKey()
	r := runInstall(t, withKey(t, pub), release{}, "perl")
	if r.ok || r.installed != "" {
		t.Fatalf("ended well with no release:\n%s", r.out)
	}
	for _, say := range []string{"no cuwan release for", "make build"} {
		if !strings.Contains(r.out, say) {
			t.Errorf("the message does not say %q:\n%s", say, r.out)
		}
	}
	r = runInstall(t, withKey(t, pub), release{}, "perl", "CUWAN_VERSION=v0.9.0")
	if r.ok || !strings.Contains(r.out, "There is no cuwan v0.9.0") {
		t.Errorf("a version that does not exist: want it named (ok=%v):\n%s", r.ok, r.out)
	}
}

// A computer with no program to check a signature installs nothing.
func TestInstallScriptWithoutAChecker(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	r := runInstall(t, withKey(t, pub), rel, "no-such-program")
	if r.ok || r.installed != "" {
		t.Fatalf("installed without checking the signature:\n%s", r.out)
	}
	if !strings.Contains(r.out, "OpenSSL") || !strings.Contains(r.out, "perl") || !strings.Contains(r.out, "nothing was installed") {
		t.Errorf("the refusal does not name OpenSSL and perl:\n%s", r.out)
	}
}

// A version that is not a version word stops before any download.
func TestInstallScriptRefusesAStrangeVersion(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	for _, v := range []string{"../v0.1.0", "v0.1.0/x", "-v1", "v1 2"} {
		r := runInstall(t, withKey(t, pub), rel, "perl", "CUWAN_VERSION="+v)
		if r.ok || r.installed != "" || r.downloads != 0 || !strings.Contains(r.out, "is not a cuwan version") {
			t.Errorf("CUWAN_VERSION=%q: want a refusal before any download (ok=%v, %d downloads):\n%s", v, r.ok, r.downloads, r.out)
		}
	}
}
