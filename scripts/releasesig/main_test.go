package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// installScript is the install.sh of this repository.
const installScript = "../../install.sh"

// installWith writes an install.sh into dir whose KEYS line is keys.
func installWith(t *testing.T, dir, keys string) string {
	t.Helper()
	p := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nKEYS=\""+keys+"\"\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewSignAndCheck(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.key")
	if err := run([]string{"new", keyFile}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", fi.Mode().Perm())
	}
	if err := run([]string{"new", keyFile}); err == nil {
		t.Error("new wrote over an existing key")
	}
	priv, _ := os.ReadFile(keyFile)
	pub, err := publicOf(string(priv))
	if err != nil {
		t.Fatal(err)
	}

	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte(versionLine("v0.1.0", "2026-12-21")+"abc  cuwan_linux_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("RELEASE_SIGNING_KEY", "")
	if err := run([]string{"sign", sums, "v0.1.0", installWith(t, dir, pub)}); err == nil || !strings.Contains(err.Error(), "secret RELEASE_SIGNING_KEY of the environment release") {
		t.Errorf("no key: %v", err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", string(priv))
	for name, c := range map[string]struct{ keys, say string }{
		"no key":      {"", "the release key is not set yet"},
		"not a key":   {"RELEASE-PUBLIC-KEY", "the release key is not set yet"},
		"another key": {otherKey(t), "install.sh would refuse this release"},
	} {
		if err := run([]string{"sign", sums, "v0.1.0", installWith(t, dir, c.keys)}); err == nil || !strings.Contains(err.Error(), c.say) {
			t.Errorf("install.sh with %s: %v, want %q", name, err, c.say)
		}
		if _, err := os.Stat(sums + ".sig"); err == nil {
			t.Fatalf("install.sh with %s: wrote a signature install.sh refuses", name)
		}
	}
	install := installWith(t, dir, pub)
	if err := run([]string{"sign", sums, "v0.1.0", install}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(sums)
	sig, _ := os.ReadFile(sums + ".sig")
	if err := verify(b, sig, []string{pub}); err != nil {
		t.Errorf("the written signature: %v", err)
	}
	if err := run([]string{"sign", sums, "v0.2.0", install}); err == nil || !strings.Contains(err.Error(), "must name v0.2.0") {
		t.Errorf("signed under another tag: %v", err)
	}
	if err := run([]string{"sign", sums}); err == nil {
		t.Error("sign without a tag worked")
	}
	if err := run([]string{"public", keyFile}); err != nil {
		t.Error(err)
	}
	if err := run([]string{"what", keyFile}); err == nil {
		t.Error("an unknown command worked")
	}
}

func otherKey(t *testing.T) string {
	t.Helper()
	pub, _, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

// Two keys while the key is changed: both sign, and install.sh needs one.
func TestSignWithTwoKeys(t *testing.T) {
	dir := t.TempDir()
	pub1, priv1, _ := newKey()
	_, priv2, _ := newKey()
	sums := filepath.Join(dir, "checksums.txt")
	body := versionLine("v0.1.0", "2026-12-21")
	if err := os.WriteFile(sums, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", priv2+"\n"+priv1+"\n")
	if err := run([]string{"sign", sums, "v0.1.0", installWith(t, dir, pub1)}); err != nil {
		t.Fatal(err)
	}
	sig, _ := os.ReadFile(sums + ".sig")
	if n := strings.Count(string(sig), "\n"); n != 2 {
		t.Errorf("%d signature lines, want 2", n)
	}
}

func TestVerifyRefuses(t *testing.T) {
	pub, priv, _ := newKey()
	sums := []byte(versionLine("v0.1.0", "2026-12-21"))
	line, err := signLine(priv, sums)
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(sums, []byte(line), []string{pub}); err != nil {
		t.Errorf("a good signature: %v", err)
	}
	if err := verify(append(sums, 'x'), []byte(line), []string{pub}); err == nil {
		t.Error("a changed checksums.txt passed")
	}
	if err := verify(sums, []byte("hello\n"), []string{pub}); err == nil {
		t.Error("a file without a signature passed")
	}
	if err := verify(sums, []byte(line), nil); err == nil {
		t.Error("no key passed")
	}
}

// The install.sh of this repository holds a KEYS line that the script reads,
// with nothing on it but public keys (a mistyped key would be skipped
// quietly), and the version line has the form the installer reads.
func TestInstallScriptKeysLine(t *testing.T) {
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	keys, ok := keysOf(string(b))
	if !ok {
		t.Fatal(`install.sh has no KEYS="..." line`)
	}
	if n := len(publicKeys(keys)); n != len(keys) {
		t.Errorf("the KEYS line of install.sh holds %d words, of which %d are public keys", len(keys), n)
	}
	if got := versionLine("v0.1.0", "2026-12-21"); got != "cuwan-release v0.1.0 2026-12-21\n" {
		t.Errorf("version line %q", got)
	}
}

// releaseJob is the lines of the job release of the release workflow.
func releaseJob(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var job []string
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		if len(line) > 2 && line[:2] == "  " && line[2] != ' ' {
			in = line == "  release:"
		}
		if in {
			job = append(job, line)
		}
	}
	if len(job) == 0 {
		t.Fatal("release.yml has no job release")
	}
	return job
}

// lineOf is the index of the first line of job that holds s, or -1.
func lineOf(job []string, s string) int {
	for i, line := range job {
		if strings.Contains(line, s) {
			return i
		}
	}
	return -1
}

// The release workflow cannot run on a branch here, so its shape is held
// by a test: the signing key is a secret of the environment release (which
// only v* tags may use), and the job signs before it attests or publishes,
// so a signing step that stops publishes nothing.
func TestReleaseWorkflowSignsBeforePublishing(t *testing.T) {
	job := releaseJob(t)
	if lineOf(job, "    environment: release") < 0 {
		t.Error("the job release does not run in the environment release")
	}
	if lineOf(job, "    needs: test") < 0 {
		t.Error("the job release does not wait for the checks of CI")
	}
	if lineOf(job, `git merge-base --is-ancestor "$GITHUB_SHA" origin/main`) < 0 {
		t.Error("the job release does not check that the tag is on main")
	}
	sign := lineOf(job, "go run ./scripts/releasesig sign")
	attest := lineOf(job, "actions/attest-build-provenance@")
	publish := lineOf(job, "gh release create")
	if sign < 0 || attest < 0 || publish < 0 {
		t.Fatalf("a step is missing: sign %d, attest %d, publish %d", sign, attest, publish)
	}
	if sign > attest || sign > publish {
		t.Errorf("the job attests (line %d) or publishes (line %d) before it signs (line %d)", attest, publish, sign)
	}
}

// The signing key reaches one step only: the environment of the step that
// signs. Set on the job, on the workflow or on another step, every program
// those run (actions included) could read it.
func TestReleaseWorkflowGivesTheKeyToTheSigningStepOnly(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	const step = "      - name: Sign checksums.txt"
	first, last := -1, len(lines)
	for i, line := range lines {
		if line == step {
			first = i
			continue
		}
		if first >= 0 && i > first && last == len(lines) && (strings.HasPrefix(line, "      - ") || (strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "        "))) {
			last = i
		}
	}
	if first < 0 {
		t.Fatalf("release.yml has no step %q", strings.TrimSpace(step))
	}
	want := "          RELEASE_SIGNING_KEY: ${{ secrets.RELEASE_SIGNING_KEY }}"
	found := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, "RELEASE_SIGNING_KEY") {
			continue
		}
		if i <= first || i >= last || line != want || !slices.Contains(lines[first:i], "        env:") {
			t.Errorf("line %d gives out the signing key outside the env of the signing step: %q", i+1, line)
			continue
		}
		found = true
	}
	if !found {
		t.Error("the signing step does not get the key from the secret RELEASE_SIGNING_KEY")
	}
}
