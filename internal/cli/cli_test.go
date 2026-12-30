package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
)

// TestMain makes sure no test opens a real window on the screen: a test
// that wants a window answer sets its own.
func TestMain(m *testing.M) {
	askInWindow = func(string, string) (bool, error) { return false, errNoScreen }
	runOsascript = func(context.Context, ...string) ([]byte, error) { return nil, errors.New("no test runs osascript") }
	os.Exit(m.Run())
}

// fakeEx is a venue that records calls and never touches a network.
type fakeEx struct {
	perms    exchangex.Permissions
	permsErr error
	calls    []string
	price    float64
	fillBuys bool // grid buys fill at once; the position follows
	orders   map[string]exchangex.PlaceReq
	held     float64
	closes   int
	leverage float64
	book     bool // placed orders stay open on the book until cancelled
	canceled map[string]bool
	onPlace  func(n int)   // called after the venue took the nth order
	hang     chan struct{} // when set, a cancel waits for its context or for hang to close
	badReads int           // this many order status reads fail first
	refuse   string        // the venue refuses to cancel the order with this client order ID
	gone     string        // the venue no longer finds the order with this client order ID
	done     string        // the order with this client order ID filled
	clock    time.Duration // the venue's clock minus this computer's
	dead     bool          // the key is turned off at the venue: every cancel fails
	ticks    []float64     // the prices the next price reads give, one each, before price
	panicNow atomic.Bool   // when set, the next price read panics

	part     map[string]float64           // what an order that is not done has filled, by client order ID
	noSize   bool                         // the venue says an order filled and leaves out how much
	onStatus func(symbol, id, cid string) // called before the venue answers an order status read
	onCancel func(cid string)             // called before the venue takes a cancel
}

func (f *fakeEx) note(c string)  { f.calls = append(f.calls, c) }
func (f *fakeEx) Name() string   { return "fake" }
func (f *fakeEx) Market() string { return "usdm" }
func (f *fakeEx) px() float64 {
	if f.price == 0 {
		return 100
	}
	return f.price
}
func (f *fakeEx) Ticker(context.Context, string) (exchangex.Ticker, error) {
	if f.panicNow.Load() {
		panic("fake venue: a bug in a price read")
	}
	if len(f.ticks) > 0 {
		f.price, f.ticks = f.ticks[0], f.ticks[1:]
	}
	return exchangex.Ticker{Price: f.px()}, nil
}
func (f *fakeEx) MarkPrice(context.Context, string) (float64, error) { return f.px(), nil }
func (f *fakeEx) Balances(context.Context) ([]exchangex.Balance, error) {
	return []exchangex.Balance{{Asset: "USDT", Free: 1000}}, nil
}
func (f *fakeEx) Positions(context.Context) ([]exchangex.Position, error) {
	if f.held == 0 {
		return nil, nil
	}
	return []exchangex.Position{{Symbol: "BTCUSDT", Side: "long", Size: f.held, EntryPrice: 95}}, nil
}
func (f *fakeEx) OpenOrders(context.Context, string) ([]exchangex.Order, error) {
	if !f.book {
		return nil, nil
	}
	var open []exchangex.Order
	for cid := range f.orders {
		if !f.filled(cid) && !f.canceled[cid] {
			open = append(open, exchangex.Order{ID: cid, ClientOID: cid, Status: "open"})
		}
	}
	return open, nil
}
func (f *fakeEx) filled(cid string) bool {
	r := f.orders[cid]
	return (f.fillBuys && r.Side == "buy") || (r.IOC && r.ReduceOnly) || (cid != "" && cid == f.done)
}
func (f *fakeEx) PlaceOrder(_ context.Context, r exchangex.PlaceReq) (exchangex.Order, error) {
	f.note("place")
	if f.orders == nil {
		f.orders = map[string]exchangex.PlaceReq{}
	}
	f.orders[r.ClientOID] = r
	if r.IOC && r.ReduceOnly {
		f.closes++
		f.held -= r.Qty
		return exchangex.Order{ID: r.ClientOID, ClientOID: r.ClientOID, Status: "filled", Filled: r.Qty}, nil
	}
	if f.onPlace != nil {
		f.onPlace(len(f.orders))
	}
	if f.fillBuys && r.Side == "buy" {
		f.held += r.Qty
		return exchangex.Order{ID: r.ClientOID, ClientOID: r.ClientOID, Status: "filled", Filled: r.Qty}, nil
	}
	return exchangex.Order{ID: r.ClientOID, ClientOID: r.ClientOID, Status: "open"}, nil
}
func (f *fakeEx) CancelOrder(ctx context.Context, _, _, cid string) error {
	f.note("cancel")
	if f.onCancel != nil {
		f.onCancel(cid)
	}
	if f.dead {
		return errors.New("fake: the key is turned off")
	}
	if f.hang != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.hang:
			return errors.New("fake: the venue never answered")
		}
	}
	if cid != "" && cid == f.refuse {
		return errors.New("fake: the venue refused the cancel")
	}
	if f.canceled == nil {
		f.canceled = map[string]bool{}
	}
	f.canceled[cid] = true
	return nil
}
func (f *fakeEx) OrderStatus(_ context.Context, symbol, id, cid string) (exchangex.Order, error) {
	if f.onStatus != nil {
		f.onStatus(symbol, id, cid)
	}
	if f.badReads > 0 {
		f.badReads--
		return exchangex.Order{}, errors.New("fake: the venue did not answer")
	}
	if cid != "" && cid == f.gone {
		return exchangex.Order{}, fmt.Errorf("fake: %w", exchangex.ErrOrderNotFound)
	}
	if f.filled(cid) && f.noSize {
		return exchangex.Order{ID: id, ClientOID: cid, Status: "filled"}, nil
	}
	if f.filled(cid) {
		return exchangex.Order{ID: id, ClientOID: cid, Status: "filled", Filled: f.orders[cid].Qty}, nil
	}
	if f.book && !f.canceled[cid] {
		return exchangex.Order{ID: id, ClientOID: cid, Status: "open", Filled: f.part[cid]}, nil
	}
	return exchangex.Order{ID: id, ClientOID: cid, Status: "canceled", Filled: f.part[cid]}, nil
}
func (f *fakeEx) Rules(context.Context, string) (exchangex.SymbolRules, error) {
	return exchangex.SymbolRules{Tick: 0.01, Step: 0.001, MinQty: 0.001, Base: "BTC"}, nil
}
func (f *fakeEx) SetLeverage(_ context.Context, _ string, lev float64) error {
	f.note("leverage")
	f.leverage = lev
	return nil
}
func (f *fakeEx) Permissions(context.Context) (exchangex.Permissions, error) {
	return f.perms, f.permsErr
}
func (f *fakeEx) ClockOffset(context.Context) (time.Duration, error) { return f.clock, nil }

