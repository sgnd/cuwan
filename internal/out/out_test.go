package out

import (
	"os"
	"testing"
)

// Output that is not a terminal is a JSON envelope. /dev/null is a
// character device but not a terminal, so it counts as not a terminal, as
// a pipe does. This runs the real check on the process's stdout.
func TestJSONWhenStdoutIsNotATerminal(t *testing.T) {
	t.Setenv("CUWAN_AGENT", "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	prev := os.Stdout
	t.Cleanup(func() { os.Stdout = prev })
	for name, f := range map[string]*os.File{"pipe": w, "/dev/null": devNull} {
		os.Stdout = f
		got := JSON()
		os.Stdout = prev
		if !got {
			t.Errorf("stdout to %s: JSON() = false, want true", name)
		}
	}
}
