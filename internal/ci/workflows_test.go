package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoFile reads a file of the repository.
func repoFile(t *testing.T, path ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// workflows returns the text of each workflow, by file name.
func workflows(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found (%v)", err)
	}
	all := map[string]string{}
	for _, f := range files {
		name := filepath.Base(f)
		all[name] = repoFile(t, ".github", "workflows", name)
	}
	return all
}

var (
	onPullRequest = regexp.MustCompile(`(?m)^  pull_request:`)
	concurrency   = regexp.MustCompile(`(?m)^concurrency:\n  group: (.+)\n  cancel-in-progress: true$`)
)

// A new push to a pull request ends the older run of the same workflow.
// The group falls back to the run's own ID, so a run on main or a tag is
// never cancelled, and starts with the workflow's name, so two workflows
// never cancel each other.
func TestPullRequestRunsDoNotOverlap(t *testing.T) {
	checked := 0
	for name, text := range workflows(t) {
		if !onPullRequest.MatchString(text) {
			continue
		}
		checked++
		want := strings.TrimSuffix(name, ".yml") + "-${{ github.event.pull_request.number || github.run_id }}"
		m := concurrency.FindStringSubmatch(text)
		if m == nil {
			t.Errorf("%s runs on pull requests and has no concurrency group that cancels the older run", name)
		} else if m[1] != want {
			t.Errorf("%s: concurrency group %q, want %q", name, m[1], want)
		}
	}
	if checked == 0 {
		t.Fatal("no workflow runs on pull requests, so nothing was checked")
	}
}

// Dependabot waits 7 days before it proposes a version, in every
// ecosystem it watches.
func TestDependabotWaitsBeforeItProposesAVersion(t *testing.T) {
	entries := strings.Split(repoFile(t, ".github", "dependabot.yml"), "- package-ecosystem: ")[1:]
	if len(entries) == 0 {
		t.Fatal("dependabot.yml watches nothing")
	}
	for _, e := range entries {
		if !strings.Contains(e, "\n    cooldown:\n      default-days: 7\n") {
			name, _, _ := strings.Cut(e, "\n")
			t.Errorf("%s has no cooldown of 7 days", name)
		}
	}
}

var setsCuwanEnv = regexp.MustCompile(`\b(CUWAN_[A-Z0-9_]+)(?:=|: )`)

// A CUWAN_ variable that a workflow or a CI script sets is read by the Go
// code, install.sh or a script; one that nothing reads looks like a
// protection and is none.
func TestEveryCuwanVariableCISetsIsRead(t *testing.T) {
	setters := workflows(t)
	readers := repoFile(t, "install.sh")
	scripts, err := filepath.Glob(filepath.Join("..", "..", "scripts", "ci", "*.sh"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("no CI scripts found (%v)", err)
	}
	for _, s := range scripts {
		text := repoFile(t, "scripts", "ci", filepath.Base(s))
		setters[filepath.Base(s)] = text
		readers += text
	}
	for _, dir := range []string{"cli", "e2e"} {
		files, err := filepath.Glob(filepath.Join("..", dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no Go files in internal/%s (%v)", dir, err)
		}
		for _, f := range files {
			readers += repoFile(t, "internal", dir, filepath.Base(f))
		}
	}
	found := 0
	for name, text := range setters {
		for _, m := range setsCuwanEnv.FindAllStringSubmatch(text, -1) {
			found++
			v := m[1]
			if !strings.Contains(readers, `Getenv("`+v+`")`) && !strings.Contains(readers, "$"+v) && !strings.Contains(readers, "${"+v) {
				t.Errorf("%s sets %s, which nothing reads", name, v)
			}
		}
	}
	if found == 0 {
		t.Fatal("no CUWAN_ variable found, so nothing was checked")
	}
}