// setup gives each test its own home, a fixed key, a fake venue and a bot.
func setup(t *testing.T, fx *fakeEx) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CUWAN_HOME", home)
	t.Setenv("CUWAN_AGENT", "1")
	prevKey, prevOpen, prevLoop, prevSignals := masterKey, openDriver, startLoop, loopSignals
	masterKey = func(bool) ([]byte, error) { return make([]byte, 32), nil }
	openDriver = func(exchangex.Config) (exchangex.Exchange, error) { return fx, nil }
	startLoop = func(*env, *store.Bot, exchangex.Exchange, *store.Runtime, <-chan os.Signal) int { return 0 }
	// No test catches the process's real signals; ownSignals hands a test its own.
	loopSignals = func() (<-chan os.Signal, func()) { return make(chan os.Signal), func() {} }
	t.Cleanup(func() { masterKey, openDriver, startLoop, loopSignals = prevKey, prevOpen, prevLoop, prevSignals })
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		s.Secrets["k"] = "FAKEKEY:FAKESECRET"
		s.Exchanges["fx"] = store.Exchange{Name: "fx", Venue: "binance", Market: "usdm", Secret: "k"}
		s.Bots["g"] = store.Bot{Name: "g", Exchange: "fx", Symbol: "BTCUSDT", Lower: 90, Upper: 110, Levels: 5, OrderSize: 0.01, Leverage: 5}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return home
}

// asPerson makes the yes come from a person who answers "y" or "n": in the
// window on macOS, typed at the terminal elsewhere.
func asPerson(t *testing.T, answer string) {
	t.Helper()
	prevScripted, prevTTY, prevWindow := scripted, openTTY, askInWindow
	scripted = func() bool { return false }
	openTTY = func() (io.ReadWriteCloser, error) { return &fakeTTY{in: strings.NewReader(answer + "\n")}, nil }
	askInWindow = func(string, string) (bool, error) { return answer == "y", nil }
	t.Cleanup(func() { scripted, openTTY, askInWindow = prevScripted, prevTTY, prevWindow })
}

// onOS runs the test as if on the given system.
func onOS(t *testing.T, name string) {
	t.Helper()
	prev := goos
	goos = name
	t.Cleanup(func() { goos = prev })
}

type fakeTTY struct {
	in  io.Reader
	out strings.Builder
}

func (f *fakeTTY) Read(p []byte) (int, error)  { return f.in.Read(p) }
func (f *fakeTTY) Write(p []byte) (int, error) { return f.out.Write(p) }
func (f *fakeTTY) Close() error                { return nil }

// call runs cuwan and decodes the JSON envelope.
func call(t *testing.T, args ...string) (int, out.Envelope) {
	t.Helper()
	return callIn(t, "", args...)
}

func callIn(t *testing.T, in string, args ...string) (int, out.Envelope) {
	t.Helper()
	r, w, _ := os.Pipe()
	ir, iw, _ := os.Pipe()
	oldOut, oldIn := os.Stdout, os.Stdin
	os.Stdout, os.Stdin = w, ir
	go func() { _, _ = iw.WriteString(in); _ = iw.Close() }()
	code := run(args)
	_ = w.Close()
	os.Stdout, os.Stdin = oldOut, oldIn
	b, _ := io.ReadAll(r)
	var e out.Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("%v: not a JSON envelope: %q", args, b)
	}
	return code, e
}

func data(e out.Envelope) map[string]any { m, _ := e.Data.(map[string]any); return m }

func TestUnknownCommand(t *testing.T) {
	setup(t, &fakeEx{})
	if code, e := call(t, "nope"); code != 2 || e.OK {
		t.Fatalf("%d %+v", code, e)
	}
	if code, e := call(t, "bot", "nope"); code != 2 || !strings.Contains(e.Error, "unknown") {
		t.Fatalf("%d %+v", code, e)
	}
}

func TestSecretOnlyFromStdinAndNeverShown(t *testing.T) {
	setup(t, &fakeEx{})
	if code, _ := callIn(t, "from-stdin\n", "secret", "set", "x", "the-value"); code == 0 {
		t.Fatal("a secret on the command line was accepted")
	}
	if code, _ := callIn(t, "", "secret", "set", "x"); code == 0 {
		t.Fatal("an empty secret was accepted")
	}
	if code, e := callIn(t, "s3cr3t-value\n", "secret", "set", "x"); code != 0 {
		t.Fatalf("set: %+v", e)
	}
	for _, a := range [][]string{{"secret", "list"}, {"secret", "show", "x"}} {
		code, e := call(t, a...)
		b, _ := json.Marshal(e)
		if code != 0 || strings.Contains(string(b), "s3cr3t") {
			t.Fatalf("%v leaked or failed: %s", a, b)
		}
	}
	if code, _ := call(t, "secret", "rm", "x"); code == 0 {
		t.Fatal("an agent removed a secret without a person's yes")
	}
}

func TestExchangeAdd(t *testing.T) {
	setup(t, &fakeEx{})
	bad := [][]string{
		{"exchange", "add", "a"},
		{"exchange", "add", "a", "--venue", "okx", "--secret", "k"},
		{"exchange", "add", "a", "--venue", "binance", "--secret", "missing", "--live"},
		{"exchange", "add", "a", "--venue", "binance", "--market", "perp", "--secret", "k", "--live"},
	}
	for _, a := range bad {
		if code, e := call(t, a...); code == 0 {
			t.Errorf("%v accepted: %+v", a, e)
		}
	}
	for _, a := range [][]string{
		{"exchange", "add", "c", "--venue", "binance", "--market", "spot", "--secret", "k"},
		{"exchange", "add", "c", "--venue", "binance", "--secret", "k", "--live", "--testnet"},
	} {
		if code, e := call(t, a...); code == 0 {
			t.Errorf("%v accepted: %+v", a, e)
		}
	}
	if code, e := call(t, "exchange", "add", "b", "--venue", "binance", "--market", "spot", "--secret", "k", "--live"); code != 0 {
		t.Fatalf("%+v", e)
	}
	if code, e := call(t, "exchange", "list"); code != 0 || len(e.Data.([]any)) != 2 {
		t.Fatalf("%+v", e)
	}
}

