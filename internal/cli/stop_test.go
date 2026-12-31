package cli

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/store"
)

// needsPerson starts the answer an agent gets when `run stop g` asks.
const needsPerson = "NEEDS_PERSON: a person runs this: cuwan run stop g\n"

// noExchange makes every exchange fail to open, as a stored key in the
// wrong form does.
func noExchange(t *testing.T) {
	t.Helper()
	prev := openDriver
	openDriver = func(exchangex.Config) (exchangex.Exchange, error) {
		return nil, errors.New("fake: the exchange cannot be opened")
	}
	t.Cleanup(func() { openDriver = prev })
}

// lastOrder is the client order ID of the last order of bot g's run.
func lastOrder(t *testing.T) string {
	t.Helper()
	rt := savedRuntime(t)
	if len(rt.Orders) != 5 {
		t.Fatalf("%d orders, want the 5 grid orders", len(rt.Orders))
	}
	return rt.Orders[4].ClientOID
}

// A run holds a position when its recorded fills do not cancel out, long or
// short, and when that cannot be known.
func TestHoldsPosition(t *testing.T) {
	order := func(side, status string, filled float64) store.Order {
		return store.Order{Side: side, Status: status, Filled: filled}
	}
	buy, sell := exchangex.SideBuy, exchangex.SideSell
	for name, c := range map[string]struct {
		orders []store.Order
		want   bool
	}{
		"no orders":         {nil, false},
		"open, no fill":     {[]store.Order{order(buy, live.StatusOpen, 0)}, false},
		"long":              {[]store.Order{order(buy, live.StatusFilled, 0.01)}, true},
		"short":             {[]store.Order{order(sell, live.StatusFilled, 0.01)}, true},
		"bought and sold":   {[]store.Order{order(buy, live.StatusFilled, 0.01), order(sell, live.StatusFilled, 0.01)}, false},
		"the smallest size": {[]store.Order{order(buy, live.StatusFilled, live.Eps)}, true},
		"under that size":   {[]store.Order{order(buy, live.StatusFilled, live.Eps/2)}, false},
		"pending":           {[]store.Order{order(buy, live.StatusPending, 0)}, true},
		"unknown":           {[]store.Order{order(buy, live.StatusUnknown, 0)}, true},
		"not a number":      {[]store.Order{order(buy, live.StatusFilled, math.NaN())}, true},
		"infinite long":     {[]store.Order{order(buy, live.StatusFilled, math.Inf(1))}, true},
		"infinite short":    {[]store.Order{order(sell, live.StatusFilled, math.Inf(1))}, true},
	} {
		if got := holdsPosition(&store.Runtime{Orders: c.orders}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Any fill on the exchange that the run has not recorded makes a plain stop
// ask: a part of an order that is still open, and an order the venue calls
// filled without saying how much. It is found on the last order too, and on
// the only one still open.
func TestPlainStopAsksOnEveryKindOfNewFill(t *testing.T) {
	for name, fill := range map[string]func(t *testing.T, fx *fakeEx, cid string){
		"a part":          func(_ *testing.T, fx *fakeEx, cid string) { fx.part = map[string]float64{cid: 0.004} },
		"filled, no size": func(_ *testing.T, fx *fakeEx, cid string) { fx.done, fx.noSize = cid, true },
		"the only open order": func(t *testing.T, fx *fakeEx, cid string) {
			fx.done = cid
			changeStore(t, func(s *store.State) {
				rt := s.Runtimes["g"]
				for i := range rt.Orders[:4] {
					rt.Orders[i].Status = live.StatusCanceled
				}
				s.Runtimes["g"] = rt
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true}
			startedRun(t, fx)
			fill(t, fx, lastOrder(t))
			code, e, asked := asAgent(t, "run", "stop", "g")
			if code == 0 || asked || !strings.HasPrefix(e.Error, needsPerson) {
				t.Errorf("%d asked=%v %+v", code, asked, e)
			}
			noOrderSent(t, fx, name)
			if rt := savedRuntime(t); rt.Status != "running" {
				t.Errorf("status %q", rt.Status)
			}
		})
	}
}

// Fills the run has recorded already are not new. A run that sold what it
// bought holds no position, so a plain stop asks no one, also while one of
// its orders is filled in part. It asks the venue about the open order only,
// by its symbol and both its IDs.
func TestPlainStopWithRecordedFillsThatCancelOut(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true, done: "b", part: map[string]float64{"s": 0.01}}
	setup(t, fx)
	changeStore(t, func(s *store.State) {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"}, Orders: []store.Order{
			{ClientOID: "b", ExchangeID: "6", Side: exchangex.SideBuy, Qty: 0.01, Filled: 0.01, Status: live.StatusFilled},
			{ClientOID: "s", ExchangeID: "7", Side: exchangex.SideSell, Qty: 0.02, Filled: 0.01, Status: live.StatusOpen},
		}}
	})
	var reads []string
	fx.onStatus = func(symbol, id, cid string) { reads = append(reads, symbol+" "+id+" "+cid) }
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code != 0 || asked || data(e)["net"] != 0.0 {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	if len(reads) == 0 {
		t.Fatal("the venue was not asked about the open order")
	}
	for _, r := range reads {
		if r != "BTCUSDT 7 s" {
			t.Errorf("asked the venue about %q", r)
		}
	}
	if n := countCalls(fx.calls, "cancel"); n != 1 || fx.closes != 0 {
		t.Errorf("cancels %d closes %d", n, fx.closes)
	}
	if rt := savedRuntime(t); rt.Status != "stopped" {
		t.Errorf("status %q", rt.Status)
	}
}

// When the exchange cannot be opened, nobody knows whether an open order
// filled: a plain stop asks, and nothing changes.
func TestPlainStopAsksWhenTheExchangeCannotBeOpened(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	noExchange(t)
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code == 0 || asked || !strings.HasPrefix(e.Error, needsPerson) {
		t.Errorf("%d asked=%v %+v", code, asked, e)
	}
	noOrderSent(t, fx, "stop")
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q", rt.Status)
	}
}

