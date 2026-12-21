package cli

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/sgnd/cuwan/internal/exchangex"
)

// fakeOsascript stands in for /usr/bin/osascript: it records the arguments
// and returns what the window would print. No test runs the real tool.
func fakeOsascript(t *testing.T, stdout string, err error) *[]string {
	t.Helper()
	var got []string
	prev := runOsascript
	runOsascript = func(_ context.Context, args ...string) ([]byte, error) {
		got = args
		return []byte(stdout), err
	}
	t.Cleanup(func() { runOsascript = prev })
	return &got
}

// How the window's answer is read: only the button that allows is a yes.
// A cancel, a timeout or any other text is a no; a failure of the tool is
// neither, and says the window was not shown.
func TestWindowAnswerIsRead(t *testing.T) {
	cases := []struct {
		name     string
		stdout   string
		err      error
		allowed  bool
		notShown bool
	}{
		{name: "the button that allows", stdout: "Start\n", allowed: true},
		{name: "cancel", stdout: "Cancel\n"},
		{name: "timeout", stdout: "gave up\n"},
		{name: "other text", stdout: "Start now\n"},
		{name: "empty", stdout: ""},
		{name: "the label with other case", stdout: "start\n"},
		{name: "osascript exits with an error", err: &exec.ExitError{}, notShown: true},
		{name: "osascript missing", err: exec.ErrNotFound, notShown: true},
		{name: "an error with the label on stdout", stdout: "Start\n", err: &exec.ExitError{}, notShown: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("SSH_CONNECTION", "")
			t.Setenv("SSH_TTY", "")
			fakeOsascript(t, c.stdout, c.err)
			allowed, err := askWithOsascript("Start live bot \"g\"?", "Start")
			if allowed != c.allowed {
				t.Errorf("allowed = %v, want %v", allowed, c.allowed)
			}
			if (err != nil) != c.notShown {
				t.Errorf("err = %v, want an error: %v", err, c.notShown)
			}
			if err != nil && allowed {
				t.Errorf("a failed window gave a yes")
			}
			if errors.Is(err, errNoScreen) {
				t.Errorf("a failure of the tool reads as a login over SSH: %v", err)
			}
		})
	}
}

// The question and the label reach osascript as arguments, never as part
// of the script's source.
func TestWindowPassesTextAsArguments(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	q := "Remove bot \"a\" & do shell script \"x\"?"
	got := fakeOsascript(t, "Cancel\n", nil)
	if _, err := askWithOsascript(q, "Remove"); err != nil {
		t.Fatal(err)
	}
	args := *got
	if len(args) != 4 || args[0] != "-e" || args[2] != q || args[3] != "Remove" {
		t.Fatalf("osascript arguments: %q", args)
	}
	if strings.Contains(args[1], q) {
		t.Fatalf("the question is part of the script")
	}
}

// Over SSH there is no screen for the window: the tool is not run.
func TestWindowOverSSHIsNotShown(t *testing.T) {
	for _, v := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("SSH_CONNECTION", "")
			t.Setenv("SSH_TTY", "")
			t.Setenv(v, "x")
			got := fakeOsascript(t, "Start\n", nil)
			allowed, err := askWithOsascript("Start live bot \"g\"?", "Start")
			if allowed || !errors.Is(err, errNoScreen) {
				t.Fatalf("over SSH: %v %v", allowed, err)
			}
			if *got != nil {
				t.Fatalf("osascript ran over SSH: %q", *got)
			}
		})
	}
}

// A window that could not be shown says so, apart from a person's no.
func TestWindowFailureIsNotAPersonsNo(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "a person's no", want: "not confirmed"},
		{name: "the window failed", err: errors.New("osascript: no user interaction allowed"), want: "could not be shown"},
		{name: "over SSH", err: errNoScreen, want: "NEEDS_PERSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
			setup(t, fx)
			onOS(t, "darwin")
			prevScripted, prevWindow := scripted, askInWindow
			scripted = func() bool { return false }
			askInWindow = func(string, string) (bool, error) { return false, c.err }
			t.Cleanup(func() { scripted, askInWindow = prevScripted, prevWindow })
			code, e := call(t, "run", "start", "g")
			if code == 0 || len(fx.calls) != 0 {
				t.Fatalf("started: %+v %v", e, fx.calls)
			}
			if !strings.Contains(e.Error, c.want) {
				t.Fatalf("error %q, want %q", e.Error, c.want)
			}
		})
	}
}
