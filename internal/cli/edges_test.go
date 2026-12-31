package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/store"
)

// A halt ends well before a stop gives up waiting for it.
func TestLoopTimes(t *testing.T) {
	if runEvery != 5*time.Second || stopWait != time.Minute || haltWait != 30*time.Second {
		t.Errorf("a step every %v, a stop waits %v, a halt %v; want 5s, 1m0s and 30s", runEvery, stopWait, haltWait)
	}
}

func TestRunStartRefusesBadArguments(t *testing.T) {
	setup(t, &fakeEx{})
	for _, args := range [][]string{{"run", "start"}, {"run", "start", "g", "--nope"}, {"run", "start", "g", "h"}} {
		if code, e := call(t, args...); code != 2 || e.OK {
			t.Errorf("%v: %d %+v", args, code, e)
		}
	}
}

// A bot that cannot run is refused before anyone is asked about it.
func TestRunStartRefusesABotThatDoesNotFitBeforeTheQuestion(t *testing.T) {
	for want, change := range map[string]func(s *store.State){
		"differ only in case": func(s *store.State) { b := s.Bots["g"]; b.Name = "G"; s.Bots["G"] = b },
		"does not fit its exchange": func(s *store.State) {
			x := s.Exchanges["fx"]
			x.Market = exchangex.MarketSpot
			s.Exchanges["fx"] = x
		},
	} {
		fx := &fakeEx{perms: permsTrade}
		setup(t, fx)
		changeStore(t, change)
		code, e, asked := asAgent(t, "run", "start", "g")
		if code != 1 || asked || !strings.Contains(e.Error, want) || strings.Contains(e.Error, "NEEDS_PERSON") {
			t.Errorf("%s: code %d, asked %v, %+v", want, code, asked, e)
		}
		noOrderSent(t, fx, want)
	}
}

// The question names the run's own range when trail moved either end.
func TestRunTermsAndTheRangeLine(t *testing.T) {
	b, x := store.Bot{Name: "g", Lower: 90, Upper: 110, Levels: 5}, store.Exchange{Market: "spot"}
	for shift, want := range map[string][2]float64{"": {0, 0}, "5": {95, 115}, "-5": {85, 105}} {
		got := runTerms(b, x, "k", store.Runtime{Meta: map[string]string{"trail_shift": shift}}, true)
		if got.RunLower != want[0] || got.RunUpper != want[1] {
			t.Errorf("shift %q: %g to %g, want %v", shift, got.RunLower, got.RunUpper, want)
		}
	}
	// A shift too small to change the lower number still moves the upper one, and the other way round.
	b.Lower, b.Upper = 1e17, 1
	if got := runTerms(b, x, "k", store.Runtime{Meta: map[string]string{"trail_shift": "1"}}, true); got.RunUpper != 2 {
		t.Errorf("only the upper end moved: %g to %g", got.RunLower, got.RunUpper)
	}
	b.Lower, b.Upper = 1, 1e17
	if got := runTerms(b, x, "k", store.Runtime{Meta: map[string]string{"trail_shift": "1"}}, true); got.RunLower != 2 {
		t.Errorf("only the lower end moved: %g to %g", got.RunLower, got.RunUpper)
	}
	for _, c := range []struct {
		t     terms
		moved bool
	}{{terms{}, false}, {terms{RunLower: 1}, true}, {terms{RunUpper: 1}, true}} {
		if got := c.t.rangeLine(); strings.Contains(got, "trail moved it") != c.moved {
			t.Errorf("%g to %g: %q", c.t.RunLower, c.t.RunUpper, got)
		}
	}
}

func TestTermsStep(t *testing.T) {
	for levels, want := range map[int]float64{0: 0, 1: 0, 2: 20, 5: 5} {
		if got := (terms{Lower: 90, Upper: 110, Levels: levels}).step(); got != want {
			t.Errorf("%d levels: %g, want %g", levels, got, want)
		}
	}
}