// A bot with no order on the exchange has nothing to read there: a plain
// stop answers also when the exchange cannot be opened.
func TestPlainStopWithoutOrdersOpensNoExchange(t *testing.T) {
	setup(t, &fakeEx{})
	noExchange(t)
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code != 0 || asked || data(e)["name"] != "g" {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
}

// An order can fill after the first look and before the stop holds the
// bot's lock. The stop looks again under the lock, stops there and hands
// the person both commands, each naming the bot as the shell reads it. The
// next stop asks.
func TestPlainStopLooksAgainUnderTheLock(t *testing.T) {
	for name, word := range map[string]string{"g": "g", "g x$(y)": "'g x$(y)'"} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true}
			setup(t, fx)
			changeStore(t, func(s *store.State) { b := s.Bots["g"]; b.Name = name; s.Bots[name] = b })
			asPerson(t, "y")
			if code, e := call(t, "run", "start", name); code != 0 {
				t.Fatalf("start: %+v", e)
			}
			fx.calls = nil
			reads := 0
			fx.onStatus = func(_, _, cid string) {
				reads++
				if reads == len(fx.orders)+1 { // the first look read each order once
					fx.done = cid
				}
			}
			code, e, asked := asAgent(t, "run", "stop", name)
			if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: bot "+name+" now holds a position") {
				t.Fatalf("%d asked=%v %+v", code, asked, e)
			}
			for _, command := range []string{"`cuwan run stop " + word + "`", "`cuwan run stop " + word + " --flatten`"} {
				if !strings.Contains(e.Error, command) {
					t.Errorf("the answer does not hold %s: %s", command, e.Error)
				}
			}
			noOrderSent(t, fx, "stop")
			if _, e := call(t, "run", "status", name); data(e)["status"] != "running" {
				t.Errorf("%+v", e)
			}
			code, e, asked = asAgent(t, "run", "stop", name)
			if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: a person runs this: cuwan run stop "+word+"\n") {
				t.Errorf("the next stop: %d asked=%v %+v", code, asked, e)
			}
		})
	}
}

// An order can also fill while the loop halts for the stop. The halt records
// that fill, so a stop without a person's yes ends there: the bot stays
// halted and a person decides about the position.
func TestPlainStopKeepsAFillOfTheHalt(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	fx.onCancel = func(cid string) {
		if fx.done == "" { // the first order fills right before its cancel
			fx.done = cid
		}
	}
	_, sig, done := liveLoop(t, fx)
	prev, prevWait := signalLoop, stopWait
	stopWait = 3 * time.Second
	signalLoop = func(int) error {
		sig <- syscall.SIGTERM
		ended(t, done) // the loop has let go before `run stop` looks again
		return nil
	}
	t.Cleanup(func() { signalLoop, stopWait = prev, prevWait })
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if code := stop(e, "g", false, false, shownTerms(t, e), nil); code == 0 {
		t.Error("the stop went ahead without a person's yes")
	}
	if n := countCalls(fx.calls, "cancel"); n != 5 || fx.closes != 0 {
		t.Errorf("cancels %d, want the 5 of the halt; closes %d", n, fx.closes)
	}
	rt := savedRuntime(t)
	if live.NetSize(&rt) == 0 {
		t.Error("the halt did not record the fill")
	}
	if rt.Status != "halted" || strings.Contains(rt.Meta["halt_reason"], "filled while a stop") {
		t.Errorf("status %q, reason %q; want the loop's own halt", rt.Status, rt.Meta["halt_reason"])
	}
}

