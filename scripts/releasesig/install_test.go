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
	"encoding/base64"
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
	tag     string // the tag it is published under; "" = there is no release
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

// newRelease is release tag for this computer, published under that tag,
// whose cuwan is a script that prints mark.
func newRelease(t *testing.T, tag, mark string) release {
	t.Helper()
	archive := tarball(t, mark)
	sum := sha256.Sum256(archive)
	return release{tag: tag, archive: archive, sums: versionLine(tag, "2026-12-21") + hex.EncodeToString(sum[:]) + "  " + archiveFile() + "\n"}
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
	out       string   // what the script printed
	ok        bool     // the script ended with 0
	installed string   // the file it installed ("" = nothing)
	downloads int      // how often it called curl
	urls      []string // the addresses it gave curl, in order
}

// runInstall runs script against rel, the newest release, with only
// checker (and the plain tools) on PATH.
func runInstall(t *testing.T, script string, rel release, checker string, env ...string) result {
	t.Helper()
	return runInstallWith(t, script, rel, append(append([]string{}, installTools...), checker), env...)
}

// runInstallWith runs script against rel, the newest release, with only
// tools on PATH.
func runInstallWith(t *testing.T, script string, rel release, tools []string, env ...string) result {
	t.Helper()
	dir := t.TempDir()
	root, bin, dest := filepath.Join(dir, "releases"), filepath.Join(dir, "bin"), filepath.Join(dir, "dest")
	for _, d := range []string{root, bin, dest} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	served := filepath.Join(root, rel.tag)
	if rel.tag != "" {
		if err := os.Mkdir(served, 0o755); err != nil {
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
	// curl, as GitHub answers: the last word is the URL, -o names the file.
	// The newest release's address leads to the page of its tag (LATEST),
	// or to the release list when there is none, or answers 404 when
	// LATEST_404 is set; a file comes from its tag's folder, and one the
	// release does not have answers 404. On a 404 curl -f ends with 22, or
	// with EXIT_404. An address that ends with FAIL_URL answers FAIL_STATUS
	// and curl ends with FAIL_EXIT.
	log := filepath.Join(dir, "curl.log")
	write(filepath.Join(bin, "curl"), `#!/bin/sh
out=
format=
while [ $# -gt 1 ]; do
  case "$1" in
    -o) out=$2 ;;
    -w) format=$2 ;;
  esac
  shift
done
url=$1
echo "$url" >>"$CURL_LOG"
# answer STATUS EXIT: print what -w asks for, also on a failure, and end
answer() {
  [ -z "$format" ] || printf '%s\n' "$format" | sed -e "s|%{http_code}|$1|" -e "s|%{url_effective}|$url|"
  exit "$2"
}
case "$url" in *"${FAIL_URL:-no such address}") answer "$FAIL_STATUS" "$FAIL_EXIT" ;; esac
case "$url" in
  */releases/latest)
    [ -z "$LATEST_404" ] || answer 404 "${EXIT_404:-22}"
    url=https://github.com/sgnd/cuwan/releases${LATEST:+/tag/$LATEST}
    answer 200 0 ;;
  */releases/latest/download/*) file=$RELEASES/$LATEST/${url##*/} ;;
  */releases/download/*) file=$RELEASES/${url#*/releases/download/} ;;
  *) answer 404 "${EXIT_404:-22}" ;;
esac
[ -n "$out" ] && [ -f "$file" ] || answer 404 "${EXIT_404:-22}"
cp "$file" "$out"
answer 200 0
`, 0o755)
	for _, tool := range tools {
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
		"RELEASES=" + root, "LATEST=" + rel.tag, "CURL_LOG=" + log, "TMPDIR=" + dir}, env...)
	b, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(filepath.Join(dest, "cuwan"))
	calls, _ := os.ReadFile(log)
	urls := strings.Fields(string(calls))
	return result{out: string(b), ok: err == nil, installed: string(got), downloads: len(urls), urls: urls}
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

		// three words with the version in its place, but not the word
		// that starts a cuwan version line
		otherWord := newRelease(t, "v0.1.0", "other word")
		otherWord.sums = "other-release" + strings.TrimPrefix(otherWord.sums, versionWord)
		otherWord = signed(t, priv, otherWord)

		// the signed files of v0.1.0, published again under a newer tag
		older := good
		older.tag = "v0.2.0"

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
			{"a signed release under another version", older, []string{"CUWAN_VERSION=v0.2.0"}, false, "holds cuwan v0.1.0"},
			{"an older signed release as the newest", older, nil, false, "holds cuwan v0.1.0"},
			{"a signed release that names no version", noVersion, nil, false, "does not name its version"},
			{"a version line with another first word", otherWord, nil, false, "does not name its version"},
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
// nothing to download: install.sh says so and points to the source, both
// when the newest release's address leads to the release list and when it
// answers 404.
func TestInstallScriptBeforeTheFirstRelease(t *testing.T) {
	pub, _, _ := newKey()
	for _, env := range [][]string{nil, {"LATEST_404=1"}} {
		r := runInstall(t, withKey(t, pub), release{}, "perl", env...)
		if r.ok || r.installed != "" || r.downloads != 1 {
			t.Fatalf("%v: want a stop after one request (ok=%v, %d requests):\n%s", env, r.ok, r.downloads, r.out)
		}
		for _, say := range []string{"no cuwan release for", "make build"} {
			if !strings.Contains(r.out, say) {
				t.Errorf("%v: the message does not say %q:\n%s", env, say, r.out)
			}
		}
		if strings.Contains(r.out, "internet connection") {
			t.Errorf("%v: the message blames the connection:\n%s", env, r.out)
		}
	}
	r := runInstall(t, withKey(t, pub), release{}, "perl", "CUWAN_VERSION=v0.9.0")
	if r.ok || !strings.Contains(r.out, "There is no cuwan v0.9.0") {
		t.Errorf("a version that does not exist: want it named (ok=%v):\n%s", r.ok, r.out)
	}
}

// A failed request is named for what it was: a file that is not there (a
// 404, on which curl -f ends with 22, or with 56 on some computers over
// HTTP/2), another answer of the server, or no answer. Nothing is installed.
func TestInstallScriptNamesWhyARequestFailed(t *testing.T) {
	const missing, offline = "There is no cuwan v0.1.0", "Check the internet connection"
	pub, priv, _ := newKey()
	script := withKey(t, pub)
	full := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	noArchive, noSig := full, full
	noArchive.archive = nil
	noSig.sig = ""
	fail := func(url, status, exit string) []string {
		return []string{"FAIL_URL=" + url, "FAIL_STATUS=" + status, "FAIL_EXIT=" + exit}
	}
	for _, c := range []struct {
		name string
		rel  release
		env  []string
		say  string
		not  []string
	}{
		{"no such version, curl ends with 22", noArchive, []string{"CUWAN_VERSION=v0.1.0"}, missing, []string{offline, "HTTP 404"}},
		{"no such version, curl ends with 56", noArchive, []string{"CUWAN_VERSION=v0.1.0", "EXIT_404=56"}, missing, []string{offline, "HTTP 404"}},
		{"no release yet, curl ends with 56", release{}, []string{"LATEST_404=1", "EXIT_404=56"}, "There is no cuwan release for", []string{offline, "HTTP 404"}},
		{"no signature, curl ends with 56", noSig, []string{"EXIT_404=56"}, "has no signature", []string{offline, "HTTP 404"}},
		{"the newest release answers 503", full, fail("/releases/latest", "503", "22"), "HTTP 503", []string{offline, "There is no cuwan"}},
		{"the archive answers 503", full, fail(".tar.gz", "503", "22"), "HTTP 503", []string{offline, "There is no cuwan"}},
		{"the archive answers 429, curl ends with 56", full, fail(".tar.gz", "429", "56"), "HTTP 429", []string{offline, "There is no cuwan"}},
		{"the signature answers 503", full, fail(".sig", "503", "22"), "HTTP 503", []string{offline, "has no signature"}},
		{"the newest release: no answer", full, fail("/releases/latest", "000", "6"), offline, []string{"HTTP 000", "There is no cuwan"}},
		{"the archive: no answer", full, fail(".tar.gz", "000", "6"), offline, []string{"HTTP 000", "There is no cuwan"}},
		{"the archive: cut off after a 200", full, fail(".tar.gz", "200", "56"), offline, []string{"HTTP 200", "There is no cuwan"}},
		{"the signature: no answer", full, fail(".sig", "000", "6"), offline, []string{"HTTP 000", "has no signature"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runInstall(t, script, c.rel, "perl", c.env...)
			if r.ok || r.installed != "" {
				t.Fatalf("installed %q (ok=%v), want a stop:\n%s", r.installed, r.ok, r.out)
			}
			if !strings.Contains(r.out, c.say) {
				t.Errorf("the message does not say %q:\n%s", c.say, r.out)
			}
			for _, not := range c.not {
				if strings.Contains(r.out, not) {
					t.Errorf("the message says %q:\n%s", not, r.out)
				}
			}
		})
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

// firstChecker is a program on this computer that can check a signature,
// or "" when there is none.
func firstChecker() string {
	for _, c := range checkers {
		if canCheck(c) {
			return c
		}
	}
	return ""
}

// A plain install asks once which tag is the newest release, then takes
// the archive, checksums.txt and its signature all from that tag.
func TestInstallScriptResolvesTheNewestReleaseOnce(t *testing.T) {
	checker := firstChecker()
	if checker == "" {
		noChecker(t)
	}
	pub, priv, _ := newKey()
	r := runInstall(t, withKey(t, pub), signed(t, priv, newRelease(t, "v0.1.0", "good")), checker)
	if !r.ok || !strings.Contains(r.out, "Installing cuwan v0.1.0") {
		t.Fatalf("not installed (ok=%v):\n%s", r.ok, r.out)
	}
	if len(r.urls) != 4 || r.urls[0] != "https://github.com/sgnd/cuwan/releases/latest" {
		t.Fatalf("want the newest release's address once, then three files: %q", r.urls)
	}
	for _, u := range r.urls[1:] {
		if !strings.HasPrefix(u, "https://github.com/sgnd/cuwan/releases/download/v0.1.0/") {
			t.Errorf("%s is not a file of the tag v0.1.0", u)
		}
	}
}

// The newest release's address must lead to a tag of the form vX.Y.Z, the
// only form the release workflow publishes; anything else stops before
// any file is downloaded.
func TestInstallScriptRefusesAStrangeNewestTag(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	for _, tag := range []string{"v0.1", "0.1.0", "v0.1.0-rc1", "v0.1.0/x", "v0..1.0", "latest"} {
		r := runInstall(t, withKey(t, pub), rel, "perl", "LATEST="+tag)
		if r.ok || r.installed != "" || r.downloads != 1 || !strings.Contains(r.out, "is not a cuwan version") || !strings.Contains(r.out, "nothing was installed") {
			t.Errorf("newest tag %q: want a refusal after one request (ok=%v, %d requests):\n%s", tag, r.ok, r.downloads, r.out)
		}
	}
}

// Without sha256sum or shasum the download cannot be checked against
// checksums.txt: the installer says so before it downloads anything.
func TestInstallScriptWithoutASha256Tool(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.1.0", "good"))
	var tools []string
	for _, tool := range installTools {
		if tool != "sha256sum" && tool != "shasum" {
			tools = append(tools, tool)
		}
	}
	r := runInstallWith(t, withKey(t, pub), rel, append(tools, "perl"))
	if r.ok || r.installed != "" || r.downloads != 0 {
		t.Fatalf("want a refusal before any download (ok=%v, %d requests):\n%s", r.ok, r.downloads, r.out)
	}
	for _, say := range []string{"sha256sum or shasum", "nothing was installed"} {
		if !strings.Contains(r.out, say) {
			t.Errorf("the refusal does not say %q:\n%s", say, r.out)
		}
	}
}

// The perl check of install.sh takes a key of 32 bytes and a signature of
// 64 bytes only. A good signature with a zero byte added would verify
// without that check: perl reads the extra byte as the top of s.
func TestInstallScriptPerlCheckTakesExactLengths(t *testing.T) {
	if !canCheck("perl") {
		noChecker(t)
	}
	s := readScript(t)
	start := strings.Index(s, "ed25519_pl='\n")
	end := strings.Index(s, "\n'\n")
	if start < 0 || end < start {
		t.Fatal("install.sh has no ed25519_pl='...' program")
	}
	program := s[start+len("ed25519_pl='\n") : end]
	pub, priv, _ := newKey()
	msg := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(msg, []byte("cuwan-release v0.1.0 2026-12-21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(msg)
	line, err := signLine(priv, b)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := base64.StdEncoding.DecodeString(pub)
	sig, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	b64 := base64.StdEncoding.EncodeToString
	for _, c := range []struct {
		name     string
		key, sig []byte
		ok       bool
	}{
		{"a good signature", key, sig, true},
		{"a signature with a zero byte added", key, append(append([]byte{}, sig...), 0), false},
		{"a signature one byte short", key, sig[:63], false},
		{"a key with a zero byte added", append(append([]byte{}, key...), 0), sig, false},
		{"a key one byte short", key[:31], sig, false},
	} {
		err := exec.Command("perl", "-e", program, b64(c.key), b64(c.sig), msg).Run()
		if (err == nil) != c.ok {
			t.Errorf("%s: verified %v, want %v", c.name, err == nil, c.ok)
		}
	}
}
