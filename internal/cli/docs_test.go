package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func repoFile(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var commandLine = regexp.MustCompile("(?m)^- `cuwan ([a-z-]+(?: [a-z-]+)?)`")

// listed returns the commands named in the file's "## Commands" section.
func listed(t *testing.T, body string) []string {
	t.Helper()
	i := strings.Index(body, "\n## Commands\n")
	if i < 0 {
		t.Fatal(`no "## Commands" section`)
	}
	rest := body[i+len("\n## Commands\n"):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	var got []string
	for _, m := range commandLine.FindAllStringSubmatch(rest, -1) {
		got = append(got, m[1])
	}
	return got
}

func binaryCommands() []string {
	return Commands()
}

func sameSet(t *testing.T, where string, got []string) {
	t.Helper()
	want := binaryCommands()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%s does not list `cuwan %s`", where, w)
		}
	}
	for _, g := range got {
		if !slices.Contains(want, g) {
			t.Errorf("%s lists `cuwan %s`, which the binary does not have", where, g)
		}
	}
}

func TestSkillListsExactlyTheCommands(t *testing.T) {
	sameSet(t, "skills/cuwan/SKILL.md", listed(t, repoFile(t, "skills", "cuwan", "SKILL.md")))
}

func TestAgentsListsExactlyTheCommands(t *testing.T) {
	sameSet(t, "AGENTS.md", listed(t, repoFile(t, "AGENTS.md")))
}

// Every listed command is dispatched: none fails as unknown.
func TestEveryCommandIsDispatched(t *testing.T) {
	setup(t, &fakeEx{})
	t.Setenv("HOME", t.TempDir())
	for _, c := range binaryCommands() {
		_, env := call(t, strings.Fields(c)...)
		if strings.Contains(env.Error, "unknown") {
			t.Errorf("`cuwan %s`: %s", c, env.Error)
		}
	}
}

func TestChangelogHeading(t *testing.T) {
	body := repoFile(t, "CHANGELOG.md")
	// Every version heading has the form the release workflow reads, so
	// the next tag finds its notes.
	all := regexp.MustCompile(`(?m)^## .*$`).FindAllString(body, -1)
	if len(all) == 0 {
		t.Fatal("CHANGELOG.md has no version heading")
	}
	for _, msg := range changelogHeadingErrors(all) {
		t.Error(msg)
	}
	if regexp.MustCompile(`(?m)^## \[`).MatchString(body) {
		t.Fatal("CHANGELOG.md has a bracketed heading")
	}
}

// changelogHeadingErrors allows `## Unreleased` once, above the first
// version, and every other heading only as `## vX.Y.Z - YYYY-MM-DD`.
func changelogHeadingErrors(headings []string) []string {
	form := regexp.MustCompile(`^## v\d+\.\d+\.\d+ - \d{4}-\d{2}-\d{2}$`)
	var errs []string
	for i, h := range headings {
		if h == "## Unreleased" {
			if i != 0 {
				errs = append(errs, "CHANGELOG.md has `## Unreleased` below the top")
			}
			continue
		}
		if !form.MatchString(h) {
			errs = append(errs, fmt.Sprintf("CHANGELOG.md heading %q is not `## vX.Y.Z - YYYY-MM-DD`", h))
		}
	}
	return errs
}

func TestChangelogHeadingCases(t *testing.T) {
	cases := []struct {
		name     string
		headings []string
		ok       bool
	}{
		{"versions", []string{"## v1.0.0 - 2026-12-21", "## v0.0.1 - 2026-11-22"}, true},
		{"unreleased on top", []string{"## Unreleased", "## v1.0.0 - 2026-12-21"}, true},
		{"unreleased twice", []string{"## Unreleased", "## Unreleased", "## v1.0.0 - 2026-12-21"}, false},
		{"unreleased below a version", []string{"## v1.0.0 - 2026-12-21", "## Unreleased"}, false},
		{"day first", []string{"## v1.0.0 - 21-12-2026"}, false},
		{"other heading", []string{"## Notes"}, false},
	}
	for _, c := range cases {
		if got := len(changelogHeadingErrors(c.headings)) == 0; got != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestReleaseWorkflowReadsTagHeading(t *testing.T) {
	wf := repoFile(t, ".github", "workflows", "release.yml")
	for _, s := range []string{`"## $GITHUB_REF_NAME "`, `--title "$GITHUB_REF_NAME"`, "make dist"} {
		if !strings.Contains(wf, s) {
			t.Errorf("release.yml lacks %s", s)
		}
	}
}

var levelsFlag = regexp.MustCompile(`--levels (\d+)`)

// The skill's example bot and the README's are the same bot, so they use
// the same number of levels.
func TestSkillAndReadmeUseTheSameLevels(t *testing.T) {
	skill := levelsFlag.FindAllStringSubmatch(repoFile(t, "skills", "cuwan", "SKILL.md"), -1)
	readme := levelsFlag.FindAllStringSubmatch(repoFile(t, "README.md"), -1)
	if len(skill) == 0 || len(readme) == 0 {
		t.Fatal("no --levels example in the skill or the README")
	}
	for _, m := range append(skill, readme...) {
		if m[1] != readme[0][1] {
			t.Errorf("--levels %s, want %s everywhere", m[1], readme[0][1])
		}
	}
}
