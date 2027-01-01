package cli

import (
	"encoding/json"
	"errors"
	"io"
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
// lock with this process named in it, as `run start` does. The test owns the
// loop's signals; done gets the loop's exit code once the lock is let go.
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
	l, err := e.load("g")
	if err != nil {
		t.Fatal(err)
	}
	bot := l.bot
	var rt store.Runtime
	_ = e.st.View(func(s *store.State) error { rt = s.Runtimes["g"]; return nil })
	lock, err := live.TryLock(home, "g")
	if err != nil {
		t.Fatal(err)
	}
	if err := live.MarkLoop(home, "g"); err != nil {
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

// shownTerms are bot g's terms as the question of `run stop` shows them.
func shownTerms(t *testing.T, e *env) terms {
	t.Helper()
	l, err := e.load("g")
	if err != nil {
		t.Fatal(err)
	}
	return l.terms()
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
	if rt.Status != "halted" || !strings.Contains(reason, "5 orders not cancelled") {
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
			if code := stop(e, "g", flatten, true, shownTerms(t, e), nil); code != 0 {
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

// A lock held with no process ID in it (another `run stop`): `run stop`
// signals nothing, cancels nothing and says to try again in a moment.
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
	if code == 0 || !strings.Contains(env.Error, "another `cuwan run stop`") || !strings.Contains(env.Error, "try again in a moment") {
		t.Fatalf("%d %+v", code, env)
	}
	if len(fx.calls) != 0 {
		t.Errorf("touched the account: %v", fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q", rt.Status)
	}
}

// `run stop` reaches a `run start` that still places the grid: the start
// names its process in the bot's lock as soon as it catches the signals.
// The stop signals it at once, the placing ends between two orders, the
// halt cancels what was placed, and the stop then marks the bot stopped.
func TestRunStopReachesAStartPlacingTheGrid(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	setup(t, fx)
	asPerson(t, "y")
	sig := ownSignals(t)
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	signalled, started := make(chan int, 1), make(chan struct{})
	prev, prevWait := signalLoop, stopWait
	stopWait = 3 * time.Second
	signalLoop = func(pid int) error {
		sig <- syscall.SIGTERM
		signalled <- pid
		<-started // the start has let go of the lock before the stop goes on
		return nil
	}
	t.Cleanup(func() { signalLoop, stopWait = prev, prevWait })
	stopped := make(chan int, 1)
	fx.onPlace = func(n int) {
		if n != 2 {
			return
		}
		shown := shownTerms(t, e)
		go func() { stopped <- stop(e, "g", false, true, shown, nil) }()
		select {
		case pid := <-signalled:
			if pid != os.Getpid() {
				t.Errorf("signalled process %d, the start is %d", pid, os.Getpid())
			}
		case <-time.After(2 * time.Second):
			t.Error("`run stop` did not signal the start while it placed the grid")
		}
	}
	code, _ := call(t, "run", "start", "g")
	close(started)
	if code == 0 {
		t.Error("exit code 0 after `run stop` ended the start")
	}
	select {
	case c := <-stopped:
		if c != 0 {
			t.Errorf("run stop: code %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("`run stop` did not end")
	}
	if p, c := countCalls(fx.calls, "place"), countCalls(fx.calls, "cancel"); p != 2 || c != 2 {
		t.Errorf("placed %d, cancelled %d, want 2 and 2: %v", p, c, fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "stopped" {
		t.Errorf("status %q", rt.Status)
	}
}

// runningRuntime saves a running runtime of bot g with one open order, as
// a loop that died leaves it for `run start` to resume.
func runningRuntime(t *testing.T) {
	t.Helper()
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"},
			Orders: []store.Order{{ClientOID: "old", ExchangeID: "old", Status: "pending"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A resume that fails halts the bot: its orders are cancelled, it is
// marked halted and a person is told, also when a signal came meanwhile.
// Before, `run start` ended with an error and left the orders unwatched.
func TestResumeThatFailsHalts(t *testing.T) {
	for _, withSignal := range []bool{false, true} {
		t.Run(map[bool]string{false: "no signal", true: "signal"}[withSignal], func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true, badReads: 1}
			setup(t, fx)
			asPerson(t, "y")
			runningRuntime(t)
			sig := ownSignals(t)
			if withSignal {
				sig <- syscall.SIGTERM
			}
			code, env := call(t, "run", "start", "g")
			if code == 0 {
				t.Fatalf("exit code 0: %+v", env)
			}
			if n := countCalls(fx.calls, "cancel"); n != 1 {
				t.Errorf("cancels %d, want the 1 order of the run: %v", n, fx.calls)
			}
			rt := savedRuntime(t)
			reason := rt.Meta["halt_reason"]
			if rt.Status != "halted" || !strings.Contains(reason, "resume") || strings.Contains(reason, "signal") != withSignal {
				t.Errorf("status %q, reason %q", rt.Status, reason)
			}
			if o := rt.Orders[0]; o.Status == "open" || o.Status == "pending" {
				t.Errorf("order %s left %s", o.ClientOID, o.Status)
			}
		})
	}
}

// An audit write that fails after the grid is placed, or after a run is
// resumed, halts the bot: no exit of `run start` leaves orders open
// without a halt and an alert.
func TestAuditFailureWithOrdersOpenHalts(t *testing.T) {
	for _, c := range []struct {
		name    string
		resume  bool
		command string
		cancels int
	}{
		{"start", false, "run.start", 5},
		{"resume", true, "run.resume", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true}
			setup(t, fx)
			asPerson(t, "y")
			if c.resume {
				runningRuntime(t)
			}
			prev := appendAudit
			appendAudit = func(s *store.State, rec map[string]any) error {
				if rec["command"] == c.command {
					return errors.New("fake: the disk is full")
				}
				return prev(s, rec)
			}
			t.Cleanup(func() { appendAudit = prev })
			code, env := call(t, "run", "start", "g")
			if code == 0 {
				t.Fatalf("exit code 0: %+v", env)
			}
			if n := countCalls(fx.calls, "cancel"); n != c.cancels {
				t.Errorf("cancels %d, want %d: %v", n, c.cancels, fx.calls)
			}
			rt := savedRuntime(t)
			if rt.Status != "halted" || !strings.Contains(rt.Meta["halt_reason"], "audit") {
				t.Errorf("status %q, reason %q", rt.Status, rt.Meta["halt_reason"])
			}
		})
	}
}

// When the cuwan folder cannot be written once the grid is placed, the
// halt still cancels every order of the bot. It cannot store the halted
// status, so `run status` still says running: the alert says so and sends
// the person to the exchange.
func TestHaltWithAFolderThatCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	fx := &fakeEx{perms: permsTrade, book: true}
	home := setup(t, fx)
	asPerson(t, "y")
	prev := appendAudit
	appendAudit = func(s *store.State, rec map[string]any) error {
		if rec["command"] != "run.start" {
			return prev(s, rec)
		}
		if err := os.Chmod(home, 0o500); err != nil {
			t.Fatal(err)
		}
		return errors.New("fake: the disk is full")
	}
	t.Cleanup(func() { appendAudit = prev; _ = os.Chmod(home, 0o700) })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	code, env := call(t, "run", "start", "g")
	os.Stderr = stderr
	_ = w.Close()
	said, _ := io.ReadAll(r)
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if code == 0 {
		t.Fatalf("exit code 0: %+v", env)
	}
	if n := countCalls(fx.calls, "cancel"); n != 5 {
		t.Errorf("cancels %d, want all 5 grid orders: %v", n, fx.calls)
	}
	for _, text := range []string{env.Error, string(said)} {
		for _, say := range []string{"not recorded", "halted status could not be saved", "may still show it running", "on the exchange"} {
			if !strings.Contains(text, say) {
				t.Errorf("%q does not say %q", text, say)
			}
		}
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q: the folder could not be written, so it cannot have changed", rt.Status)
	}
}

// When `run start` cannot write its process ID into the bot's lock, `run
// stop` could not reach it: it refuses before it places or cancels
// anything, and stores no runtime.
func TestRunStartRefusesWhenItCannotWriteItsProcessID(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	setup(t, fx)
	asPerson(t, "y")
	prev := markLoop
	markLoop = func(string, string) error { return errors.New("fake: the disk is full") }
	t.Cleanup(func() { markLoop = prev })
	code, env := call(t, "run", "start", "g")
	if code == 0 || !strings.Contains(env.Error, "process's ID") || !strings.Contains(env.Error, "nothing was placed or cancelled") {
		t.Fatalf("exit %d: %+v", code, env)
	}
	for _, c := range []string{"place", "cancel", "leverage"} {
		if n := countCalls(fx.calls, c); n != 0 {
			t.Errorf("%d %s calls after the refusal: %v", n, c, fx.calls)
		}
	}
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.View(func(s *store.State) error {
		if rt, ok := s.Runtimes["g"]; ok {
			t.Errorf("a runtime was stored: %+v", rt)
		}
		return nil
	})
}

// stopOutput runs `run stop` on env e and returns its exit code, its error
// and the alert it wrote.
func stopOutput(t *testing.T, e *env, flatten bool) (code int, msg, alert string) {
	t.Helper()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = ow, ew
	code = stop(e, "g", flatten, true, shownTerms(t, e), nil)
	os.Stdout, os.Stderr = stdout, stderr
	_ = ow.Close()
	_ = ew.Close()
	said, _ := io.ReadAll(or)
	warned, _ := io.ReadAll(er)
	var env struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(said, &env); err != nil {
		t.Fatalf("not a JSON envelope: %q", said)
	}
	return code, env.Error, string(warned)
}

// segment returns the part of msg after label, up to the next "; ".
func segment(msg, label string) string {
	_, after, ok := strings.Cut(msg, label)
	if !ok {
		return ""
	}
	part, _, _ := strings.Cut(after, "; ")
	return part
}

// With a cuwan folder that cannot be written, `run stop` still cancels
// every order of the bot, also when one of them is pending (placed, its
// answer not yet stored). It cannot record the cancels or the stop, and
// says which orders it cancelled, which it did not, and to check the
// exchange. With --flatten it does not close the position: a close order
// is recorded before it is sent.
func TestRunStopWithAFolderThatCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	for _, c := range []struct {
		name                                   string
		pending, flatten, refuse, gone, filled bool
	}{
		{name: "cancel"},
		{name: "cancel with a pending order", pending: true},
		{name: "cancel with a refused cancel", refuse: true},
		{name: "cancel with an order the venue no longer finds", gone: true},
		{name: "cancel with an order that filled", filled: true},
		{name: "flatten", flatten: true},
		{name: "flatten with a pending order", pending: true, flatten: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true, fillBuys: c.flatten}
			home := setup(t, fx)
			asPerson(t, "y")
			if code, env := call(t, "run", "start", "g"); code != 0 {
				t.Fatalf("start: %+v", env)
			}
			e, err := newEnv()
			if err != nil {
				t.Fatal(err)
			}
			if c.pending {
				if err := e.st.Update(func(s *store.State) error {
					rt := s.Runtimes["g"]
					last := len(rt.Orders) - 1
					rt.Orders[last].Status, rt.Orders[last].ExchangeID = "pending", ""
					s.Runtimes["g"] = rt
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			var onBook []string
			for _, o := range savedRuntime(t).Orders {
				if o.Status == "open" || o.Status == "pending" {
					onBook = append(onBook, o.ClientOID)
				}
			}
			if c.refuse {
				fx.refuse = onBook[0]
			}
			if c.gone { // an old order: a fresh one that is not found may have filled
				fx.gone = onBook[0]
				changeStore(t, func(s *store.State) {
					rt := s.Runtimes["g"]
					for i := range rt.Orders {
						rt.Orders[i].SentAt = time.Now().Add(-time.Hour)
					}
					s.Runtimes["g"] = rt
				})
			}
			if c.filled {
				fx.done = onBook[0]
			}
			fx.calls = nil
			if err := os.Chmod(home, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
			code, msg, alert := stopOutput(t, e, c.flatten)
			if err := os.Chmod(home, 0o700); err != nil {
				t.Fatal(err)
			}
			if code == 0 {
				t.Fatalf("exit code 0: %q", msg)
			}
			if n := countCalls(fx.calls, "cancel"); n < len(onBook) {
				t.Errorf("cancels %d, want every one of the %d orders on the book: %v", n, len(onBook), fx.calls)
			}
			cancelled, left := segment(msg, "cancelled on the exchange: "), segment(msg, "not cancelled: ")
			notFound, filled := segment(msg, "not found on the exchange (state not known): "), segment(msg, "filled before its cancel: ")
			for _, cid := range onBook {
				switch {
				case cid == fx.gone:
					if !strings.Contains(notFound, cid) || strings.Contains(cancelled, cid) {
						t.Errorf("%s, which the venue no longer finds, is not named as not found: %q", cid, msg)
					}
				case cid == fx.done:
					if !strings.Contains(filled, cid) || strings.Contains(cancelled, cid) {
						t.Errorf("%s, which filled, is not named as filled: %q", cid, msg)
					}
				case cid == fx.refuse:
					if fx.canceled[cid] || !strings.Contains(left, cid) || !strings.Contains(left, "refused the cancel") || strings.Contains(cancelled, cid) {
						t.Errorf("refused %s: cancelled %v, error %q", cid, fx.canceled[cid], msg)
					}
				case !fx.canceled[cid]:
					t.Errorf("%s is still on the book", cid)
				case !strings.Contains(cancelled, cid):
					t.Errorf("the error does not name %s as cancelled: %q", cid, msg)
				}
			}
			if !c.refuse && strings.Contains(msg, "not cancelled") {
				t.Errorf("every order was cancelled, the error says otherwise: %q", msg)
			}
			says := []string{"could not record this stop", "permission denied", "may still show the bot running", "on the exchange"}
			if c.flatten {
				says = append(says, "position of 0.02 is not closed", "records a close order before it sends it")
				if fx.closes != 0 {
					t.Errorf("%d closes sent with nothing to record them", fx.closes)
				}
			}
			for _, text := range []string{msg, alert} {
				for _, say := range says {
					if !strings.Contains(text, say) {
						t.Errorf("%q does not say %q", text, say)
					}
				}
				if strings.Contains(text, "left as is") {
					t.Errorf("%q says the bot was left as is", text)
				}
			}
			if rt := savedRuntime(t); rt.Status != "running" {
				t.Errorf("status %q: the folder could not be written, so it cannot have changed", rt.Status)
			}
		})
	}
}