// The line on what the grid can spend: the sum, the margin of a leveraged
// bot, and that trail moves the sum when the size is in the base asset.
func TestSpendLine(t *testing.T) {
	base := terms{Lower: 90, Upper: 110, Levels: 5, OrderSize: 1}
	with := func(change func(*terms)) string { x := base; change(&x); return x.spend() }
	const sum, moves = "most the grid can spend: 500 quote, if every level buys", "; trail moves the range, and this sum with it"
	for name, c := range map[string]struct{ got, want string }{
		"spot":                  {with(func(*terms) {}), sum},
		"futures":               {with(func(x *terms) { x.Futures, x.Leverage = true, 5 }), sum + " (margin about 100 at 5x)"},
		"futures, no leverage":  {with(func(x *terms) { x.Futures = true }), sum},
		"trail":                 {with(func(x *terms) { x.OnExit = live.OnExitTrail }), sum + moves},
		"trail, a quote amount": {with(func(x *terms) { x.OnExit, x.OrderSize, x.QuoteAmount = live.OnExitTrail, 0, 100 }), sum},
		"stop":                  {with(func(x *terms) { x.OnExit = live.OnExitStop }), sum},
		"a moved run":           {with(func(x *terms) { x.RunLower, x.RunUpper = 100, 120 }), strings.Replace(sum, "500", "550", 1)},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", name, c.got, c.want)
		}
	}
}

// The first and last character of each range the shell reads as it is, and
// of each range of marks a person could not see.
func TestShellArgAndBidiEdges(t *testing.T) {
	for _, r := range "azAZ09bB5._-/:@%+=," {
		if s := string(r); shellArg(s) != s {
			t.Errorf("%q is quoted: %s", s, shellArg(s))
		}
	}
	for _, r := range "`{[ ;$*" {
		if s := string(r); shellArg(s) != "'"+s+"'" {
			t.Errorf("%q is written %s", s, shellArg(s))
		}
	}
	for r, want := range map[rune]bool{
		0x061C: true, 0x200E: true, 0x200F: true, 0x202A: true, 0x202E: true, 0x2066: true, 0x2069: true,
		0x200D: false, 0x2010: false, 0x2029: false, 0x202F: false, 0x2065: false, 0x206A: false,
	} {
		if bidi(r) != want {
			t.Errorf("%U: %v, want %v", r, !want, want)
		}
	}
}

// The person is asked at most three times while the price keeps moving, and
// a move of exactly one grid level is not asked about again.
func TestStartAsksAtMostThreeTimes(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	setup(t, fx)
	for i := 0; i < 10; i++ {
		fx.ticks = append(fx.ticks, 100, 200)
	}
	asPerson(t, "y")
	code, e := call(t, "run", "start", "g")
	if code == 0 || !strings.Contains(e.Error, "after each of 3 questions") {
		t.Errorf("%d %+v", code, e)
	}
	noOrderSent(t, fx, "a price that keeps moving")

	l := &loaded{bot: store.Bot{Name: "g", Symbol: "BTCUSDT"}}
	shown := terms{Lower: 90, Upper: 110, Levels: 5}
	fx.ticks = []float64{105, 200}
	if px, err := askToStart(context.Background(), l, shown, fx, 100); err != nil || px != 105 {
		t.Errorf("a move of one level: %g, %v; want 105 without a second question", px, err)
	}
}

// A grid that cannot be placed halts the bot and says why.
func TestStartHaltsWhenTheGridCannotBePlaced(t *testing.T) {
	setup(t, &fakeEx{perms: permsTrade})
	changeStore(t, func(s *store.State) { b := s.Bots["g"]; b.OrderSize = 0; s.Bots["g"] = b })
	asPerson(t, "y")
	code, e := call(t, "run", "start", "g")
	if code == 0 || !strings.Contains(e.Error, "the grid could not be placed: "+live.ErrNoSize.Error()) {
		t.Errorf("%d %+v", code, e)
	}
	if rt := savedRuntime(t); rt.Status != "halted" {
		t.Errorf("status %q", rt.Status)
	}
}

