package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// askInWindow asks the person at this Mac in a window of their own, which
// an AI agent in a terminal cannot answer. yes is the label of the button
// that allows; Cancel is the default. shown is false when no window can be
// shown (a login over SSH, or osascript cannot run). Tests replace it.
var askInWindow = func(question, yes string) (allowed, shown bool) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	const script = `on run argv
set r to display dialog (item 1 of argv) with title "cuwan" buttons {"Cancel", (item 2 of argv)} default button "Cancel" cancel button "Cancel" giving up after 120 with icon caution
if gave up of r then return "gave up"
return button returned of r
end run`
	// The question and the label are arguments of the script, never part of
	// its source.
	b, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, question, yes).Output()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return false, false
	}
	return strings.TrimSpace(string(b)) == yes, true
}
