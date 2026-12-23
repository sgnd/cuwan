package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// errNoScreen means there is no screen at this Mac for the window: the
// command came in over SSH.
var errNoScreen = errors.New("no screen for the window (a login over SSH)")

// askInWindow asks the person at this Mac in a window of their own. An AI
// agent in a terminal cannot answer it, unless the app it runs in has the
// Accessibility permission; an agent that controls the screen can click it
// (see SECURITY.md). yes is the label of the button that allows; Cancel is
// the default. An error means no window was shown
// and no one answered. Tests replace it.
var askInWindow = askWithOsascript

// runOsascript runs /usr/bin/osascript with args and returns what it
// prints. Tests replace it, so no test opens a real window.
var runOsascript = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "/usr/bin/osascript", args...).Output()
}

// The script prints the button chosen, "Cancel" for a cancel and "gave
// up" after two minutes. The question and the label are arguments of the
// script, never part of its source.
const windowScript = `on run argv
try
set r to display dialog (item 1 of argv) with title "cuwan" buttons {"Cancel", (item 2 of argv)} default button "Cancel" cancel button "Cancel" giving up after 120 with icon caution
on error number -128
return "Cancel"
end try
if gave up of r then return "gave up"
return button returned of r
end run`

// askWithOsascript shows the window with osascript. Only the button
// labelled yes is a yes; any other answer is a no. When osascript fails,
// the window was not shown, and the error says so.
func askWithOsascript(question, yes string) (allowed bool, err error) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false, errNoScreen
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	b, err := runOsascript(ctx, "-e", windowScript, question, yes)
	if err != nil {
		return false, fmt.Errorf("osascript: %w", err)
	}
	return strings.TrimSpace(string(b)) == yes, nil
}
