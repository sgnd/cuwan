package live

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/store"
)

func TestCloseErrorSaysWhatFailed(t *testing.T) {
	cause := errors.New("fake: cause")
	err := error(&CloseError{Err: cause})
	if err.Error() != "live: protective close failed: fake: cause" || !errors.Is(err, cause) {
		t.Errorf("%q", err)
	}
}

// A quote amount buys nothing at a price of zero, so there is no size.
func TestOrderQtyFromAQuoteAmount(t *testing.T) {
	bot := &store.Bot{QuoteAmount: 50}
	if q, err := OrderQty(bot, 100); err != nil || q != 0.5 {
		t.Errorf("at 100: %g, %v", q, err)
	}
	for _, px := range []float64{0, -1} {
		if q, err := OrderQty(bot, px); !errors.Is(err, ErrNoSize) {
			t.Errorf("at %g: %g, %v", px, q, err)
		}
	}
}

func TestGridPricesEdges(t *testing.T) {
	for _, c := range []struct {
		lo, hi float64
		levels int
		want   []float64
	}{
		{0, 10, 3, nil},
		{10, 10, 3, nil},
		{10, 9, 3, nil},
		{10, 20, 1, nil},
		{10, 20, 2, []float64{10, 20}},
		{10, 20, 3, []float64{10, 15, 20}},
	} {
		got, err := gridPrices(c.lo, c.hi, c.levels)
		if (err == nil) != (c.want != nil) || len(got) != len(c.want) {
			t.Errorf("%g to %g, %d levels: %v, %v; want %v", c.lo, c.hi, c.levels, got, err, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%g to %g, %d levels: %v, want %v", c.lo, c.hi, c.levels, got, c.want)
			}
		}
	}
}

// noRules is a venue that does not answer what its rules are.
type noRules struct{ *book }

func (noRules) Rules(context.Context, string) (exchangex.SymbolRules, error) {
	return exchangex.SymbolRules{}, errors.New("fake: no rules")
}

// An order that is refused before it is recorded has no index.
func TestPlaceWithoutARecordHasNoIndex(t *testing.T) {
	b := newBook(100)
	req := exchangex.PlaceReq{Symbol: "S", Side: exchangex.SideBuy, Price: 100, Qty: 1, ClientOID: "c"}
	small := req
	small.Qty = 1e-9
	for name, c := range map[string]struct {
		ex  exchangex.Exchange
		req exchangex.PlaceReq
	}{"no rules": {noRules{b}, req}, "too small": {b, small}} {
		rt := &store.Runtime{}
		i, err := place(context.Background(), c.ex, rt, func() error { return nil }, c.req, false, false, "")
		if err == nil || i != -1 || len(rt.Orders) != 0 || len(b.placed) != 0 {
			t.Errorf("%s: index %d, error %v, recorded %d, sent %d", name, i, err, len(rt.Orders), len(b.placed))
		}
	}
}

// The grid buys below the price it is split at and sells at it and above,
// and it ends between two orders when it is told to stop.
func TestPlaceGridSidesAndStop(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	for _, o := range rt.Orders {
		if want := map[bool]string{true: exchangex.SideBuy, false: exchangex.SideSell}[o.Price < 100]; o.Side != want {
			t.Errorf("the order at %g is a %s, want a %s", o.Price, o.Side, want)
		}
	}

	b, rt = newBook(100), &store.Runtime{Bot: "g", Status: "running"}
	told, asked := errors.New("told to stop"), 0
	err := PlaceGrid(context.Background(), gridBot, b, rt, save, 100, func() error {
		if asked++; asked > 2 {
			return told
		}
		return nil
	})
	if !errors.Is(err, told) || len(b.placed) != 2 || len(rt.Orders) != 2 {
		t.Errorf("error %v, sent %d, recorded %d; want 2 orders", err, len(b.placed), len(rt.Orders))
	}
}

