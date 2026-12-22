package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// releaseYML is the release workflow.
func releaseYML(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stepScript returns the run block of the step named name in yml.
func stepScript(t *testing.T, yml, name string) string {
	t.Helper()
	lines := strings.Split(yml, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "- name: "+name {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			r := lines[j]
			if strings.TrimSpace(r) == "run: |" {
				indent := r[:strings.Index(r, "run")] + "  "
				var out []string
				for _, b := range lines[j+1:] {
					if strings.TrimSpace(b) != "" && !strings.HasPrefix(b, indent) {
						break
					}
					out = append(out, strings.TrimPrefix(b, indent))
				}
				return strings.Join(out, "\n")
			}
			if strings.HasPrefix(strings.TrimSpace(r), "- ") {
				break
			}
		}
	}
	t.Fatalf("no step %q with a run block in release.yml", name)
	return ""
}

// publish runs the publish step for tag in a repository that holds tags,
// with a fake gh and the shell options GitHub uses, and returns the
// arguments gh got and what the step wrote to GITHUB_OUTPUT.
func publish(t *testing.T, tag string, tags ...string) (args, output string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	repo, bin := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	git("init", "-q")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "made-up")
	for _, tg := range tags {
		git("tag", tg)
	}
	got := filepath.Join(bin, "args")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + got + "\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(bin, "output")
	cmd := exec.Command("bash", "-eo", "pipefail", "-c", stepScript(t, releaseYML(t), "Publish the release"))
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REF_NAME="+tag, "GITHUB_OUTPUT="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("publish step: %v: %s", err, b)
	}
	a, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	o, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(a), string(o)
}

// Only the highest version becomes the latest release, and only then does
// the step tell the Homebrew step to run: a patch for an older line does
// not become what install.sh or brew installs.
func TestOnlyTheHighestTagIsLatest(t *testing.T) {
	tags := []string{"v0.9.0", "v1.0.0", "v1.0.1", "v1.10.0", "v1.9.0"}
	for tag, want := range map[string]string{"v1.10.0": "true", "v1.0.1": "false", "v1.9.0": "false"} {
		args, output := publish(t, tag, tags...)
		if !strings.Contains(args, "\n--latest="+want+"\n") || !strings.HasPrefix(args, "release\ncreate\n"+tag+"\n") {
			t.Errorf("%s: gh got %q, want --latest=%s", tag, args, want)
		}
		if output != "latest="+want+"\n" {
			t.Errorf("%s: GITHUB_OUTPUT is %q, want latest=%s", tag, output, want)
		}
	}
}

// The Homebrew step runs only on the latest release, and two release runs
// never overlap, so an older tag never overwrites the formula.
func TestTheFormulaFollowsOnlyTheLatestRelease(t *testing.T) {
	yml := releaseYML(t)
	if !strings.Contains(yml, "      - name: Update the Homebrew formula\n        if: steps.publish.outputs.latest == 'true'\n") {
		t.Error("the Homebrew step does not wait for latest=true from the publish step")
	}
	if !strings.Contains(yml, "\nconcurrency:\n  group: release\n  cancel-in-progress: false\n") {
		t.Error("release.yml has no concurrency group that queues runs")
	}
}
