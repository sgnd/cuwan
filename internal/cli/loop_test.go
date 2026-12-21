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
	sig = ownSignals(t)
	prevEvery := runEvery
	runEvery = 5 * time.Millisecond
	t.Cleanup(func() { runEvery = prevEvery })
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
		code := runLoop(e, &bot, fx, &rt, sig)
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

// ownSignals hands the signals cuwan catches to the test, so no test sends
// a real signal to its own process.
func ownSignals(t *testing.T) chan os.Signal {
	t.Helper()
	sig := make(chan os.Signal, 1)
	prev := loopSignals
	loopSignals = func() (<-chan os.Signal, func()) { return sig, func() {} }
	t.Cleanup(func() { loopSignals = prev })
	return sig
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
// marks the bot halted, so no order waits on the book unwatched and a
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

// A halt waits for the venue at most haltWait. A venue that never answers
// a cancel still lets the loop end: the bot is halted, and the reason names
// every order that was not cancelled.
func TestHaltGivesUpOnAVenueThatDoesNotAnswer(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	_, sig, done := liveLoop(t, fx)
	hang, prevWait := make(chan struct{}), haltWait
	t.Cleanup(func() { close(hang); haltWait = prevWait })
	haltWait = 50 * time.Millisecond
	fx.hang = hang
	sig <- syscall.SIGTERM
	if code := ended(t, done); code == 0 {
		t.Error("exit code 0 after a signal")
	}
	rt := savedRuntime(t)
	reason := rt.Meta["halt_reason"]
	if rt.Status != "halted" || !strings.Contains(reason, "cancelling also failed") {
		t.Fatalf("status %q, reason %q", rt.Status, reason)
	}
	if len(rt.Orders) != 5 {
		t.Fatalf("%d orders, want the 5 grid orders", len(rt.Orders))
	}
	for _, o := range rt.Orders {
		if !strings.Contains(reason, o.ClientOID) {
			t.Errorf("the reason does not name %s: %q", o.ClientOID, reason)
		}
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

// haltedBySignal checks that `run start` ended with an error and left the
// bot halted by a signal, with none of its orders open.
func haltedBySignal(t *testing.T, code int) {
	t.Helper()
	if code == 0 {
		t.Error("exit code 0 after a signal")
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
}

// The signals are caught from the moment `run start` holds the bot's lock.
// Ctrl-C while it places the grid stops the placing, cancels the orders
// placed so far and halts the bot, as it does once the loop runs.
func TestSignalWhilePlacingTheGridHalts(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	setup(t, fx)
	asPerson(t, "y")
	sig := ownSignals(t)
	fx.onPlace = func(n int) {
		if n == 2 {
			sig <- syscall.SIGINT
		}
	}
	code, _ := call(t, "run", "start", "g")
	haltedBySignal(t, code)
	if p, c := countCalls(fx.calls, "place"), countCalls(fx.calls, "cancel"); p != 2 || c != 2 {
		t.Errorf("placed %d, cancelled %d, want 2 and 2: %v", p, c, fx.calls)
	}
}

// A signal before the loop runs also halts a run that `run start` resumes:
// the orders it found again are cancelled.
func TestSignalWhileResumingHalts(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	setup(t, fx)
	asPerson(t, "y")
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"},
			Orders: []store.Order{{ClientOID: "old", ExchangeID: "old", Status: "open"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sig := ownSignals(t)
	sig <- syscall.SIGTERM
	code, _ := call(t, "run", "start", "g")
	haltedBySignal(t, code)
	if p, c := countCalls(fx.calls, "place"), countCalls(fx.calls, "cancel"); p != 0 || c != 1 {
		t.Errorf("placed %d, cancelled %d, want 0 and 1: %v", p, c, fx.calls)
	}
}

// A lock held with no process ID in it (a loop still starting, or another
// `run stop`): `run stop` signals nothing, cancels nothing and says to try
// again in a moment.
func TestRunStopOnALockWithoutALoopSaysTryAgain(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	home := setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	lock, err := live.TryLock(home, "g")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	prev, prevWait := signalLoop, stopWait
	signalLoop = func(int) error { t.Error("signalled with no process ID in the lock"); return nil }
	stopWait = 200 * time.Millisecond
	t.Cleanup(func() { signalLoop, stopWait = prev, prevWait })
	fx.calls = nil
	code, env := call(t, "run", "stop", "g")
	if code == 0 || !strings.Contains(env.Error, "may still be starting") || !strings.Contains(env.Error, "try again in a moment") {
		t.Fatalf("%d %+v", code, env)
	}
	if len(fx.calls) != 0 {
		t.Errorf("touched the account: %v", fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q", rt.Status)
	}
}
