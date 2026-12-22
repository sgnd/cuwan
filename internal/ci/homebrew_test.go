package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// sums is a checksums.txt as the release workflow writes it: the version
// line, the four archives, and install.sh.
const sums = `cuwan-release v1.2.3 2026-12-22
1111111111111111111111111111111111111111111111111111111111111111  cuwan_darwin_amd64.tar.gz
2222222222222222222222222222222222222222222222222222222222222222  cuwan_darwin_arm64.tar.gz
3333333333333333333333333333333333333333333333333333333333333333  cuwan_linux_amd64.tar.gz
4444444444444444444444444444444444444444444444444444444444444444  cuwan_linux_arm64.tar.gz
5555555555555555555555555555555555555555555555555555555555555555  install.sh
`

func script(name string) string {
	p, _ := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	return p
}

func skipWithoutShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
}

// formula runs scripts/homebrew-formula.sh with tag and a checksums.txt
// that holds text.
func formula(t *testing.T, tag, text string) (string, error) {
	t.Helper()
	skipWithoutShell(t)
	f := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("sh", script("homebrew-formula.sh"), tag, f).CombinedOutput()
	return string(b), err
}

// The formula names each archive of the tag with the SHA-256 that
// checksums.txt gives it, and nothing else.
func TestTheFormulaTakesEachSumFromChecksums(t *testing.T) {
	out, err := formula(t, "v1.2.3", sums)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{
		`url "https://github.com/sgnd/cuwan/releases/download/v1.2.3/cuwan_darwin_arm64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("2", 64) + `"`,
		`url "https://github.com/sgnd/cuwan/releases/download/v1.2.3/cuwan_darwin_amd64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("1", 64) + `"`,
		`url "https://github.com/sgnd/cuwan/releases/download/v1.2.3/cuwan_linux_arm64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("4", 64) + `"`,
		`url "https://github.com/sgnd/cuwan/releases/download/v1.2.3/cuwan_linux_amd64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("3", 64) + `"`,
		`assert_match "v#{version}", shell_output("#{bin}/cuwan version")`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the formula lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "sha256 \""); n != 4 {
		t.Errorf("%d sha256 lines, want 4", n)
	}
}

// A tag that is not vX.Y.Z, or a checksums.txt without one of the four
// archives, writes no formula.
func TestTheFormulaRefusesABadTagOrAMissingSum(t *testing.T) {
	if out, err := formula(t, "v1.2.3;rm", sums); err == nil {
		t.Errorf("a bad tag gave a formula:\n%s", out)
	}
	for name, text := range map[string]string{
		"missing": strings.Replace(sums, "cuwan_linux_arm64.tar.gz", "other.tar.gz", 1),
		"not hex": strings.Replace(sums, strings.Repeat("4", 64), strings.Repeat("4", 63)+"z", 1),
		"short":   strings.Replace(sums, strings.Repeat("3", 64), "333", 1),
	} {
		if out, err := formula(t, "v1.2.3", text); err == nil || strings.Contains(out, "class Cuwan") {
			t.Errorf("a %s sum gave a formula:\n%s", name, out)
		}
	}
}

// tapCheck writes text to Formula/<name>.rb and runs the tap's check on it.
func tapCheck(t *testing.T, name, text string) (string, error) {
	t.Helper()
	skipWithoutShell(t)
	if _, err := exec.LookPath("ruby"); err != nil {
		t.Skip("no ruby")
	}
	dir := filepath.Join(t.TempDir(), "Formula")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, name+".rb")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("sh", script("homebrew-tap-check.sh"), f).CombinedOutput()
	return string(b), err
}

