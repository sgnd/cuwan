//go:build unix

package live

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// The lock file names the live loop that holds the lock, and nothing else:
// a new holder empties it, so `run stop` never signals an earlier process.
func TestLockFileNamesOnlyTheLoop(t *testing.T) {
	dir := t.TempDir()
	l, err := TryLock(dir, "g")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := LoopPID(dir, "g"); ok {
		t.Fatal("a process ID before the loop wrote one")
	}
	if err := MarkLoop(dir, "g"); err != nil {
		t.Fatal(err)
	}
	if pid, ok := LoopPID(dir, "g"); !ok || pid != os.Getpid() {
		t.Fatalf("LoopPID %d %v, want %d", pid, ok, os.Getpid())
	}
	if _, err := TryLock(dir, "g"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	l.Unlock()
	l2, err := TryLock(dir, "g")
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Unlock()
	if pid, ok := LoopPID(dir, "g"); ok {
		t.Fatalf("the earlier loop's ID %d is still named", pid)
	}
}

// Only the ID of one process other than init counts: 0 and negative IDs
// reach a process group or every process.
func TestLoopPIDReadsOneProcessOnly(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		body string
		pid  int
		ok   bool
	}{
		{"4242\n", 4242, true},
		{" 77 ", 77, true},
		{"", 0, false},
		{"0", 0, false},
		{"1", 0, false},
		{"-1", 0, false},
		{"-4242", 0, false},
		{"abc", 0, false},
		{"12 34", 0, false},
		{"4242\nextra", 0, false},
		{strings.Repeat("9", 40), 0, false},
	} {
		if err := os.WriteFile(lockPath(dir, "g"), []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if pid, ok := LoopPID(dir, "g"); pid != c.pid || ok != c.ok {
			t.Errorf("%q: %d %v, want %d %v", c.body, pid, ok, c.pid, c.ok)
		}
	}
	if _, ok := LoopPID(t.TempDir(), "g"); ok {
		t.Error("an ID without a lock file")
	}
}