// With no loop running, as after a crash, the stop itself cancels the
// orders, and one can fill right before its cancel. The stop then ends with
// the bot halted, not stopped, so a person can still close the position. The
// halt keeps what the run knows of itself, stands in the audit log and
// alerts.
func TestPlainStopKeepsAFillOfItsOwnCancel(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	fx.onCancel = func(cid string) {
		if fx.done == "" {
			fx.done, fx.held = cid, fx.orders[cid].Qty // the venue holds what it filled
		}
	}
	before := savedRuntime(t).Meta
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	code, e, asked := asAgent(t, "run", "stop", "g")
	os.Stderr = stderr
	_ = w.Close()
	said, _ := io.ReadAll(r)
	if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: bot g now holds a position") {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	rt := savedRuntime(t)
	if rt.Status != "halted" || rt.Meta["halt_reason"] == "" || live.NetSize(&rt) == 0 {
		t.Errorf("status %q, reason %q, net %v", rt.Status, rt.Meta["halt_reason"], live.NetSize(&rt))
	}
	for _, key := range []string{"run_id", "plan"} {
		if before[key] == "" || rt.Meta[key] != before[key] {
			t.Errorf("%s is %q after the halt, was %q", key, rt.Meta[key], before[key])
		}
	}
	if !strings.Contains(string(said), "ALERT [g]: HALTED: "+rt.Meta["halt_reason"]) || !strings.Contains(string(said), "holds a position") {
		t.Errorf("the alert says %q", said)
	}
	if got := haltReasons(t); len(got) != 1 || got[0] != rt.Meta["halt_reason"] {
		t.Errorf("halts in the audit log: %q, want one with the reason %q", got, rt.Meta["halt_reason"])
	}
	asPerson(t, "y")
	if code, e := call(t, "run", "stop", "g", "--flatten"); code != 0 {
		t.Fatalf("the close after it: %d %+v", code, e)
	}
	if rt := savedRuntime(t); fx.closes == 0 || rt.Status != "stopped" {
		t.Errorf("closes %d, status %q", fx.closes, rt.Status)
	}
}

// haltReasons are the reasons of bot g's halts in the audit log.
func haltReasons(t *testing.T) []string {
	t.Helper()
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	if err := e.st.View(func(s *store.State) error {
		for _, entry := range s.Audit {
			var rec struct{ Command, Bot, Reason string }
			if err := json.Unmarshal(entry.Data, &rec); err != nil {
				return err
			}
			if rec.Command == "run.halt" && rec.Bot == "g" {
				reasons = append(reasons, rec.Reason)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return reasons
}

// A `run stop --flatten` that leaves an order on the exchange is a failure
// also when it closed the position: it exits with an error that names the
// order, alerts, and does not mark the bot stopped.
func TestFlattenStopFailsWhenAnOrderIsLeft(t *testing.T) {
	fx := startedWithPosition(t)
	fx.refuse = lastOrder(t)
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	code, msg, alert := stopOutput(t, e, true)
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	for _, say := range []string{"flatten: ", fx.refuse, "not marked stopped", "check your position and balance"} {
		if !strings.Contains(msg, say) {
			t.Errorf("the error %q does not say %q", msg, say)
		}
	}
	if !strings.Contains(alert, "flatten failed: ") || !strings.Contains(alert, fx.refuse) {
		t.Errorf("the alert says %q", alert)
	}
	if rt := savedRuntime(t); fx.closes != 1 || rt.Status != "running" || live.NetSize(&rt) != 0 {
		t.Errorf("closes %d, status %q, net %v; want one close and a bot still running", fx.closes, rt.Status, live.NetSize(&rt))
	}
}

// A plain stop that asks no one says in its answer that the run started with
// another key, and says nothing of it for a run that did not change.
func TestPlainStopAnswerWarnsOfAnotherKey(t *testing.T) {
	for name, change := range map[string]func(s *store.State){
		"another key": changes["key replaced"], "the same key": func(*store.State) {},
	} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade}
			startedRun(t, fx)
			changeStore(t, change)
			code, e, asked := asAgent(t, "run", "stop", "g")
			if code != 0 || asked {
				t.Fatalf("%d asked=%v %+v", code, asked, e)
			}
			warning, warned := data(e)["warning"].(string)
			if warned != (name == "another key") || warned && !strings.Contains(warning, "started with other settings or another key") {
				t.Errorf("warned=%v %q", warned, warning)
			}
		})
	}
}