// The formula the script writes passes the tap's check, and the check
// refuses a formula that is not Ruby, names another url, or lacks a sum.
func TestTheTapCheck(t *testing.T) {
	good, err := formula(t, "v1.2.3", sums)
	if err != nil {
		t.Fatalf("%v: %s", err, good)
	}
	if out, err := tapCheck(t, "cuwan", good); err != nil {
		t.Errorf("the written formula fails the tap check: %v: %s", err, out)
	}
	for name, c := range map[string]struct{ file, text string }{
		"another tool's name": {"kongkow", good},
		"not Ruby":            {"cuwan", strings.Replace(good, "  end\nend\n", "  end\n", 1)},
		"a url elsewhere":     {"cuwan", strings.Replace(good, "https://github.com/sgnd/cuwan/releases/download/v1.2.3/cuwan_linux_amd64", "https://example.com/cuwan_linux_amd64", 1)},
		"a url to a branch":   {"cuwan", strings.Replace(good, "download/v1.2.3/cuwan_darwin_arm64", "download/main/cuwan_darwin_arm64", 1)},
		"a missing sum":       {"cuwan", strings.Replace(good, "      sha256 \""+strings.Repeat("4", 64)+"\"\n", "", 1)},
		"an upper-case sum":   {"cuwan", strings.Replace(good, strings.Repeat("1", 63)+"1", strings.Repeat("1", 63)+"A", 1)},
	} {
		if out, err := tapCheck(t, c.file, c.text); err == nil {
			t.Errorf("%s passed the tap check: %s", name, out)
		}
	}
}

// homebrewStep runs the step "Update the Homebrew formula" with a fake git
// and ssh, and the given ruby. It returns the git commands the step ran and
// whether the step failed.
func homebrewStep(t *testing.T, ruby string) (gitLog string, failed bool) {
	r := runHomebrewStep(t, tapRun{ruby: ruby})
	return r.git, r.failed
}

// tapRun is one run of the Homebrew step: the ruby the tap check uses, how
// many clones and pushes fail before one works, whether a tap folder from
// an earlier try is already there, and whether the tap already holds the
// formula.
type tapRun struct {
	ruby                  string
	cloneFails, pushFails int
	stale, current        bool
}

// tapResult is what the step did: its git commands, the seconds of each
// sleep, its output, and whether it failed.
type tapResult struct {
	git, sleeps, out string
	failed           bool
}