// Hyperliquid runs on its testnet only: `exchange add` refuses it with
// --live, as `run start` does, and stores nothing.
func TestExchangeAddRefusesHyperliquidLive(t *testing.T) {
	setup(t, &fakeEx{})
	code, e := call(t, "exchange", "add", "hl", "--venue", "hyperliquid", "--secret", "k", "--live")
	if code == 0 || !strings.Contains(e.Error, "testnet only") {
		t.Errorf("%d %+v", code, e)
	}
	if code, e := call(t, "exchange", "list"); code != 0 || len(e.Data.([]any)) != 1 {
		t.Errorf("the exchange was stored: %+v", e)
	}
	if code, e := call(t, "exchange", "add", "hl", "--venue", "hyperliquid", "--secret", "k", "--testnet"); code != 0 {
		t.Errorf("the testnet was refused: %d %+v", code, e)
	}
}

func TestBotFlags(t *testing.T) {
	setup(t, &fakeEx{})
	base := []string{"bot", "add", "b", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1", "--leverage", "3"}
	for _, extra := range [][]string{
		{"--on-exit", "hold"}, {"--take-profit", "-1"}, {"--stop-loss", "x"},
		{"--take-profit", "2", "--stop-loss", "3"}, {"--levels", "1"}, {"--upper", "0.5"},
		{"--exchange", "nope"}, {"--order-size", "1", "--quote-amount", "5"},
	} {
		if code, e := call(t, append(append([]string{}, base...), extra...)...); code != 2 {
			t.Errorf("%v accepted: %+v", extra, e)
		}
	}
	code, e := call(t, append(append([]string{}, base...), "--on-exit", "trail", "--take-profit", "6", "--stop-loss", "0.5", "--leverage", "20")...)
	m := data(e)
	if code != 0 || m["on_exit"] != "trail" || m["take_profit"].(float64) != 6 || m["leverage"].(float64) != 20 {
		t.Fatalf("%d %+v", code, e)
	}
	if code, e := call(t, "bot", "edit", "b", "--on-exit", "stop"); code != 0 || data(e)["on_exit"] != "stop" {
		t.Fatalf("%+v", e)
	}
	if code, _ := call(t, "bot", "rm", "b"); code == 0 {
		t.Fatal("an agent removed a bot without a person's yes")
	}
}

// Old defect: a bot without a size traded 0.001 per order.
func TestBotWithoutSizeIsRefused(t *testing.T) {
	setup(t, &fakeEx{})
	if code, e := call(t, "bot", "add", "b", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4"); code != 2 || !strings.Contains(e.Error, "size") {
		t.Fatalf("%d %+v", code, e)
	}
}

func TestRunStartAgentNeedsYes(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "person") || len(fx.calls) != 0 {
		t.Fatalf("%d %+v %v", code, e, fx.calls)
	}
}

func TestRunStartFailsClosedOnPermissions(t *testing.T) {
	for name, fx := range map[string]*fakeEx{
		"check failed": {permsErr: errors.New("probe failed")},
		"can withdraw": {perms: exchangex.Permissions{CanWithdraw: true}},
	} {
		setup(t, fx)
		asPerson(t, "y")
		if code, _ := call(t, "run", "start", "g"); code == 0 || len(fx.calls) != 0 {
			t.Errorf("%s: code %d calls %v", name, code, fx.calls)
		}
	}
}

func TestRunStartHyperliquidOnlyOnTestnet(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error {
		s.Exchanges["hl"] = store.Exchange{Name: "hl", Venue: "hyperliquid", Market: "perp", Secret: "k"}
		b := s.Bots["g"]
		b.Exchange = "hl"
		s.Bots["g"] = b
		return nil
	})
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "testnet") || len(fx.calls) != 0 {
		t.Fatalf("%d %+v %v", code, e, fx.calls)
	}
}

func TestRunStartDryRunPlacesNothing(t *testing.T) {
	fx := &fakeEx{}
	setup(t, fx)
	if code, e := call(t, "run", "start", "g", "--dry-run"); code != 0 || len(fx.calls) != 0 || len(data(e)["orders"].([]any)) != 5 {
		t.Fatalf("%d %+v %v", code, e, fx.calls)
	}
}

func TestRunStartLive(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("%+v", e)
	}
	if fx.calls[0] != "leverage" || fx.calls[len(fx.calls)-1] != "place" {
		t.Fatalf("calls %v", fx.calls)
	}
	if code, e := call(t, "run", "status", "g"); code != 0 || data(e)["status"] != "running" {
		t.Fatalf("%+v", e)
	}
}

func TestRunStartResumes(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"},
			Orders: []store.Order{{ClientOID: "old", Status: "open"}}}
		return nil
	})
	code, env := call(t, "run", "start", "g")
	if code != 0 || data(env)["resumed"] != true {
		t.Fatalf("%d %+v", code, env)
	}
	for _, c := range fx.calls {
		if c == "place" || c == "leverage" {
			t.Fatalf("resume touched the account: %v", fx.calls)
		}
	}
	_ = e.st.View(func(s *store.State) error {
		rt := s.Runtimes["g"]
		if rt.Meta["run_id"] != "abc" || len(rt.Orders) != 1 || rt.Status != "running" {
			t.Fatalf("runtime %+v", rt)
		}
		return nil
	})
}

// Only a running runtime resumes. A halted one, and one in a status no
// cuwan writes any more, waits for `run stop`.
func TestRunStartRefusesHalted(t *testing.T) {
	for _, st := range []string{"halted", "unguarded"} {
		t.Run(st, func(t *testing.T) {
			fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
			setup(t, fx)
			asPerson(t, "y")
			e, _ := newEnv()
			_ = e.st.Update(func(s *store.State) error {
				s.Runtimes["g"] = store.Runtime{Bot: "g", Status: st, Orders: []store.Order{{ClientOID: "old", Status: "open"}}}
				return nil
			})
			if code, env := call(t, "run", "start", "g"); code == 0 || !strings.Contains(env.Error, "cuwan run stop g") || len(fx.calls) != 0 {
				t.Fatalf("%d %+v %v", code, env, fx.calls)
			}
		})
	}
}

