package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// guardKilled is a report, as gremlins v0.8.0 writes it, in which the tests
// catch each viable mutant of guard.go; exits.go beside it has a survivor.
const guardKilled = `{"go_module":"example.com/m","elapsed_time":600.5,"files":[
{"file_name":"guard.go","mutations":[
{"type":"CONDITIONALS_NEGATION","status":"KILLED","line":11,"column":5,"end_line":11,"end_column":7},
{"type":"ARITHMETIC_BASE","status":"NOT VIABLE","line":12,"column":9,"end_line":12,"end_column":10}]},
{"file_name":"exits.go","mutations":[
{"type":"INVERT_LOGICAL","status":"LIVED","line":4321,"column":3,"end_line":4321,"end_column":5}]}]}`

// guardMixed is a report with one mutant of guard.go in each status.
const guardMixed = `{"go_module":"example.com/m","elapsed_time":600.5,"files":[
{"file_name":"guard.go","mutations":[
{"type":"CONDITIONALS_NEGATION","status":"KILLED","line":4301,"column":5},
{"type":"CONDITIONALS_BOUNDARY","status":"LIVED","line":4302,"column":6},
{"type":"INVERT_LOGICAL","status":"NOT COVERED","line":4303,"column":7},
{"type":"INCREMENT_DECREMENT","status":"TIMED OUT","line":4304,"column":8},
{"type":"ARITHMETIC_BASE","status":"NOT VIABLE","line":4305,"column":9},
{"type":"INVERT_NEGATIVES","status":"ERRORED","line":4306,"column":10}]}]}`

// mutationRun is one run of scripts/ci/mutation.sh with stand-ins for go,
// gremlins and timeout.
type mutationRun struct {
	args   []string
	env    []string
	report string // what gremlins writes to --output; empty: no report
	toolRC string // gremlins' exit code; empty: 0
	says   string // a line gremlins prints
	testRC string // the exit code of go test; empty: 0
	limit  string // the command the time limit ends: "test" or "unleash"
	stale  bool   // the scratch folder holds a report of an earlier run
}

type mutationResult struct {
	code                       int
	out, summary, report, logs string
	calls                      string // the arguments of go and gremlins
	wrote                      bool   // MUTATION_OUT exists
}

// The stand-ins print "TOOL-LOG", which must reach the logs only.
const (
	fakeGo = `#!/bin/sh
echo "go $*" >>"$FAKE/calls"
echo "TOOL-LOG go output"
case $1 in
install) mkdir -p "$GOBIN" && cp "$FAKE/gremlins" "$GOBIN/gremlins" ;;
test)
  [ "${FAKE_TEST_RC:-0}" -eq 0 ] || exit "$FAKE_TEST_RC"
  printf 'ok  \texample.com/m\t20.000s\n' ;;
esac
`
	fakeGremlins = `#!/bin/sh
echo "gremlins $*" >>"$FAKE/calls"
echo "TOOL-LOG LIVED at guard.go:4302:6"
[ -z "${FAKE_SAYS:-}" ] || echo "$FAKE_SAYS"
while [ "$#" -gt 0 ]; do
  if [ "$1" = --output ] && [ -s "$FAKE/report" ]; then cp "$FAKE/report" "$2"; fi
  shift
done
exit "${FAKE_TOOL_RC:-0}"
`
	// timeout -k 30 SECONDS COMMAND...
	fakeTimeout = `#!/bin/sh
shift 3
case " $* " in *" ${FAKE_LIMIT:-none} "*) exit 124 ;; esac
exec "$@"
`
)

func runMutation(t *testing.T, c mutationRun) mutationResult {
	t.Helper()
	skipWithoutShell(t)
	if _, err := exec.LookPath("jq"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("jq is not installed")
		}
		t.Skip("jq is not installed")
	}
	work, fake, scratch := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"cmd/m/main.go", "internal/live/guard.go", "internal/live/exits.go", "internal/live/guard_test.go", "internal/store/store.go"} {
		write(filepath.Join(work, filepath.FromSlash(f)), "package m\n", 0o600)
	}
	write(filepath.Join(fake, "go"), fakeGo, 0o700)
	write(filepath.Join(fake, "gremlins"), fakeGremlins, 0o700)
	write(filepath.Join(fake, "timeout"), fakeTimeout, 0o700)
	write(filepath.Join(fake, "report"), c.report, 0o600)
	if c.stale {
		write(filepath.Join(scratch, "internal-live.json"), guardKilled, 0o600)
	}
	report, summary := filepath.Join(scratch, "out.tsv"), filepath.Join(scratch, "summary.md")
	cmd := exec.Command("sh", append([]string{script("ci/mutation.sh")}, c.args...)...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_ACTIONS=", "CUWAN_MUTATION_PRIVATE_CI=", "MUTATION_LIMIT=",
		"MUTATION_DIR="+scratch, "MUTATION_OUT="+report, "GITHUB_STEP_SUMMARY="+summary,
		"FAKE="+fake, "FAKE_SAYS="+c.says, "FAKE_TOOL_RC="+c.toolRC, "FAKE_TEST_RC="+c.testRC, "FAKE_LIMIT="+c.limit)
	cmd.Env = append(cmd.Env, c.env...)
	b, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return string(b)
	}
	r := mutationResult{code: cmd.ProcessState.ExitCode(), out: string(b), summary: read(summary),
		report: read(report), calls: read(filepath.Join(fake, "calls"))}
	_, err = os.Stat(report)
	r.wrote = err == nil
	logs, err := filepath.Glob(report + ".*.log")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		r.logs += read(l)
	}
	// the folder's name has digits of its own
	shown := strings.ReplaceAll(r.out+r.summary, scratch, "")
	for _, private := range []string{"TOOL-LOG", "430", "4321", "CONDITIONALS", "INVERT"} {
		if strings.Contains(shown, private) {
			t.Errorf("%q reached the output or the summary:\n%s\n%s", private, r.out, r.summary)
		}
	}
	return r
}