// runHomebrewStep runs the step with a fake git that, like the real one,
// refuses to clone into a folder that exists.
func runHomebrewStep(t *testing.T, c tapRun) tapResult {
	t.Helper()
	skipWithoutShell(t)
	work, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Symlink(filepath.Dir(script("x")), filepath.Join(work, "scripts")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "dist", "checksums.txt"), []byte(sums), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.stale {
		if err := os.MkdirAll(filepath.Join(tmp, "tap", "Formula"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	diff := "exit 1" // diff --cached --quiet: the formula changed
	if c.current {
		diff = "exit 0"
	}
	log, sleeps := filepath.Join(bin, "git.log"), filepath.Join(bin, "sleep.log")
	// count N bumps the counter file N and prints its new value
	fakeGit := "#!/bin/sh\necho \"$*\" >>" + log + "\n" +
		"count() { n=$(( $(cat \"" + bin + "/$1\" 2>/dev/null || echo 0) + 1 )); echo $n >\"" + bin + "/$1\"; echo $n; }\n" +
		"[ \"$1\" = -C ] && shift 2\n" +
		"case \"$1\" in\n" +
		"clone) [ -e \"$5\" ] && { echo \"fatal: destination path '$5' already exists\" >&2; exit 128; }\n" +
		"  [ \"$(count clones)\" -le " + strconv.Itoa(c.cloneFails) + " ] && { echo 'fatal: could not read from remote' >&2; exit 128; }\n" +
		"  mkdir -p \"$5\" ;;\n" +
		"diff) " + diff + " ;;\n" +
		"push) [ \"$(count pushes)\" -le " + strconv.Itoa(c.pushFails) + " ] && exit 1 ;;\n" +
		"esac\nexit 0\n"
	for name, text := range map[string]string{
		"git":   fakeGit,
		"ruby":  c.ruby,
		"ssh":   "#!/bin/sh\nexit 1\n",
		"sleep": "#!/bin/sh\necho \"$1\" >>" + sleeps + "\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-e", "-c", stepScript(t, releaseYML(t), "Update the Homebrew formula"))
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REF_NAME=v1.2.3", "RUNNER_TEMP="+tmp, "DEPLOY_KEY=made-up")
	b, err := cmd.CombinedOutput()
	g, _ := os.ReadFile(log)
	sl, _ := os.ReadFile(sleeps)
	if _, statErr := os.Stat(filepath.Join(tmp, "tap-key")); statErr == nil {
		t.Errorf("the step left the deploy key on disk: %s", b)
	}
	return tapResult{git: string(g), sleeps: string(sl), out: string(b), failed: err != nil}
}

// The release step pushes the formula only after it passes the tap's
// check: a formula the check refuses is never pushed.
func TestTheFormulaIsCheckedBeforeThePush(t *testing.T) {
	gitLog, failed := homebrewStep(t, "#!/bin/sh\nexit 0\n")
	if failed || !strings.Contains(gitLog, "push origin HEAD:main") {
		t.Errorf("a formula that passes the check was not pushed (failed %v):\n%s", failed, gitLog)
	}
	gitLog, failed = homebrewStep(t, "#!/bin/sh\necho 'syntax error' >&2\nexit 1\n")
	if !failed {
		t.Error("the step went on after the tap check failed")
	}
	if strings.Contains(gitLog, "push") || strings.Contains(gitLog, "commit") {
		t.Errorf("a formula that fails the check was committed or pushed:\n%s", gitLog)
	}
}

// A clone or a push that fails is tried again from a fresh clone, three
// tries in all, with a pause between two tries and none after the last;
// when the third fails too, the step fails and points to CONTRIBUTING.
func TestTheCloneAndPushAreTriedThreeTimes(t *testing.T) {
	const pass = "#!/bin/sh\nexit 0\n"
	for name, c := range map[string]struct {
		run            tapRun
		clones, pushes int
		sleeps         string
		failed         bool
	}{
		"push refused once":        {tapRun{ruby: pass, pushFails: 1}, 2, 2, "10\n", false},
		"push refused three times": {tapRun{ruby: pass, pushFails: 3}, 3, 3, "10\n20\n", true},
		"clone fails once":         {tapRun{ruby: pass, cloneFails: 1}, 2, 1, "10\n", false},
		"clone fails three times":  {tapRun{ruby: pass, cloneFails: 3}, 3, 0, "10\n20\n", true},
		"a stale tap folder":       {tapRun{ruby: pass, stale: true}, 1, 1, "", false},
	} {
		r := runHomebrewStep(t, c.run)
		if r.failed != c.failed {
			t.Errorf("%s: failed = %v, want %v:\n%s", name, r.failed, c.failed, r.out)
		}
		if n := strings.Count(r.git, "clone "); n != c.clones {
			t.Errorf("%s: clones = %d, want %d:\n%s", name, n, c.clones, r.git)
		}
		if n := strings.Count(r.git, "push origin HEAD:main"); n != c.pushes {
			t.Errorf("%s: pushes = %d, want %d:\n%s", name, n, c.pushes, r.git)
		}
		if r.sleeps != c.sleeps {
			t.Errorf("%s: sleeps %q, want %q", name, r.sleeps, c.sleeps)
		}
		if c.failed && !strings.Contains(r.out, `see CONTRIBUTING.md, "The Homebrew formula"`) {
			t.Errorf("%s: the error does not point to CONTRIBUTING:\n%s", name, r.out)
		}
	}
}

// A tap that already holds this formula gets no commit and no push, and
// the step passes.
func TestAFormulaAlreadyInTheTapIsNotPushed(t *testing.T) {
	r := runHomebrewStep(t, tapRun{ruby: "#!/bin/sh\nexit 0\n", current: true})
	if r.failed || !strings.Contains(r.out, "the formula is already v1.2.3") {
		t.Errorf("the step failed or did not say the formula is current (failed %v):\n%s", r.failed, r.out)
	}
	if strings.Contains(r.git, "commit") || strings.Contains(r.git, "push") {
		t.Errorf("a formula already in the tap was committed or pushed:\n%s", r.git)
	}
}

// When the step gives up, CONTRIBUTING's recovery writes the formula where
// the tap reads it: Formula/cuwan.rb in a clone of sgnd/homebrew-tap.
func TestTheRecoveryWritesTheTapsFormula(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "CONTRIBUTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "## The Homebrew formula")
	if i < 0 {
		t.Fatal("CONTRIBUTING.md has no section The Homebrew formula")
	}
	sec := s[i+3:]
	if j := strings.Index(sec, "\n## "); j >= 0 {
		sec = sec[:j]
	}
	sec = strings.Join(strings.Fields(sec), " ")
	if !strings.Contains(sec, "in a clone of sgnd/homebrew-tap") ||
		!strings.Contains(sec, "`scripts/homebrew-formula.sh vX.Y.Z checksums.txt >Formula/cuwan.rb`") {
		t.Errorf("the recovery does not write Formula/cuwan.rb in a clone of the tap:\n%s", sec)
	}
}