// A dry run lists the orders a start would place: a buy under the price, a
// sell at it and above.
func TestDryRunListsTheGrid(t *testing.T) {
	setup(t, &fakeEx{perms: permsTrade, ticks: []float64{100}})
	_, e := call(t, "run", "start", "g", "--dry-run")
	orders, _ := data(e)["orders"].([]any)
	want := []struct {
		price float64
		side  string
	}{{90, "buy"}, {95, "buy"}, {100, "sell"}, {105, "sell"}, {110, "sell"}}
	if len(orders) != len(want) {
		t.Fatalf("%d orders, want %d: %+v", len(orders), len(want), e)
	}
	for i, w := range want {
		o, _ := orders[i].(map[string]any)
		if o["price"] != w.price || o["side"] != w.side || o["qty"] != 0.01 {
			t.Errorf("order %d: %v, want a %s at %g", i+1, o, w.side, w.price)
		}
	}
}

// silent is a venue whose price reads fail, apart from read number ok.
type silent struct {
	*fakeEx
	reads, ok int
}

func (v *silent) Ticker(ctx context.Context, symbol string) (exchangex.Ticker, error) {
	if v.reads++; v.reads == v.ok {
		return v.fakeEx.Ticker(ctx, symbol)
	}
	return exchangex.Ticker{}, errors.New("fake: no price")
}

// Six failed steps in a row halt the bot. A step that works starts the
// count again.
func TestLoopHaltsAfterSixFailedStepsInARow(t *testing.T) {
	for ok, reads := range map[int]int{0: 6, 4: 10} {
		fx := &fakeEx{perms: permsTrade, book: true}
		startedRun(t, fx)
		e, err := newEnv()
		if err != nil {
			t.Fatal(err)
		}
		l, err := e.load("g")
		if err != nil {
			t.Fatal(err)
		}
		prev := runEvery
		runEvery = time.Millisecond
		t.Cleanup(func() { runEvery = prev })
		v := &silent{fakeEx: fx, ok: ok}
		code, said := output(t, func() int { return runLoop(e, &l.bot, v, &l.rt, make(chan os.Signal)) })
		if code == 0 || v.reads != reads || !strings.Contains(said, "6 failed steps in a row, last: fake: no price") {
			t.Errorf("step %d works: code %d after %d steps, want %d: %s", ok, code, v.reads, reads, said)
		}
		if rt := savedRuntime(t); rt.Status != "halted" {
			t.Errorf("status %q", rt.Status)
		}
	}
}

// output runs f and returns its code with what it wrote to stdout and stderr.
func output(t *testing.T, f func() int) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	code := f()
	os.Stdout, os.Stderr = stdout, stderr
	_ = w.Close()
	said, _ := io.ReadAll(r)
	return code, string(said)
}

// A halt keeps what the run knows of itself, and works for a run that has
// nothing recorded.
func TestHaltKeepsTheRunsRecord(t *testing.T) {
	setup(t, &fakeEx{})
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	for _, meta := range []map[string]string{nil, {"run_id": "abc"}} {
		rt := &store.Runtime{Bot: "g", Status: "running", Meta: meta}
		want := meta["run_id"]
		if code, said := output(t, func() int { return halt(e, &store.Bot{Name: "g"}, &fakeEx{}, rt, "why") }); code == 0 {
			t.Errorf("code 0: %s", said)
		}
		if got := savedRuntime(t); got.Status != "halted" || got.Meta["halt_reason"] != "why" || got.Meta["run_id"] != want {
			t.Errorf("recorded %+v, want run %q halted", got, want)
		}
	}
}