// A wrong argument or setting is refused before any tool runs and before
// the report file is made.
func TestMutationRefusesWrongArguments(t *testing.T) {
	const good = "internal/live/guard.go"
	for name, c := range map[string]mutationRun{
		"no file":               {},
		"empty name":            {args: []string{""}},
		"missing file":          {args: []string{"internal/live/none.go"}},
		"test file":             {args: []string{"internal/live/guard_test.go"}},
		"parent folder":         {args: []string{"internal/../cmd/m/main.go"}},
		"outside internal":      {args: []string{"cmd/m/main.go"}},
		"absolute path":         {args: []string{"/internal/live/guard.go"}},
		"folder":                {args: []string{"internal/live"}},
		"two spellings":         {args: []string{"internal/./live/guard.go"}},
		"line break":            {args: []string{"internal/live/a\n::error::b.go"}},
		"second file wrong":     {args: []string{good, "cmd/m/main.go"}},
		"limit zero":            {args: []string{good}, env: []string{"MUTATION_LIMIT=0"}},
		"limit not a number":    {args: []string{good}, env: []string{"MUTATION_LIMIT=5m"}},
		"GitHub Actions":        {args: []string{good}, env: []string{"GITHUB_ACTIONS=true"}},
		"GitHub Actions, not 1": {args: []string{good}, env: []string{"GITHUB_ACTIONS=true", "CUWAN_MUTATION_PRIVATE_CI=true"}},
	} {
		t.Run(name, func(t *testing.T) {
			c.report = guardKilled
			r := runMutation(t, c)
			if r.code != 2 || r.calls != "" || r.wrote {
				t.Errorf("code %d, want 2; tools called: %q; report made: %v\n%s", r.code, r.calls, r.wrote, r.out)
			}
			if strings.Contains(r.out, "\n::error::") {
				t.Errorf("a file name wrote a line of its own:\n%s", r.out)
			}
		})
	}
}

// A file whose viable mutants are all killed passes. A survivor in a file
// that was not named does not count and is not in the report.
func TestMutationCountsOnlyTheFilesNamed(t *testing.T) {
	r := runMutation(t, mutationRun{
		args:   []string{"internal/live/guard.go", "internal/live/guard.go"},
		env:    []string{"GITHUB_ACTIONS=true", "CUWAN_MUTATION_PRIVATE_CI=1"},
		report: guardKilled,
	})
	const line = "internal/live/guard.go: 2 mutants: 1 killed, 0 lived, 0 not covered, 0 timed out, 1 not viable, 0 other\n"
	if r.code != 0 || strings.Count(r.out, line) != 1 || !strings.Contains(r.summary, "- "+line) {
		t.Errorf("code %d, want 0 and one line %q in the output and the summary:\n%s\n%s", r.code, line, r.out, r.summary)
	}
	if want := "internal/live/guard.go\t12\t9\tARITHMETIC_BASE\tNOT VIABLE\n"; r.report != want {
		t.Errorf("report %q, want %q", r.report, want)
	}
	if strings.Contains(r.out, "exits.go") {
		t.Errorf("the output names a file that was not passed:\n%s", r.out)
	}
	if !strings.Contains(r.calls, `--exclude-files ^(exits\.go)$ ./internal/live`) {
		t.Errorf("gremlins was not told to leave out exits.go:\n%s", r.calls)
	}
	if !strings.Contains(r.logs, "TOOL-LOG LIVED") {
		t.Errorf("the log beside the report does not hold gremlins' output:\n%s", r.logs)
	}
}