// The question of --flatten says it closes the position, never that the
// position stays open.
func TestFlattenQuestionClosesThePosition(t *testing.T) {
	startedWithPosition(t)
	code, _, q := askedAtMac(t, false, "run", "stop", "g", "--flatten")
	if code == 0 || !strings.Contains(q, "close its position at the market price") || strings.Contains(q, "stays open") {
		t.Errorf("%d question %q", code, q)
	}
}

// forgotten makes the venue no longer find the last order of bot g, sent
// long ago, and returns its client order ID.
func forgotten(t *testing.T, fx *fakeEx) string {
	t.Helper()
	changeStore(t, func(s *store.State) {
		rt := s.Runtimes["g"]
		for i := range rt.Orders {
			rt.Orders[i].SentAt = time.Now().Add(-time.Hour)
		}
		s.Runtimes["g"] = rt
	})
	fx.gone = lastOrder(t)
	return fx.gone
}

// saysNotFound checks that text names the order the venue does not find, says
// that nobody knows its state, and tells the person what to check.
func saysNotFound(t *testing.T, text, cid string) {
	t.Helper()
	want := "the exchange does not find " + cid + ", so its state is not known; check your position and balance on the exchange"
	if !strings.Contains(text, want) {
		t.Errorf("%q does not say %q", text, want)
	}
}

// An old order the venue does not find does not keep a bot from stopping,
// but the stop is never silent about it: it fails and names the order. The
// next stop has nothing left to do.
func TestStopNamesAnOrderTheVenueDoesNotFind(t *testing.T) {
	for _, flags := range [][]string{nil, {"--flatten"}} {
		t.Run("stop "+strings.Join(flags, " "), func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true}
			startedRun(t, fx)
			cid := forgotten(t, fx)
			asPerson(t, "y")
			stop := append([]string{"run", "stop", "g"}, flags...)
			code, e := call(t, stop...)
			if code == 0 || !strings.HasPrefix(e.Error, "stopped g") {
				t.Errorf("%d %+v", code, e)
			}
			saysNotFound(t, e.Error, cid)
			if rt := savedRuntime(t); rt.Status != "stopped" {
				t.Errorf("status %q", rt.Status)
			}
			if code, e := call(t, stop...); code != 0 {
				t.Errorf("the next stop: %d %+v", code, e)
			}
		})
	}
}

// The loop's own halt can be the one that no longer finds the order. The stop
// that ended the loop still names it, as the loop's answer stands in another
// terminal.
func TestStopNamesAnOrderTheLoopNoLongerFinds(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	_, sig, done := liveLoop(t, fx)
	cid := lastOrder(t)
	prev, prevWait := signalLoop, stopWait
	stopWait = 3 * time.Second
	signalLoop = func(int) error {
		sig <- syscall.SIGTERM
		ended(t, done)
		changeStore(t, func(s *store.State) { // as the halt records an old order that is not found
			rt := s.Runtimes["g"]
			rt.Orders[4].Status = live.StatusFailed
			s.Runtimes["g"] = rt
		})
		return nil
	}
	t.Cleanup(func() { signalLoop, stopWait = prev, prevWait })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	code := runStop([]string{"g"}) // its baseline is from before the loop's halt
	os.Stdout = stdout
	_ = w.Close()
	said, _ := io.ReadAll(r) // the loop runs in this process, so its answer comes first
	if code == 0 {
		t.Error("exit code 0")
	}
	_, answer, found := strings.Cut(string(said), `"command":"run.stop"`)
	if !found {
		t.Fatalf("no answer of the stop: %q", said)
	}
	saysNotFound(t, answer, cid)
}

// An order the venue refused never existed, so no answer calls its state
// unknown.
func TestLostOrdersLeavesOutARefusedOne(t *testing.T) {
	rt := &store.Runtime{Orders: []store.Order{
		{ClientOID: "refused", Status: live.StatusFailed, Refused: true},
		{ClientOID: "before", Status: live.StatusFailed},
		{ClientOID: "lost", Status: live.StatusFailed},
		{ClientOID: "open", Status: live.StatusOpen},
	}}
	got := lostOrders(rt, map[string]bool{"before": true})
	if !strings.Contains(got, "does not find lost,") {
		t.Errorf("%q, want only the order named lost", got)
	}
}