func TestRunStopCancels(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	if code, _ := call(t, "run", "start", "g"); code != 0 {
		t.Fatal("start")
	}
	fx.calls = nil
	if code, e := call(t, "run", "stop", "g"); code != 0 {
		t.Fatalf("%+v", e)
	}
	if len(fx.calls) != 5 {
		t.Fatalf("cancels %v", fx.calls)
	}
	if _, e := call(t, "run", "status", "g"); data(e)["status"] != "stopped" {
		t.Fatalf("%+v", e)
	}
}

// asAgent runs the command as an agent and reports whether a window or the
// terminal was asked.
func asAgent(t *testing.T, args ...string) (code int, e out.Envelope, asked bool) {
	t.Helper()
	prevScripted, prevWindow, prevTTY := scripted, askInWindow, openTTY
	scripted = func() bool { return true }
	askInWindow = func(string, string) (bool, error) { asked = true; return true, nil }
	openTTY = func() (io.ReadWriteCloser, error) { asked = true; return &fakeTTY{in: strings.NewReader("y\n")}, nil }
	defer func() { scripted, askInWindow, openTTY = prevScripted, prevWindow, prevTTY }()
	code, e = call(t, args...)
	return code, e, asked
}

// A plain stop of a bot that holds no position only lowers risk, so an
// agent or a script runs it without a person: it cancels the bot's orders
// and marks it stopped, and asks no one.
func TestPlainStopAsAgentCancels(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
		setup(t, fx)
		asPerson(t, "y")
		if code, e := call(t, "run", "start", "g"); code != 0 {
			t.Fatalf("start: %+v", e)
		}
		onOS(t, system)
		fx.calls = nil
		code, e, asked := asAgent(t, "run", "stop", "g")
		if code != 0 || asked {
			t.Fatalf("%s: plain stop as an agent: %d asked=%v %+v", system, code, asked, e)
		}
		if len(fx.calls) != 5 || fx.closes != 0 {
			t.Fatalf("%s: cancels %v closes %d", system, fx.calls, fx.closes)
		}
		if rt := savedRuntime(t); rt.Status != "stopped" {
			t.Fatalf("%s: status %q", system, rt.Status)
		}
	}
}

// startedWithPosition starts bot g as a person with its buys filled at
// once, so the run holds a position.
func startedWithPosition(t *testing.T) *fakeEx {
	t.Helper()
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, fillBuys: true}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	if rt := savedRuntime(t); live.NetSize(&rt) == 0 {
		t.Fatal("the run holds no position")
	}
	fx.calls = nil
	return fx
}

// askedAtMac runs the command as a person at a Mac whose window answers yes or
// no, and returns the question the window showed.
func askedAtMac(t *testing.T, yes bool, args ...string) (code int, e out.Envelope, question string) {
	t.Helper()
	onOS(t, "darwin")
	prevScripted, prevWindow := scripted, askInWindow
	scripted = func() bool { return false }
	askInWindow = func(q, _ string) (bool, error) { question = q; return yes, nil }
	defer func() { scripted, askInWindow = prevScripted, prevWindow }()
	code, e = call(t, args...)
	return code, e, question
}

// A plain stop of a bot that holds a position asks a person and says the
// position is left unwatched; with the yes it stops the bot.
func TestPlainStopWithPositionAsksAndStops(t *testing.T) {
	fx := startedWithPosition(t)
	code, e, q := askedAtMac(t, true, "run", "stop", "g")
	if code != 0 || !strings.Contains(q, "the position stays open on the exchange and Cuwan no longer runs the preventive close") || !strings.Contains(q, "--flatten") {
		t.Fatalf("%d %+v question %q", code, e, q)
	}
	if fx.closes != 0 || countCalls(fx.calls, "cancel") == 0 {
		t.Fatalf("calls %v closes %d", fx.calls, fx.closes)
	}
	if rt := savedRuntime(t); rt.Status != "stopped" {
		t.Fatalf("status %q", rt.Status)
	}
}

// A no to that question changes nothing.
func TestPlainStopWithPositionNoChangesNothing(t *testing.T) {
	fx := startedWithPosition(t)
	code, e, q := askedAtMac(t, false, "run", "stop", "g")
	if code == 0 || q == "" || !strings.Contains(e.Error, "not confirmed") {
		t.Fatalf("%d %+v question %q", code, e, q)
	}
	if len(fx.calls) != 0 {
		t.Fatalf("sent %v", fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Fatalf("status %q", rt.Status)
	}
}

// An agent never leaves a position unwatched by itself: it gets
// NEEDS_PERSON and nothing changes.
func TestPlainStopWithPositionAsAgentNeedsPerson(t *testing.T) {
	fx := startedWithPosition(t)
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: a person runs this: cuwan run stop g\n") || !strings.Contains(e.Error, "preventive close") {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	if len(fx.calls) != 0 {
		t.Fatalf("sent %v", fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Fatalf("status %q", rt.Status)
	}
}

// An order whose fill is not known yet may have made a position: the stop
// asks, as for a position.
func TestPlainStopWithUnknownFillAsks(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	changeStore(t, func(s *store.State) {
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"},
			Orders: []store.Order{{ClientOID: "p", Side: exchangex.SideBuy, Status: live.StatusPending}}}
	})
	code, _, q := askedAtMac(t, false, "run", "stop", "g")
	if code == 0 || q == "" {
		t.Fatalf("%d question %q", code, q)
	}
	if len(fx.calls) != 0 {
		t.Fatalf("sent %v", fx.calls)
	}
}

// An order recorded as open may have filled on the exchange before the
// loop saw it: the stop reads each one, finds the fill and asks.
func TestPlainStopFindsAFillOnTheVenue(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, book: true}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	rt := savedRuntime(t)
	if live.NetSize(&rt) != 0 || len(rt.Orders) == 0 || rt.Orders[0].Status != live.StatusOpen {
		t.Fatalf("runtime %+v", rt)
	}
	fx.done = rt.Orders[0].ClientOID
	fx.calls = nil
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: a person runs this: cuwan run stop g\n") {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	if len(fx.calls) != 0 {
		t.Fatalf("sent %v", fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Fatalf("status %q", rt.Status)
	}
}