// Every status but KILLED goes to the report, and a status that is neither
// killed nor not viable fails the run.
func TestMutationReportsEachSurvivor(t *testing.T) {
	r := runMutation(t, mutationRun{args: []string{"internal/live/guard.go"}, report: guardMixed})
	if r.code != 3 || !strings.Contains(r.out, "6 mutants: 1 killed, 1 lived, 1 not covered, 1 timed out, 1 not viable, 1 other") {
		t.Errorf("code %d, want 3 and one mutant per status:\n%s", r.code, r.out)
	}
	want := "internal/live/guard.go\t4302\t6\tCONDITIONALS_BOUNDARY\tLIVED\n" +
		"internal/live/guard.go\t4303\t7\tINVERT_LOGICAL\tNOT COVERED\n" +
		"internal/live/guard.go\t4304\t8\tINCREMENT_DECREMENT\tTIMED OUT\n" +
		"internal/live/guard.go\t4305\t9\tARITHMETIC_BASE\tNOT VIABLE\n" +
		"internal/live/guard.go\t4306\t10\tINVERT_NEGATIVES\tERRORED\n"
	if r.report != want {
		t.Errorf("report:\n%s\nwant:\n%s", r.report, want)
	}
	for _, status := range []string{"LIVED", "NOT COVERED", "TIMED OUT", "ERRORED", "SKIPPED", "RUNNABLE"} {
		one := `{"elapsed_time":600,"files":[{"file_name":"guard.go","mutations":[{"type":"X","status":"` + status + `","line":1,"column":1}]}]}`
		if r := runMutation(t, mutationRun{args: []string{"internal/live/guard.go"}, report: one}); r.code != 3 {
			t.Errorf("one mutant %s: code %d, want 3:\n%s", status, r.code, r.out)
		}
	}
}

// Each way to get no result has its own exit code, names the file without a
// result, and leaves an empty report file.
func TestMutationWithoutAResultFails(t *testing.T) {
	const none = "internal/live/guard.go: no result\n"
	for name, c := range map[string]struct {
		run  mutationRun
		code int
		says string
	}{
		"tests red":               {mutationRun{report: guardKilled, testRC: "1"}, 4, none},
		"limit in the tests":      {mutationRun{report: guardKilled, limit: "test"}, 6, none},
		"limit in the tool":       {mutationRun{report: guardKilled, limit: "unleash"}, 6, none},
		"tool failed":             {mutationRun{report: guardKilled, toolRC: "1"}, 5, none},
		"no report":               {mutationRun{}, 5, none},
		"only an old report":      {mutationRun{stale: true}, 5, none},
		"report not JSON":         {mutationRun{report: "{"}, 5, none},
		"report in another shape": {mutationRun{report: `{"elapsed_time":1,"files":[{"file_name":"guard.go"}]}`}, 5, none},
		"no mutants in the file":  {mutationRun{report: strings.Replace(guardKilled, `"guard.go"`, `"sub/guard.go"`, 1)}, 7, "internal/live/guard.go: no mutants in the report"},
		"no mutants at all":       {mutationRun{says: "No mutants in scope: nothing was tested."}, 7, "internal/live/guard.go: no mutants in the report"},
	} {
		t.Run(name, func(t *testing.T) {
			c.run.args = []string{"internal/live/guard.go"}
			r := runMutation(t, c.run)
			if r.code != c.code || !strings.Contains(r.out, c.says) {
				t.Errorf("code %d, want %d and %q:\n%s", r.code, c.code, c.says, r.out)
			}
			if !r.wrote || r.report != "" {
				t.Errorf("report made: %v, text %q; want an empty file", r.wrote, r.report)
			}
			if c.code == 4 && strings.Contains(r.calls, "gremlins unleash") {
				t.Errorf("gremlins ran on red tests:\n%s", r.calls)
			}
		})
	}
}

// gremlins ends with 19 when no mutant was killed or lived; its report
// still counts.
func TestMutationReadsTheReportOfANoVerdictRun(t *testing.T) {
	one := `{"elapsed_time":600,"files":[{"file_name":"guard.go","mutations":[{"type":"X","status":"TIMED OUT","line":1,"column":1}]}]}`
	r := runMutation(t, mutationRun{args: []string{"internal/live/guard.go"}, report: one, toolRC: "19"})
	if r.code != 3 || !strings.Contains(r.out, "1 timed out") {
		t.Errorf("code %d, want 3 and the mutant counted:\n%s", r.code, r.out)
	}
}

// A run much shorter than its mutants and test time gets a warning; one
// that took long enough gets none.
func TestMutationWarnsAboutAShortRun(t *testing.T) {
	for took, want := range map[string]bool{"0.001": true, "600.5": false} {
		report := strings.Replace(guardKilled, "600.5", took, 1)
		r := runMutation(t, mutationRun{args: []string{"internal/live/guard.go"}, report: report})
		if got := strings.Contains(r.out, "::warning::internal/live: the mutation run was too short"); got != want {
			t.Errorf("run of %s s: warned %v, want %v:\n%s", took, got, want, r.out)
		}
		if !strings.Contains(r.out, "3 mutants, 3 run; tests without a mutant 20.000 s, mutation run "+took+" s") {
			t.Errorf("run of %s s: the numbers are not printed:\n%s", took, r.out)
		}
	}
}
