//go:build unix

package live

import (
	"errors"
	"os"
	"strings"
	"syscall"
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
// reach a process group or every process, and the kernel reads a process
// ID as 32 bits, so a larger number would wrap to one of those.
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
		{"4242abc", 0, false},
		{"   ", 0, false},
		{"2147483647", 2147483647, true},
		{"2147483648", 0, false},
		{"4294967295", 0, false},
		{"4294967296", 0, false},
		{"4294967297", 0, false},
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

// SignalLoop signals one process only: an ID above 1 that fits 32 bits.
// The kill is replaced, so this test signals nothing.
func TestSignalLoopSignalsOneProcessOnly(t *testing.T) {
	type sent struct {
		pid int
		sig syscall.Signal
	}
	var got []sent
	prev := kill
	kill = func(pid int, sig syscall.Signal) error { got = append(got, sent{pid, sig}); return nil }
	t.Cleanup(func() { kill = prev })
	for _, pid := range []int64{0, 1, -1, -4242, 1 << 31, 1<<32 - 1, 1 << 32, 1<<32 + 1} {
		if err := SignalLoop(int(pid)); err == nil {
			t.Errorf("%d: accepted", pid)
		}
	}
	if len(got) != 0 {
		t.Fatalf("signalled %v", got)
	}
	if err := SignalLoop(4242); err != nil || len(got) != 1 || got[0] != (sent{4242, syscall.SIGTERM}) {
		t.Fatalf("%v %v", err, got)
	}
}