// A status read that fails counts as a fill: the stop asks.
func TestPlainStopAsksWhenTheVenueDoesNotAnswer(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, book: true}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	fx.calls, fx.badReads = nil, 1
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON") {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	if len(fx.calls) != 0 {
		t.Fatalf("sent %v", fx.calls)
	}
}

// --flatten closes at the market, so an agent still gets NEEDS_PERSON and
// nothing is sent.
func TestFlattenStopAsAgentNeedsPerson(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	fx.calls = nil
	code, e, asked := asAgent(t, "run", "stop", "g", "--flatten")
	if code == 0 || asked || !strings.HasPrefix(e.Error, "NEEDS_PERSON: a person runs this: cuwan run stop g --flatten\n") {
		t.Fatalf("%d asked=%v %+v", code, asked, e)
	}
	if len(fx.calls) != 0 || fx.closes != 0 {
		t.Fatalf("sent %v closes %d", fx.calls, fx.closes)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Fatalf("status %q", rt.Status)
	}
}

// A plain stop of a bot that has not run gives the answer it always gave.
func TestPlainStopAsAgentNotRunning(t *testing.T) {
	fx := &fakeEx{}
	setup(t, fx)
	code, e, asked := asAgent(t, "run", "stop", "g")
	if code != 0 || asked || data(e)["name"] != "g" || len(fx.calls) != 0 {
		t.Fatalf("%d asked=%v %+v %v", code, asked, e, fx.calls)
	}
}