// A close the venue took and whose end is not known is named when the
// folder cannot be written, so nobody closes the same size twice by hand.
func TestSentClose(t *testing.T) {
	for name, c := range map[string]struct {
		o    store.Order
		want string
	}{
		"open":       {store.Order{ClientOID: "c", Close: true, ExchangeID: "7", Status: live.StatusOpen}, "c"},
		"unknown":    {store.Order{ClientOID: "c", Close: true, ExchangeID: "7", Status: live.StatusUnknown}, "c"},
		"filled":     {store.Order{ClientOID: "c", Close: true, ExchangeID: "7", Status: live.StatusFilled}, ""},
		"not sent":   {store.Order{ClientOID: "c", Close: true, Status: live.StatusPending}, ""},
		"no answer":  {store.Order{ClientOID: "earlier", Close: true, Status: live.StatusPending}, "earlier"},
		"refused":    {store.Order{ClientOID: "earlier", Close: true, Status: live.StatusPending, Refused: true}, ""},
		"grid order": {store.Order{ClientOID: "c", ExchangeID: "7", Status: live.StatusOpen}, ""},
	} {
		if got := sentClose(&store.Runtime{Orders: []store.Order{c.o}}, []string{"earlier"}); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A stop that fails for another reason names the order too: it is recorded
// as not found, so the next stop no longer asks the venue about it.
func TestFailedStopNamesAnOrderTheVenueDoesNotFind(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	cid := forgotten(t, fx)
	fx.refuse = savedRuntime(t).Orders[0].ClientOID
	asPerson(t, "y")
	code, e := call(t, "run", "stop", "g")
	if code == 0 || !strings.Contains(e.Error, "refused the cancel") {
		t.Errorf("%d %+v", code, e)
	}
	saysNotFound(t, e.Error, cid)
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q", rt.Status)
	}
}

// When the venue does not answer about an order whose send was never
// confirmed, the stop tells the person what to check before a retry.
func TestStopWithAnUnansweredPendingOrderSaysWhatToCheck(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	changeStore(t, func(s *store.State) {
		rt := s.Runtimes["g"]
		rt.Orders[4].Status, rt.Orders[4].ExchangeID = live.StatusPending, ""
		s.Runtimes["g"] = rt
	})
	fx.badReads = 100
	asPerson(t, "y")
	code, e := call(t, "run", "stop", "g")
	if code == 0 || !strings.Contains(e.Error, "check your position and balance on the exchange before you retry") {
		t.Errorf("%d %+v", code, e)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Errorf("status %q", rt.Status)
	}
}

// The live loop is not silent about such an order either, whether it halts
// on a signal or stops by itself when the price leaves the range: it exits
// with an error and alerts, and both name the order.
func TestLoopNamesAnOrderTheVenueDoesNotFind(t *testing.T) {
	for _, exit := range []bool{false, true} {
		t.Run(map[bool]string{false: "signal", true: "exit"}[exit], func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, book: true}
			startedRun(t, fx)
			cid := forgotten(t, fx)
			e, err := newEnv()
			if err != nil {
				t.Fatal(err)
			}
			l, err := e.load("g")
			if err != nil {
				t.Fatal(err)
			}
			sig := make(chan os.Signal, 1)
			prev := runEvery
			t.Cleanup(func() { runEvery = prev })
			runEvery = time.Hour
			if exit {
				runEvery = 5 * time.Millisecond
				l.bot.OnExit, fx.price = "stop", l.bot.Upper*1.01
			} else {
				sig <- syscall.SIGTERM
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, stderr := os.Stdout, os.Stderr
			os.Stdout, os.Stderr = w, w
			code := runLoop(e, &l.bot, fx, &l.rt, sig)
			os.Stdout, os.Stderr = stdout, stderr
			_ = w.Close()
			said, _ := io.ReadAll(r)
			if code == 0 {
				t.Error("exit code 0")
			}
			answers := 0
			for _, line := range strings.Split(strings.TrimSpace(string(said)), "\n") {
				if strings.HasPrefix(line, "cuwan ALERT") && !strings.Contains(line, cid) {
					continue // the alert of the exit itself
				}
				saysNotFound(t, line, cid)
				answers++
			}
			if answers < 2 {
				t.Errorf("want an alert and an answer that name the order: %q", said)
			}
		})
	}
}