// A pending order counts as never sent at the third lookup that misses it
// and two minutes after it was sent, not before either.
func TestPendingOrderIsGivenUpAtBothLimits(t *testing.T) {
	if pendingMisses != 3 || pendingGrace != 2*time.Minute {
		t.Fatalf("%d misses over %v, want 3 over 2m", pendingMisses, pendingGrace)
	}
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	prev := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = prev })
	for _, c := range []struct {
		misses int // before this lookup
		age    time.Duration
		want   string
	}{
		{2, 2 * time.Minute, StatusFailed},
		{1, 2 * time.Minute, StatusPending},
		{2, 2*time.Minute - time.Nanosecond, StatusPending},
	} {
		rt := &store.Runtime{Orders: []store.Order{{ClientOID: "c", Status: StatusPending, Misses: c.misses, SentAt: at.Add(-c.age)}}}
		if err := Reconcile(context.Background(), gridBot, newBook(100), rt, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if got := rt.Orders[0].Status; got != c.want {
			t.Errorf("miss %d after %v: %s, want %s", c.misses+1, c.age, got, c.want)
		}
	}
}

// A venue that calls an order filled without a size filled all of it; a
// size it gives is kept.
func TestApplyFilledWithAndWithoutASize(t *testing.T) {
	for got, want := range map[float64]float64{0: 1, 0.4: 0.4} {
		o := store.Order{Qty: 1, Status: StatusOpen}
		apply(&o, exchangex.Order{Status: StatusFilled, Filled: got})
		if o.Status != StatusFilled || o.Filled != want {
			t.Errorf("size %g: %+v, want %g filled", got, o, want)
		}
	}
}

// oneID is a venue whose list of open orders gives one of the two IDs only,
// and that answers no read of a single order.
type oneID struct {
	*book
	open []exchangex.Order
}

func (v oneID) OpenOrders(context.Context, string) ([]exchangex.Order, error) { return v.open, nil }
func (oneID) OrderStatus(context.Context, string, string, string) (exchangex.Order, error) {
	return exchangex.Order{}, errors.New("fake: read one by one")
}

// An open order is found in the venue's list by either ID, and an ID that
// is missing on both sides matches nothing.
func TestSyncBookFindsAnOrderByEitherID(t *testing.T) {
	for name, c := range map[string]struct {
		order  store.Order
		listed exchangex.Order
		found  bool
	}{
		"exchange ID":     {store.Order{ExchangeID: "7", ClientOID: "c"}, exchangex.Order{ID: "7", Filled: 0.4}, true},
		"client order ID": {store.Order{ExchangeID: "7", ClientOID: "c"}, exchangex.Order{ClientOID: "c", Filled: 0.4}, true},
		"not known yet":   {store.Order{ClientOID: "c"}, exchangex.Order{ID: "7", ClientOID: "c", Filled: 0.4}, true},
		"another order":   {store.Order{ExchangeID: "7", ClientOID: "c"}, exchangex.Order{ID: "8", ClientOID: "d", Filled: 0.4}, false},
		"no ID at all":    {store.Order{}, exchangex.Order{Filled: 0.4}, false},
	} {
		c.order.Qty, c.order.Status = 1, StatusOpen
		rt := &store.Runtime{Orders: []store.Order{c.order}}
		err := syncBook(context.Background(), gridBot, oneID{newBook(100), []exchangex.Order{c.listed}}, rt, func() error { return nil })
		if c.found && (err != nil || rt.Orders[0].Filled != 0.4) {
			t.Errorf("%s: %v, filled %g, want it found with 0.4", name, err, rt.Orders[0].Filled)
		}
		if !c.found && (err == nil || rt.Orders[0].Filled != 0) {
			t.Errorf("%s: %v, filled %g, want it read by itself", name, err, rt.Orders[0].Filled)
		}
	}
}

// Every order that left the book is recorded in one pass, and a save that
// fails ends the pass.
func TestSyncBookRecordsEveryOrderThatLeft(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	b.fill(t, "buy", 90)
	b.fill(t, "buy", 95)
	if err := syncBook(context.Background(), gridBot, b, rt, save); err != nil || NetSize(rt) != 2 {
		t.Errorf("error %v, net %g, want 2", err, NetSize(rt))
	}
	b.fill(t, "sell", 105)
	full := errors.New("fake: the disk is full")
	if err := syncBook(context.Background(), gridBot, b, rt, func() error { return full }); !errors.Is(err, full) {
		t.Errorf("error %v, want the failed save", err)
	}
}