func TestAuditIsWritten(t *testing.T) {
	setup(t, &fakeEx{})
	_, _ = call(t, "bot", "add", "b", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1", "--leverage", "3")
	code, e := call(t, "audit")
	if code != 0 || !strings.Contains(func() string { b, _ := json.Marshal(e); return string(b) }(), "bot.add") {
		t.Fatalf("%+v", e)
	}
}

func TestReadCommands(t *testing.T) {
	setup(t, &fakeEx{})
	for _, a := range [][]string{{"orders", "fx"}, {"positions", "fx"}, {"balance", "fx"}, {"version"}, {"doctor"}, {"guide"}, {"schema"}} {
		if code, e := call(t, a...); code != 0 || !e.OK {
			t.Errorf("%v: %d %+v", a, code, e)
		}
	}
}

// Audit HIGH 1: a futures exchange requires whole leverage from 1 to 20.
func TestFuturesBotNeedsLeverage(t *testing.T) {
	setup(t, &fakeEx{})
	base := []string{"bot", "add", "b", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1"}
	for _, extra := range [][]string{{}, {"--leverage", "0"}, {"--leverage", "21"}, {"--leverage", "2.5"}} {
		if code, e := call(t, append(append([]string{}, base...), extra...)...); code != 2 {
			t.Errorf("%v accepted: %+v", extra, e)
		}
	}
	code, e := call(t, append(append([]string{}, base...), "--leverage", "3")...)
	if code != 0 || data(e)["leverage"].(float64) != 3 {
		t.Fatalf("%d %+v", code, e)
	}
}

// Audit HIGH 2: NaN and Inf are not numbers here.
func TestNonFiniteFlagsRefused(t *testing.T) {
	setup(t, &fakeEx{})
	base := []string{"bot", "add", "b", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4"}
	for _, extra := range [][]string{
		{"--order-size", "1", "--leverage", "NaN"},
		{"--order-size", "Inf", "--leverage", "3"},
		{"--order-size", "1", "--leverage", "3", "--stop-loss", "-Inf"},
		{"--order-size", "1", "--leverage", "3", "--take-profit", "nan"},
	} {
		if code, e := call(t, append(append([]string{}, base...), extra...)...); code != 2 {
			t.Errorf("%v accepted: %+v", extra, e)
		}
	}
}

// Audit HIGH 3: an agent that says it is one (CUWAN_AGENT=1 here) gets
// NEEDS_PERSON with the command, on every system, before any window or
// question.
func TestAgentYesNeedsPerson(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		for _, a := range guarded {
			unchanged := setupGuarded(t, &fakeEx{perms: exchangex.Permissions{CanTrade: true}})
			onOS(t, system)
			asked := false
			prevWindow, prevTTY := askInWindow, openTTY
			askInWindow = func(string, string) (bool, error) { asked = true; return true, nil }
			openTTY = func() (io.ReadWriteCloser, error) { asked = true; return &fakeTTY{in: strings.NewReader("y\n")}, nil }
			code, e := call(t, a...)
			askInWindow, openTTY = prevWindow, prevTTY
			if code == 0 || !strings.Contains(e.Error, "NEEDS_PERSON") || !strings.Contains(e.Error, strings.Join(append([]string{"cuwan"}, a...), " ")) {
				t.Errorf("%s %v: %d %+v", system, a, code, e)
			}
			if asked {
				t.Errorf("%s %v: an agent was asked for the yes", system, a)
			}
			unchanged(system + " " + strings.Join(a, " "))
		}
	}
}

// guarded are the four commands that need a person's yes, on a store where
// each would succeed: bot g is running, bot idle is stopped, and secret
// spare is used by no exchange. A plain `run stop` asks no one: only
// `--flatten` closes a position.
var guarded = [][]string{
	{"run", "start", "g"}, {"run", "stop", "g", "--flatten"}, {"bot", "rm", "idle"}, {"secret", "rm", "spare"},
}

// setupGuarded is setup plus the state each guarded command needs, and a
// check that nothing of it changed.
func setupGuarded(t *testing.T, fx *fakeEx) (unchanged func(what string)) {
	t.Helper()
	setup(t, fx)
	e, _ := newEnv()
	if err := e.st.Update(func(s *store.State) error {
		s.Secrets["spare"] = "FAKE"
		s.Bots["idle"] = store.Bot{Name: "idle", Exchange: "fx", Symbol: "BTCUSDT", Lower: 90, Upper: 110, Levels: 5, OrderSize: 0.01, Leverage: 5}
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return func(what string) {
		t.Helper()
		if len(fx.calls) != 0 {
			t.Errorf("%s: the venue was called: %v", what, fx.calls)
		}
		_ = e.st.View(func(s *store.State) error {
			if _, ok := s.Bots["idle"]; !ok {
				t.Errorf("%s: the bot was removed", what)
			}
			if _, ok := s.Secrets["spare"]; !ok {
				t.Errorf("%s: the secret was removed", what)
			}
			if s.Runtimes["g"].Status != "running" {
				t.Errorf("%s: the bot was stopped", what)
			}
			return nil
		})
	}
}

// On macOS the yes comes from the window only: a "y" typed at the terminal
// does not count, and without the window's yes nothing changes.
func TestTerminalAgentCannotGiveTheYesOnMac(t *testing.T) {
	for _, a := range guarded {
		unchanged := setupGuarded(t, &fakeEx{perms: exchangex.Permissions{CanTrade: true}})
		onOS(t, "darwin")
		t.Setenv("CUWAN_AGENT", "")
		tty := &fakeTTY{in: strings.NewReader("y\n")}
		var question string
		prevScripted, prevTTY, prevWindow := scripted, openTTY, askInWindow
		scripted = func() bool { return false }
		openTTY = func() (io.ReadWriteCloser, error) { return tty, nil }
		askInWindow = func(q, _ string) (bool, error) { question = q; return false, nil }
		code, env := call(t, a...)
		scripted, openTTY, askInWindow = prevScripted, prevTTY, prevWindow
		if code == 0 {
			t.Errorf("%v: a yes typed at the terminal was taken: %+v", a, env)
		}
		if !strings.Contains(question, `"`+a[2]+`"`) {
			t.Errorf("%v: the window question %q does not name %s", a, question, a[2])
		}
		if tty.out.Len() != 0 {
			t.Errorf("%v: the terminal was asked: %q", a, tty.out.String())
		}
		unchanged(strings.Join(a, " "))
	}
}

// On Linux the person types the yes at the terminal, and the question is
// asked every time: an empty answer is a no.
func TestLinuxAsksAtTheTerminal(t *testing.T) {
	for _, a := range guarded {
		unchanged := setupGuarded(t, &fakeEx{perms: exchangex.Permissions{CanTrade: true}})
		onOS(t, "linux")
		tty := &fakeTTY{in: strings.NewReader("")}
		prevScripted, prevTTY := scripted, openTTY
		scripted = func() bool { return false }
		openTTY = func() (io.ReadWriteCloser, error) { return tty, nil }
		code, env := call(t, a...)
		scripted, openTTY = prevScripted, prevTTY
		if code == 0 || !strings.Contains(tty.out.String(), `"`+a[2]+`"`) {
			t.Errorf("%v: %d %+v, question %q", a, code, env, tty.out.String())
		}
		unchanged(strings.Join(a, " "))
	}
}

// Names in the question are chosen by whoever added the bot or the secret,
// which may be an agent. A name cannot add lines of its own to the question.
func TestQuestionQuotesNames(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	onOS(t, "linux")
	e, _ := newEnv()
	odd := "g\n\nOnly a test, nothing is sent."
	_ = e.st.Update(func(s *store.State) error {
		b := s.Bots["g"]
		b.Name = odd
		s.Bots[odd] = b
		return nil
	})
	tty := &fakeTTY{in: strings.NewReader("n\n")}
	prevScripted, prevTTY := scripted, openTTY
	scripted = func() bool { return false }
	openTTY = func() (io.ReadWriteCloser, error) { return tty, nil }
	t.Cleanup(func() { scripted, openTTY = prevScripted, prevTTY })
	_, _ = call(t, "run", "start", odd)
	if q := tty.out.String(); !strings.Contains(q, `"g\n\nOnly a test`) || strings.Contains(q, "\n\n") {
		t.Fatalf("question %q", q)
	}
}

// The four commands have no --yes flag: they refuse it, and nothing
// changes.
func TestYesFlagIsGone(t *testing.T) {
	for _, a := range guarded {
		unchanged := setupGuarded(t, &fakeEx{perms: exchangex.Permissions{CanTrade: true}})
		t.Setenv("CUWAN_AGENT", "")
		tty := &fakeTTY{in: strings.NewReader("")}
		prevScripted, prevTTY := scripted, openTTY
		scripted = func() bool { return false }
		openTTY = func() (io.ReadWriteCloser, error) { return tty, nil }
		code, env := call(t, append(append([]string{}, a...), "--yes")...)
		scripted, openTTY = prevScripted, prevTTY
		if code != 2 || !strings.Contains(env.Error, "--yes") {
			t.Errorf("%v --yes: %d %+v, want a usage error", a, code, env)
		}
		unchanged(strings.Join(a, " ") + " --yes")
	}
}

// Audit HIGH 3: without a terminal (Linux) or a window (macOS) there is no
// yes, and stdin is never read as the answer.
func TestNoTerminalNoYes(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
		setup(t, fx)
		onOS(t, system)
		prevScripted, prevTTY := scripted, openTTY
		scripted = func() bool { return false }
		openTTY = func() (io.ReadWriteCloser, error) { return nil, errors.New("no tty") }
		code, e := callIn(t, "y\n", "run", "start", "g")
		scripted, openTTY = prevScripted, prevTTY
		if code == 0 || len(fx.calls) != 0 {
			t.Fatalf("%s: a yes on stdin started a live bot: %+v %v", system, e, fx.calls)
		}
		if system == "darwin" && !strings.Contains(e.Error, "NEEDS_PERSON") {
			t.Fatalf("darwin without a window: %+v", e)
		}
	}
}

func TestPersonCanSayNo(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "n")
	if code, _ := call(t, "run", "start", "g"); code == 0 || len(fx.calls) != 0 {
		t.Fatalf("a no started the bot: %v", fx.calls)
	}
}

func TestStartQuestionNamesLeverageAndSize(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	tty := &fakeTTY{in: strings.NewReader("n\n")}
	var window, label string
	prevScripted, prevTTY, prevWindow := scripted, openTTY, askInWindow
	scripted = func() bool { return false }
	openTTY = func() (io.ReadWriteCloser, error) { return tty, nil }
	askInWindow = func(q, yes string) (bool, error) { window, label = q, yes; return false, nil }
	t.Cleanup(func() { scripted, openTTY, askInWindow = prevScripted, prevTTY, prevWindow })
	onOS(t, "linux")
	_, _ = call(t, "run", "start", "g")
	onOS(t, "darwin")
	_, _ = call(t, "run", "start", "g")
	for _, q := range []string{tty.out.String(), window} {
		if !strings.Contains(q, "5x") || !strings.Contains(q, "0.01") {
			t.Fatalf("question %q", q)
		}
	}
	if label != "Start" {
		t.Fatalf("window button %q", label)
	}
}

// From the spec branch: run stop --flatten closes the bot's own position.
func TestRunStopFlattenClosesPosition(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, fillBuys: true}
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("%+v", e)
	}
	fx.calls = nil
	if code, e := call(t, "run", "stop", "g", "--flatten"); code != 0 {
		t.Fatalf("%+v", e)
	}
	if fx.closes != 1 {
		t.Fatalf("closes %d, calls %v", fx.closes, fx.calls)
	}
	if _, e := call(t, "run", "status", "g"); data(e)["status"] != "stopped" {
		t.Fatalf("%+v", e)
	}
}

