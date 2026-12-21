package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/store"
)

var permsTrade = exchangex.Permissions{CanTrade: true}

// liveLoop starts bot g through `run start` with the loop left out, then
// runs the live loop in the background on the fake venue, holding the bot's
// lock as `run start` does. The test owns the loop's signals; done gets the
// loop's exit code once the lock is let go.
func liveLoop(t *testing.T, fx *fakeEx) (home string, sig chan os.Signal, done chan int) {
	t.Helper()
	fx.book = true
	home = setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	sig = make(chan os.Signal, 1)
	prevSignals, prevEvery := loopSignals, runEvery
	loopSignals = func() (<-chan os.Signal, func()) { return sig, func() {} }
	runEvery = 5 * time.Millisecond
	t.Cleanup(func() { loopSignals, runEvery = prevSignals, prevEvery })
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	bot, _, err := e.bot("g")
	if err != nil {
		t.Fatal(err)
	}
	var rt store.Runtime
	_ = e.st.View(func(s *store.State) error { rt = s.Runtimes["g"]; return nil })
	lock, err := live.TryLock(home, "g")
	if err != nil {
		t.Fatal(err)
	}
	done = make(chan int, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		code := runLoop(e, &bot, fx, &rt)
		lock.Unlock()
		done <- code
	}()
	t.Cleanup(func() { // a test that failed early still ends its loop
		select {
		case <-finished:
			return
		case sig <- syscall.SIGTERM:
		}
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			t.Error("the loop did not end after the test")
		}
	})
	return home, sig, done
}

// ended waits for the loop to return.
func ended(t *testing.T, done chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not end")
		return 0
	}
}

func savedRuntime(t *testing.T) store.Runtime {
	t.Helper()
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	var rt store.Runtime
	_ = e.st.View(func(s *store.State) error { rt = s.Runtimes["g"]; return nil })
	return rt
}

func countCalls(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// From outside, a live loop ends on a signal only. Files in the cuwan
// folder, named after the bot or not, leave it running.
func TestFilesInTheFolderDoNotEndTheLoop(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	home, sig, done := liveLoop(t, fx)
	for _, name := range []string{"run-g.stop", "run-g.halt", "stop", "g"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("stop\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case code := <-done:
		t.Fatalf("the loop ended (code %d) on files in the cuwan folder", code)
	case <-time.After(150 * time.Millisecond): // 30 steps at 5 ms
	}
	sig <- syscall.SIGTERM
	ended(t, done)
}

// A signal cannot be refused: a person presses Ctrl-C, or the system stops
// the process. The loop then cancels the bot's orders before it returns and
// marks the bot halted, so no order waits on the book unguarded and a
// person decides with `run stop` what happens to the position.
func TestSignalCancelsOrdersAndHalts(t *testing.T) {
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade}
			_, sig, done := liveLoop(t, fx)
			sig <- s
			if code := ended(t, done); code == 0 {
				t.Errorf("exit code 0 after a signal")
			}
			if n := countCalls(fx.calls, "cancel"); n != 5 {
				t.Errorf("cancels %d, want the 5 grid orders: %v", n, fx.calls)
			}
			rt := savedRuntime(t)
			if rt.Status != "halted" || !strings.Contains(rt.Meta["halt_reason"], "signal") {
				t.Errorf("status %q, reason %q", rt.Status, rt.Meta["halt_reason"])
			}
			for _, o := range rt.Orders {
				if o.Status == "open" || o.Status == "pending" {
					t.Errorf("order %s left %s", o.ClientOID, o.Status)
				}
			}
		})
	}
}

// `run stop`, after the person's yes, ends a running loop with a signal,
// takes the lock it lets go and does the rest: it marks the bot stopped,
// and with --flatten closes the bot's own position.
func TestRunStopEndsARunningLoop(t *testing.T) {
	for _, flatten := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "flatten"}[flatten], func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, fillBuys: flatten}
			_, sig, done := liveLoop(t, fx)
			signalled := 0
			prev, prevWait := signalLoop, stopWait
			stopWait = 3 * time.Second
			signalLoop = func(pid int) error {
				if pid != os.Getpid() {
					t.Errorf("signalled process %d, the loop is %d", pid, os.Getpid())
				}
				signalled++
				sig <- syscall.SIGTERM
				ended(t, done) // the loop has let go before `run stop` looks again
				return nil
			}
			t.Cleanup(func() { signalLoop, stopWait = prev, prevWait })
			e, err := newEnv()
			if err != nil {
				t.Fatal(err)
			}
			if code := stop(e, "g", flatten); code != 0 {
				t.Fatalf("run stop: code %d", code)
			}
			if signalled != 1 {
				t.Errorf("signalled %d times", signalled)
			}
			if n := countCalls(fx.calls, "cancel"); n < 3 {
				t.Errorf("cancels %d: %v", n, fx.calls)
			}
			if flatten && (fx.closes != 1 || fx.held != 0) {
				t.Errorf("closes %d, held %g", fx.closes, fx.held)
			}
			if rt := savedRuntime(t); rt.Status != "stopped" {
				t.Errorf("status %q", rt.Status)
			}
		})
	}
}

// With no live loop, `run stop` signals nothing and does the work itself.
func TestRunStopWithoutLoopSignalsNothing(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	prev := signalLoop
	signalLoop = func(int) error { t.Error("signalled with no loop running"); return nil }
	t.Cleanup(func() { signalLoop = prev })
	if code, e := call(t, "run", "stop", "g"); code != 0 {
		t.Fatalf("%+v", e)
	}
}