func TestLiveOrders(t *testing.T) {
	rt := &store.Runtime{}
	for _, s := range []string{live.StatusOpen, live.StatusPending, live.StatusUnknown, live.StatusFilled, live.StatusCanceled, live.StatusFailed} {
		rt.Orders = append(rt.Orders, store.Order{ClientOID: s, Status: s})
	}
	if got := strings.Join(liveOrders(rt), " "); got != "open pending unknown" {
		t.Errorf("%q", got)
	}
}

// What a stop says when it cannot write its folder: the venue's own refusal
// after the orders it could not cancel, a position of the smallest size, and
// an answer also when the bot had no order.
func TestStopNotSavedAnswers(t *testing.T) {
	bot := &store.Bot{Name: "g", Symbol: "BTCUSDT", Futures: true}
	full := errors.New("fake: the disk is full")
	say := func(fx *fakeEx, rt *store.Runtime, flatten bool) string {
		t.Helper()
		code, said := output(t, func() int {
			return stopNotSaved(context.Background(), bot, fx, rt, liveOrders(rt), flatten, full)
		})
		if code == 0 || !strings.Contains(said, "could not record this stop (fake: the disk is full)") {
			t.Errorf("code %d: %s", code, said)
		}
		return said
	}
	t.Setenv("CUWAN_AGENT", "1")
	open := &store.Runtime{Orders: []store.Order{{ClientOID: "c", ExchangeID: "7", Status: live.StatusOpen}}}
	if said := say(&fakeEx{refuse: "c"}, open, false); !strings.Contains(said, "not cancelled: c (cancel c: fake: the venue refused the cancel)") {
		t.Errorf("a refused cancel: %s", said)
	}
	if said := say(&fakeEx{}, &store.Runtime{}, false); strings.Contains(said, "cancelled") {
		t.Errorf("no order: %s", said)
	}
	held := &store.Runtime{Orders: []store.Order{{Side: exchangex.SideBuy, Filled: live.Eps, Status: live.StatusFilled}}}
	if said := say(&fakeEx{}, held, true); !strings.Contains(said, "position of 1e-12 is not closed") {
		t.Errorf("the smallest position: %s", said)
	}
}

// The loop may have ended by itself after the question. The stop has nothing
// left to do then, but it still names an order that was lost in between.
func TestStopOfAnEndedRunNamesALostOrder(t *testing.T) {
	setup(t, &fakeEx{})
	changeStore(t, func(s *store.State) {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "stopped", Orders: []store.Order{{ClientOID: "c", Status: live.StatusFailed}}}
	})
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	code, said := output(t, func() int { return stop(e, "g", false, true, shownTerms(t, e), nil) })
	if code == 0 || !strings.Contains(said, "g is not running; the exchange does not find c, so its state is not known") {
		t.Errorf("%d %s", code, said)
	}
	if code, said := output(t, func() int { return stop(e, "g", false, true, shownTerms(t, e), map[string]bool{"c": true}) }); code != 0 {
		t.Errorf("an order named before: %d %s", code, said)
	}
}

// A stop that cannot write its folder names an earlier close whose end is
// not known, and does not tell the person to close the position by hand.
func TestStopNotSavedNamesAnEarlierClose(t *testing.T) {
	setup(t, &fakeEx{})
	rt := &store.Runtime{Orders: []store.Order{
		{ClientOID: "b", Side: exchangex.SideBuy, Filled: 1, Status: live.StatusFilled},
		{ClientOID: "earlier", Side: exchangex.SideSell, Qty: 1, Close: true, Status: live.StatusPending},
	}}
	bot := &store.Bot{Name: "g", Symbol: "BTCUSDT"}
	_, said := output(t, func() int {
		return stopNotSaved(context.Background(), bot, &fakeEx{refuse: "earlier"}, rt, liveOrders(rt), true, errors.New("fake: the disk is full"))
	})
	if !strings.Contains(said, "the close earlier was sent and its end is not known, so check your position and balance on the exchange before you close anything by hand") || strings.Contains(said, "is not closed") {
		t.Errorf("%s", said)
	}
}