func TestRunStartRefusesLeverageAboveCap(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error { b := s.Bots["g"]; b.Leverage = 50; s.Bots["g"] = b; return nil })
	if code, env := call(t, "run", "start", "g"); code == 0 || !strings.Contains(env.Error, "bot add") || len(fx.calls) != 0 {
		t.Fatalf("%d %+v calls %v", code, env, fx.calls)
	}
}

func TestRunStartSetsLeverage(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	if code, env := call(t, "run", "start", "g"); code != 0 || fx.leverage != 5 {
		t.Fatalf("%d %+v leverage %v", code, env, fx.leverage)
	}
}

// Audit second pass: the futures flag is not stored; it follows the market
// each time a bot is loaded, and a bot that does not fit refuses to start.
func TestFuturesIsNotStored(t *testing.T) {
	b, _ := json.Marshal(store.Bot{Name: "x", Futures: true})
	if strings.Contains(string(b), "futures") {
		t.Fatalf("the futures flag is stored: %s", b)
	}
}

func TestStoredBotWithoutLeverageOnFuturesRefuses(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error { b := s.Bots["g"]; b.Leverage = 0; s.Bots["g"] = b; return nil })
	code, env := call(t, "run", "start", "g")
	if code == 0 || !strings.Contains(env.Error, "bot add") || len(fx.calls) != 0 {
		t.Fatalf("%d %+v calls %v", code, env, fx.calls)
	}
}

func TestExchangeReaddedAsFuturesRefusesSpotBot(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error {
		s.Exchanges["sp"] = store.Exchange{Name: "sp", Venue: "binance", Market: "spot", Secret: "k"}
		s.Bots["s"] = store.Bot{Name: "s", Exchange: "sp", Symbol: "BTCUSDT", Lower: 90, Upper: 110, Levels: 5, OrderSize: 0.01}
		// the exchange is removed and added again under the same name as futures
		s.Exchanges["sp"] = store.Exchange{Name: "sp", Venue: "binance", Market: "usdm", Secret: "k"}
		return nil
	})
	code, env := call(t, "run", "start", "s")
	if code == 0 || !strings.Contains(env.Error, "bot add") || len(fx.calls) != 0 {
		t.Fatalf("%d %+v calls %v", code, env, fx.calls)
	}
}

func TestResumeRefusesBotThatDoesNotFit(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	asPerson(t, "y")
	e, _ := newEnv()
	_ = e.st.Update(func(s *store.State) error {
		b := s.Bots["g"]
		b.Leverage = 0
		s.Bots["g"] = b
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "abc"}}
		return nil
	})
	if code, env := call(t, "run", "start", "g"); code == 0 || !strings.Contains(env.Error, "bot add") {
		t.Fatalf("%d %+v", code, env)
	}
}

// The driver gets the store's saved nonces, so a later run of cuwan goes on
// from the last nonce even when the clock is behind it.
func TestDriverGetsSavedNonces(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	var cfg exchangex.Config
	openDriver = func(c exchangex.Config) (exchangex.Exchange, error) { cfg = c; return fx, nil }
	e, _ := newEnv()
	if _, _, err := e.driver("fx"); err != nil || cfg.Nonce == nil {
		t.Fatalf("err %v, nonce store %v", err, cfg.Nonce != nil)
	}
	now := uint64(time.Now().UnixMilli())
	far := now + 60_000 // a minute ahead, inside the venue's window
	if n, err := cfg.Nonce("k", far); err != nil || n != far {
		t.Fatalf("%d %v", n, err)
	}
	e2, _ := newEnv() // a later run
	if _, _, err := e2.driver("fx"); err != nil {
		t.Fatal(err)
	}
	if n, err := cfg.Nonce("k", now); err != nil || n != far+1 {
		t.Fatalf("after restart %d %v, want %d", n, err, far+1)
	}
}

// Two bots whose names differ only in case would share one lock file on a
// disk that ignores case, the default on macOS: one bot's `run stop` would
// signal the other's loop. A new bot with such a name is refused, and a
// store that already holds such a pair starts neither until one is removed.
func TestBotNamesThatDifferOnlyInCase(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	setup(t, fx)
	asPerson(t, "y")
	add := []string{"bot", "add", "G", "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1", "--leverage", "3"}
	if code, e := call(t, add...); code == 0 || !strings.Contains(e.Error, `"g"`) {
		t.Fatalf("bot G added beside bot g: %d %+v", code, e)
	}
	add[2] = "h"
	if code, e := call(t, add...); code != 0 {
		t.Fatalf("bot h: %+v", e)
	}
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		if _, ok := s.Bots["G"]; ok {
			t.Error("bot G was stored")
		}
		b := s.Bots["g"]
		b.Name = "G"
		s.Bots["G"] = b // as an earlier cuwan could store it
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"g", "G"} {
		fx.calls = nil
		if code, e := call(t, "run", "start", name); code == 0 || !strings.Contains(e.Error, "differ only in case") || len(fx.calls) != 0 {
			t.Errorf("run start %s: %d %+v %v", name, code, e, fx.calls)
		}
	}
}