// A counter order has a price above zero, or there is none.
func TestRefillPlacesNothingAtZero(t *testing.T) {
	for price, sent := range map[float64]int{5: 0, 10: 1} { // one level is 5
		b := newBook(100)
		rt := &store.Runtime{Orders: []store.Order{{ClientOID: "c", Side: exchangex.SideSell, Price: price, Qty: 1, Filled: 1, Status: StatusFilled}}}
		if err := refill(context.Background(), gridBot, b, rt, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if len(b.placed) != sent || !rt.Orders[0].Countered {
			t.Errorf("a sell filled at %g: sent %+v, want %d", price, b.placed, sent)
		}
	}
}

func TestSoldNoteEdges(t *testing.T) {
	spot, futures := &store.Bot{Symbol: "S"}, &store.Bot{Symbol: "S", Futures: true}
	sold := func(q float64) *store.Runtime {
		return &store.Runtime{Orders: []store.Order{{Side: exchangex.SideSell, Filled: q}}}
	}
	if got := SoldNote(spot, sold(1)); !strings.Contains(got, "the bot sold 1 S more than it bought") {
		t.Errorf("sold 1: %q", got)
	}
	if SoldNote(spot, sold(Eps)) == "" {
		t.Error("the smallest size has no note")
	}
	for name, got := range map[string]string{
		"nothing": SoldNote(spot, sold(0)), "under the smallest size": SoldNote(spot, sold(Eps/2)), "futures": SoldNote(futures, sold(1)),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// Each try of a close goes further through the book, below the price for a
// sell and above it for a buy.
func TestCloseTriesWiderPrices(t *testing.T) {
	noPause(t)
	for side, want := range map[string][]float64{exchangex.SideSell: {99.5, 99, 98.5}, exchangex.SideBuy: {100.5, 101, 101.5}} {
		b := newBook(100)
		b.noClose = true
		size, opened := 1.0, exchangex.SideBuy
		if side == exchangex.SideBuy {
			size, opened = -1, exchangex.SideSell
		}
		b.pos = []exchangex.Position{{Symbol: "S", Size: size}}
		rt := &store.Runtime{Orders: []store.Order{{Side: opened, Qty: 1, Filled: 1, Status: StatusFilled}}}
		bot := &store.Bot{Name: "g", Symbol: "S", Futures: true}
		if err := closeNet(context.Background(), bot, b, rt, func() error { return nil }); err == nil {
			t.Errorf("%s: a close that filled nothing passed", side)
		}
		if len(b.placed) != len(want) {
			t.Fatalf("%s: %d closes, want %d", side, len(b.placed), len(want))
		}
		for i, r := range b.placed {
			if r.Side != side || math.Abs(r.Price-want[i]) > 1e-9 {
				t.Errorf("close %d is a %s at %g, want a %s at %g", i+1, r.Side, r.Price, side, want[i])
			}
		}
	}
}

// free is a spot venue that answers the balance reads with these, in order.
type free struct {
	*book
	left []float64
}

func (v *free) Balances(context.Context) ([]exchangex.Balance, error) {
	f := v.left[0]
	if len(v.left) > 1 {
		v.left = v.left[1:]
	}
	return []exchangex.Balance{{Asset: "B", Free: f}}, nil
}

// The smallest size still counts as a position, in every check of a close.
func TestCloseOfTheSmallestSize(t *testing.T) {
	noPause(t)
	for name, c := range map[string]struct {
		size    float64
		free    []float64
		noFill  bool
		want    string // "" when the close passes
		notSent bool
	}{
		"sold":                       {size: Eps, free: []float64{Eps, 0}},
		"under it":                   {size: Eps / 2, free: []float64{0}, notSent: true},
		"not filled":                 {size: Eps, free: []float64{Eps}, noFill: true, want: "still open after 3 close tries"},
		"nothing at the venue":       {size: Eps, free: []float64{0}, want: "does not cover", notSent: true},
		"one step short is accepted": {size: 2 * Eps, free: []float64{Eps, 0}},
		"down by one step less":      {size: 2 * Eps, free: []float64{2 * Eps, Eps}},
		"not down":                   {size: 1, free: []float64{1, 1}, want: "not down by the bot's 1"},
	} {
		b := newBook(100)
		b.rules = exchangex.SymbolRules{Base: "B"}
		b.noClose = c.noFill
		rt := &store.Runtime{Orders: []store.Order{{Side: exchangex.SideBuy, Qty: c.size, Filled: c.size, Status: StatusFilled}}}
		err := closeNet(context.Background(), gridBot, &free{b, c.free}, rt, func() error { return nil })
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", name, err, c.want)
		}
		if (len(b.placed) == 0) != c.notSent {
			t.Errorf("%s: sent %+v", name, b.placed)
		}
	}
}