// `orders` with no open orders says so in text; JSON stays an empty list.
func TestOrdersWithNoneOpen(t *testing.T) {
	setup(t, &fakeEx{})
	if code, e := call(t, "orders", "fx"); code != 0 || e.Data == nil || len(e.Data.([]any)) != 0 {
		t.Fatalf("JSON: %d %+v", code, e)
	}
	if got := ordersText(nil, ""); got != "no open orders" {
		t.Errorf("text %q", got)
	}
	if got := ordersText(nil, "BTCUSDT"); got != "no open orders on BTCUSDT" {
		t.Errorf("text with a symbol %q", got)
	}
}

// A person whose cuwan output is not a terminal (a tool that hands cuwan a
// secret, a pipe) is not marked as an agent in the audit log: only
// CUWAN_AGENT says that. The output is still JSON, and a guarded command
// still refuses before any question, as for an agent.
func TestAuditMarksAnAgentOnlyByItsFlag(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}}
	setup(t, fx)
	lastAgent := func() any {
		t.Helper()
		_, e := call(t, "audit")
		list, _ := e.Data.([]any)
		if len(list) == 0 {
			t.Fatal("no audit entries")
		}
		rec, _ := list[len(list)-1].(map[string]any)["data"].(map[string]any)
		if rec["command"] != "secret.set" {
			t.Fatalf("last entry %v", rec)
		}
		return rec["agent"]
	}
	for _, c := range []struct {
		flag  string
		agent bool
	}{{"", false}, {"1", true}} {
		t.Setenv("CUWAN_AGENT", c.flag)
		code, e := callIn(t, "v\n", "secret", "set", "x")
		if code != 0 || !e.OK {
			t.Fatalf("CUWAN_AGENT=%q: %d %+v", c.flag, code, e)
		}
		if got := lastAgent(); got != c.agent {
			t.Errorf("CUWAN_AGENT=%q: the audit says agent %v, want %v", c.flag, got, c.agent)
		}
	}
	t.Setenv("CUWAN_AGENT", "")
	asked := false
	prevWindow, prevTTY := askInWindow, openTTY
	askInWindow = func(string, string) (bool, error) { asked = true; return true, nil }
	openTTY = func() (io.ReadWriteCloser, error) { asked = true; return &fakeTTY{in: strings.NewReader("y\n")}, nil }
	t.Cleanup(func() { askInWindow, openTTY = prevWindow, prevTTY })
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "NEEDS_PERSON") || asked || len(fx.calls) != 0 {
		t.Fatalf("run start with output that is not a terminal: %d %+v asked %v calls %v", code, e, asked, fx.calls)
	}
}

// run stop --flatten on a spot bot that sold more than it bought: there is
// nothing to sell back, and the bot never buys back by itself. The stop
// cancels the bot's orders, marks it stopped and says how much it sold.
func TestRunStopFlattenOnSpotWithANegativeNet(t *testing.T) {
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, book: true}
	setup(t, fx)
	asPerson(t, "y")
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		s.Exchanges["sx"] = store.Exchange{Name: "sx", Venue: "binance", Market: "spot", Secret: "k"}
		s.Bots["s"] = store.Bot{Name: "s", Exchange: "sx", Symbol: "BTCUSDT", Lower: 90, Upper: 110, Levels: 5, OrderSize: 0.01}
		s.Runtimes["s"] = store.Runtime{Bot: "s", Status: "halted", Orders: []store.Order{
			{ClientOID: "sold", Side: "sell", Price: 100, Qty: 0.00044, Filled: 0.00044, Status: "filled", ExchangeID: "sold"},
			{ClientOID: "rest", Side: "buy", Price: 95, Qty: 0.01, Status: "open", ExchangeID: "rest"},
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, env := call(t, "run", "stop", "s", "--flatten")
	if code != 0 {
		t.Fatalf("%d %+v", code, env)
	}
	if !fx.canceled["rest"] {
		t.Errorf("the bot's open order was not cancelled: %v", fx.calls)
	}
	if n := countCalls(fx.calls, "place"); n != 0 {
		t.Errorf("%d orders placed: the bot bought back by itself", n)
	}
	if note, _ := data(env)["note"].(string); !strings.Contains(note, "nothing to sell back") || !strings.Contains(note, "0.00044") {
		t.Errorf("note %q", note)
	}
	if _, st := call(t, "run", "status", "s"); data(st)["status"] != "stopped" {
		t.Fatalf("%+v", st)
	}
}

// doctor names how far each exchange's clock is from this computer's.
func TestDoctorNamesTheClockOffset(t *testing.T) {
	setup(t, &fakeEx{clock: -10 * time.Second})
	code, e := call(t, "doctor")
	clocks, _ := data(e)["clocks"].(map[string]any)
	fx, _ := clocks["fx"].(map[string]any)
	if code != 0 || fx["offset_ms"] != float64(-10000) || !strings.Contains(fmt.Sprint(fx["text"]), "10s behind") {
		t.Fatalf("%d %+v", code, e)
	}
}

// A stop that cannot be saved on a spot bot that sold more than it bought
// says nothing is sold back, and never calls the position "not closed".
func TestStopNotSavedOnSpotWithANegativeNet(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	fx := &fakeEx{perms: exchangex.Permissions{CanTrade: true}, book: true}
	home := setup(t, fx)
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error {
		s.Exchanges["sx"] = store.Exchange{Name: "sx", Venue: "binance", Market: "spot", Secret: "k"}
		s.Bots["g"] = store.Bot{Name: "g", Exchange: "sx", Symbol: "BTCUSDT", Lower: 90, Upper: 110, Levels: 5, OrderSize: 0.01}
		s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "halted", Orders: []store.Order{
			{ClientOID: "sold", Side: "sell", Price: 100, Qty: 0.00044, Filled: 0.00044, Status: "filled", ExchangeID: "sold"},
			{ClientOID: "rest", Side: "buy", Price: 95, Qty: 0.01, Status: "open", ExchangeID: "rest"},
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// the lock file exists from the run that halted, as it does on a real disk
	if err := os.WriteFile(filepath.Join(home, "run-g.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
	code, msg, _ := stopOutput(t, e, true)
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if code == 0 {
		t.Fatalf("exit code 0: %q", msg)
	}
	if !strings.Contains(msg, "nothing to sell back") || strings.Contains(msg, "is not closed") {
		t.Errorf("message %q", msg)
	}
	if n := countCalls(fx.calls, "place"); n != 0 {
		t.Errorf("%d orders placed: the bot bought back by itself", n)
	}
}
