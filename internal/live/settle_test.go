package live

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/store"
)

// behind is a venue whose status reads are behind its book: the first
// lag(cid) reads of an order give an old answer. It takes a close without
// saying how it ended, as a futures venue does.
type behind struct {
	*book
	lag     func(cid string) int
	word    string  // the state an old answer gives
	filled  float64 // the filled size it gives
	missing bool    // an old answer does not know the order at all
	tells   bool    // the answer to a close says how it ended, as on spot
	readErr func(cid string) error

	reads  map[string]int
	closes map[string]bool // client order IDs sent as IOC
	events []string        // "cancel" and "read", in order
	asked  []string        // the same with the symbol and both order IDs
}

// lagging is a behind that gives n old answers for each order in cids, or
// for every order when there are none.
func lagging(b *book, n int, cids ...string) *behind {
	v := &behind{book: b, word: StatusOpen, reads: map[string]int{}, closes: map[string]bool{}}
	v.lag = func(cid string) int {
		if len(cids) == 0 {
			return n
		}
		for _, c := range cids {
			if c == cid {
				return n
			}
		}
		return 0
	}
	return v
}

func (v *behind) PlaceOrder(ctx context.Context, r exchangex.PlaceReq) (exchangex.Order, error) {
	o, err := v.book.PlaceOrder(ctx, r)
	if r.IOC {
		v.closes[r.ClientOID] = true
		if !v.tells {
			o.Status, o.Filled = StatusOpen, 0
		}
	}
	return o, err
}

func (v *behind) CancelOrder(ctx context.Context, symbol, id, cid string) error {
	v.events = append(v.events, "cancel")
	v.asked = append(v.asked, "cancel "+symbol+" "+id+" "+cid)
	return v.book.CancelOrder(ctx, symbol, id, cid)
}

func (v *behind) OrderStatus(ctx context.Context, symbol, id, cid string) (exchangex.Order, error) {
	v.events = append(v.events, "read")
	v.asked = append(v.asked, "read "+symbol+" "+id+" "+cid)
	v.reads[cid]++
	if v.readErr != nil {
		if err := v.readErr(cid); err != nil {
			return exchangex.Order{}, err
		}
	}
	o, err := v.book.OrderStatus(ctx, symbol, id, cid)
	if err != nil || v.reads[cid] > v.lag(cid) {
		return o, err
	}
	if v.missing {
		return exchangex.Order{}, exchangex.ErrOrderNotFound
	}
	o.Status, o.Filled = v.word, v.filled
	return o, nil
}

// noPause makes the waits between status reads instant and counts them.
func noPause(t *testing.T) *int {
	t.Helper()
	n, prev := 0, pause
	pause = func(ctx context.Context, d time.Duration) error {
		if d != finalReadGap {
			t.Errorf("waited %v, want %v", d, finalReadGap)
		}
		n++
		return ctx.Err()
	}
	t.Cleanup(func() { pause = prev })
	return &n
}

// held starts bot with its 95 buy filled and recorded: a net size of 1.
func held(t *testing.T, bot *store.Bot) (*book, *store.Runtime, Saver) {
	t.Helper()
	b := newBook(100)
	rt, save, _ := start(t, b, bot)
	b.fill(t, "buy", 95)
	b.pos = []exchangex.Position{{Symbol: "S", Side: "long", Size: 1, EntryPrice: 95}}
	b.free = 3 // the bot bought 1; 2 are the person's own
	if _, err := Step(context.Background(), bot, b, rt, save); err != nil {
		t.Fatal(err)
	}
	if NetSize(rt) != 1 {
		t.Fatalf("net %g", NetSize(rt))
	}
	b.placed = nil
	return b, rt, save
}

// An order that filled right before its cancel is recorded as filled, also
// when the first status reads still show it open or do not find it.
func TestCancelFindsAFillTheFirstReadsMiss(t *testing.T) {
	for _, missing := range []bool{false, true} {
		waits := noPause(t)
		b := newBook(100)
		rt, save, _ := start(t, b, gridBot)
		first := &rt.Orders[0]
		b.cancelErr = func(cid string) error {
			if cid != first.ClientOID {
				return nil
			}
			o := b.orders[cid]
			o.Status, o.Filled = StatusFilled, o.Qty
			return exchangex.ErrOrderNotFound
		}
		v := lagging(b, finalReads-1, first.ClientOID)
		v.missing = missing
		if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
			t.Fatal(err)
		}
		if first.Status != StatusFilled || first.Filled != first.Qty || NetSize(rt) != first.Qty {
			t.Errorf("missing=%v: %+v, net %v; want the fill", missing, *first, NetSize(rt))
		}
		if *waits != finalReads-1 {
			t.Errorf("missing=%v: %d waits, want %d", missing, *waits, finalReads-1)
		}
	}
}

// Several orders can fill during one stop. Every fill counts, and an order that did not fill ends as cancelled.
func TestCancelFindsEveryFillOfSeveralOrders(t *testing.T) {
	for _, missing := range []bool{false, true} {
		noPause(t)
		b := newBook(100)
		rt, save, _ := start(t, b, gridBot)
		fills := map[string]bool{}
		want := 0.0
		for i := range rt.Orders {
			if rt.Orders[i].Side == exchangex.SideBuy {
				fills[rt.Orders[i].ClientOID] = true
				want += rt.Orders[i].Qty
			}
		}
		if len(fills) < 2 || len(fills) == len(rt.Orders) {
			t.Fatalf("%d of %d orders fill; want several, not all", len(fills), len(rt.Orders))
		}
		b.cancelErr = func(cid string) error {
			if !fills[cid] {
				return nil
			}
			o := b.orders[cid]
			o.Status, o.Filled = StatusFilled, o.Qty
			return exchangex.ErrOrderNotFound
		}
		v := lagging(b, finalReads-1)
		v.missing = missing
		if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
			t.Fatal(err)
		}
		for _, o := range rt.Orders {
			if fills[o.ClientOID] && (o.Status != StatusFilled || o.Filled != o.Qty) || !fills[o.ClientOID] && (o.Status != StatusCanceled || o.Filled != 0) {
				t.Errorf("missing=%v: fills=%v, recorded %+v", missing, fills[o.ClientOID], o)
			}
		}
		if NetSize(rt) != want {
			t.Errorf("missing=%v: net %v, want %v", missing, NetSize(rt), want)
		}
	}
}

// Every cancel is sent before any state is read, and all orders wait
// together: a slow venue keeps no order on the book.
func TestCancelsGoOutBeforeAnyRead(t *testing.T) {
	waits := noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	v := lagging(b, finalReads-1)
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	for i := range rt.Orders {
		if v.events[i] != "cancel" {
			t.Fatalf("event %d is a %s; want the %d cancels first", i, v.events[i], len(rt.Orders))
		}
	}
	if *waits != finalReads-1 {
		t.Errorf("%d waits for all orders together, want %d", *waits, finalReads-1)
	}
}

// An order that stays open in every read is not called cancelled: the
// cancel fails, names it, keeps it open with the part it filled, and the
// next one settles it.
func TestCancelFailsWhileTheVenueShowsTheOrderOpen(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	first := &rt.Orders[0]
	v := lagging(b, finalReads, first.ClientOID)
	v.filled = 0.4
	err := CancelAll(context.Background(), gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), first.ClientOID) || !strings.Contains(err.Error(), "still shows") || !strings.Contains(err.Error(), checkVenue) {
		t.Fatalf("error %v, want one naming %s", err, first.ClientOID)
	}
	if first.Status != StatusOpen || first.Filled != 0.4 {
		t.Errorf("%+v, want open with 0.4 filled", *first)
	}
	for _, o := range rt.Orders[1:] {
		if o.Status != StatusCanceled {
			t.Errorf("%s is %s: the other cancels must go on", o.ClientOID, o.Status)
		}
	}
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil || first.Status != StatusCanceled {
		t.Errorf("the next cancel: %v, status %s", err, first.Status)
	}
}

// A state Cuwan has no word for is reported as such: the cancel fails, the
// order keeps that state and the next cancel settles it.
func TestCancelFailsOnAnUnknownState(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	first := &rt.Orders[0]
	v := lagging(b, finalReads, first.ClientOID)
	v.word = StatusUnknown
	err := CancelAll(context.Background(), gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), first.ClientOID) || !strings.Contains(err.Error(), checkVenue) {
		t.Fatalf("error %v, want one that names %s and says what to check", err, first.ClientOID)
	}
	if first.Status != StatusUnknown {
		t.Errorf("status %s, want unknown", first.Status)
	}
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil || first.Status != StatusCanceled {
		t.Errorf("the next cancel: %v, status %s", err, first.Status)
	}
}

// An old order the venue forgot does not keep a bot from stopping.
func TestCancelEndsOnAForgottenOrder(t *testing.T) {
	waits := noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	rt.Orders[0].SentAt = time.Now().Add(-time.Hour)
	v := lagging(b, finalReads, rt.Orders[0].ClientOID)
	v.missing = true
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if rt.Orders[0].Status != StatusFailed || *waits != finalReads-1 {
		t.Errorf("status %s after %d waits", rt.Orders[0].Status, *waits)
	}
}

// The waits end with the context, so a halt keeps its time limit.
func TestCancelWaitsEndWithTheContext(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := lagging(b, 1000)
	err := CancelAll(ctx, gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("error %v", err)
	}
	for _, o := range rt.Orders {
		if v.reads[o.ClientOID] != 1 || o.Status != StatusOpen {
			t.Errorf("%s: %d reads, status %s; want one read and no change", o.ClientOID, v.reads[o.ClientOID], o.Status)
		}
	}
}

// One order that never shows its end does not keep a futures bot from its
// close: the known size is closed reduce-only and the flatten still fails.
// On spot, where a sell has no such limit, nothing is sold.
func TestFlattenWithAnOrderThatNeverSettles(t *testing.T) {
	for name, bot := range map[string]*store.Bot{"futures": futBot(), "spot": gridBot} {
		t.Run(name, func(t *testing.T) {
			noPause(t)
			b, rt, save := held(t, bot)
			v := lagging(b, 1000, rt.Orders[0].ClientOID)
			err := Flatten(context.Background(), bot, v, rt, save)
			if err == nil || !strings.Contains(err.Error(), rt.Orders[0].ClientOID) {
				t.Fatalf("error %v, want one naming the order", err)
			}
			if rt.Status == "stopped" {
				t.Error("the bot is marked stopped")
			}
			want := 0
			if bot.Futures {
				want = 1
			}
			if len(b.placed) != want {
				t.Fatalf("sent %+v, want %d closes", b.placed, want)
			}
			if want == 1 && (!b.placed[0].ReduceOnly || b.placed[0].Qty != 1 || NetSize(rt) != 0) {
				t.Errorf("close %+v, net %g", b.placed[0], NetSize(rt))
			}
		})
	}
}

// A flatten tries the cancels again, so an order that is only slow does not
// make it fail.
func TestFlattenTriesTheCancelsAgain(t *testing.T) {
	noPause(t)
	b, rt, save := held(t, gridBot)
	v := lagging(b, finalReads, rt.Orders[0].ClientOID)
	if err := Flatten(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if rt.Status != "stopped" || NetSize(rt) != 0 || b.free != 2 {
		t.Errorf("status %s, net %g, free %g", rt.Status, NetSize(rt), b.free)
	}
}

// A close is sent once, however late the venue shows that it filled: a
// second one would sell the person's own holding on spot.
func TestCloseIsNotSentAgainWhileItsEndIsUnknown(t *testing.T) {
	for name, bot := range map[string]*store.Bot{"futures": futBot(), "spot": gridBot} {
		for _, missing := range []bool{false, true} {
			for _, late := range []int{finalReads - 1, finalReads} {
				noPause(t)
				b, rt, save := held(t, bot)
				v := lagging(b, 0)
				v.missing = missing
				v.lag = func(cid string) int {
					if v.closes[cid] {
						return late
					}
					return 0
				}
				err := Flatten(context.Background(), bot, v, rt, save)
				if len(b.placed) != 1 || b.placed[0].Qty != 1 {
					t.Fatalf("%s, missing=%v, %d late reads: sent %+v, want one close of 1", name, missing, late, b.placed)
				}
				if err != nil && !strings.Contains(err.Error(), checkVenue) {
					t.Errorf("error %v does not say what to check", err)
				}
				if settled := late < finalReads; settled != (err == nil) || settled != (rt.Status == "stopped") {
					t.Fatalf("%s, missing=%v, %d late reads: error %v, status %s", name, missing, late, err, rt.Status)
				}
				if err := Flatten(context.Background(), bot, v, rt, save); err != nil {
					t.Fatalf("the next flatten: %v", err)
				}
				if len(b.placed) != 1 || NetSize(rt) != 0 || rt.Status != "stopped" {
					t.Errorf("%s, missing=%v: after the next flatten sent %+v, net %g, status %s", name, missing, b.placed, NetSize(rt), rt.Status)
				}
				if !bot.Futures && b.free != 2 {
					t.Errorf("free %g, want the person's own 2", b.free)
				}
			}
		}
	}
}

// A second flatten sends no other close while the end of the first one is
// not known, also when the account holds more than the bot's own size: the
// close still shows open, it has a state Cuwan does not know, or its answer
// was lost and the venue does not find it yet.
func TestNextFlattenWaitsForAnUnsettledClose(t *testing.T) {
	for name, c := range map[string]struct {
		word   string
		lost   bool
		status string // what the runtime keeps
	}{
		"still open":    {word: StatusOpen, status: StatusOpen},
		"unknown state": {word: StatusUnknown, status: StatusUnknown},
		"answer lost":   {lost: true, status: StatusPending},
	} {
		t.Run(name, func(t *testing.T) {
			noPause(t)
			bot := futBot()
			b, rt, save := held(t, bot)
			b.pos[0].Size = 3 // 2 are the person's own
			v := lagging(b, 0)
			v.word, v.missing = c.word, c.lost
			v.lag = func(cid string) int {
				if v.closes[cid] {
					return 1000
				}
				return 0
			}
			if c.lost {
				b.placeErr = func(exchangex.PlaceReq) (bool, error) { return true, errors.New("timeout") }
			}
			for try := 1; try <= 2; try++ {
				err := Flatten(context.Background(), bot, v, rt, save)
				if err == nil || rt.Status == "stopped" || !strings.Contains(err.Error(), checkVenue) {
					t.Fatalf("flatten %d: error %v, status %s; want an error that says what to check", try, err, rt.Status)
				}
				if len(b.placed) != 1 || b.pos[0].Size != 2 {
					t.Fatalf("flatten %d: sent %+v, position %g; want one close and the person's own 2", try, b.placed, b.pos[0].Size)
				}
				if last := rt.Orders[len(rt.Orders)-1]; !last.Close || last.Status != c.status {
					t.Fatalf("flatten %d: %+v, want the close kept as %s", try, last, c.status)
				}
				b.placeErr = nil
			}
		})
	}
}

// A close whose answer was lost has no exchange ID. When it filled, a late
// "not found" does not make the bot forget it.
func TestPendingCloseIsNotForgottenOnALateRead(t *testing.T) {
	noPause(t)
	b, rt, save := held(t, gridBot)
	b.placeErr = func(exchangex.PlaceReq) (bool, error) { return true, errors.New("timeout") }
	v := lagging(b, 0)
	if err := Flatten(context.Background(), gridBot, v, rt, save); err == nil {
		t.Fatal("want the lost answer as an error")
	}
	b.placeErr = nil
	v.missing = true
	v.lag = func(cid string) int {
		if v.closes[cid] {
			return 2 // one read of Reconcile, one after the cancel
		}
		return 0
	}
	if err := Flatten(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if len(b.placed) != 1 || b.free != 2 || NetSize(rt) != 0 {
		t.Errorf("sent %+v, free %g, net %g; want one sell of 1", b.placed, b.free, NetSize(rt))
	}
}

// A grid order sent a moment ago and not found is not taken as gone: it may
// have filled. On spot nothing is sold from a size that may be wrong, and
// once the venue shows the fill the bot sells only what it still holds.
func TestFreshOrderThatIsNotFoundIsUnsettled(t *testing.T) {
	noPause(t)
	b, rt, save := held(t, gridBot) // bought 1, its counter sell at 100 is on the book
	counter := ""
	for _, o := range rt.Orders {
		if o.Parent != "" {
			counter = o.ClientOID
		}
	}
	sell := b.orders[counter]
	sell.Status, sell.Filled = StatusFilled, sell.Qty
	b.free = 2 // that sell took the bot's 1; these are the person's own
	v := lagging(b, flattenTries*finalReads, counter)
	v.missing = true
	err := Flatten(context.Background(), gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), counter) || !strings.Contains(err.Error(), checkVenue) {
		t.Fatalf("error %v, want one that names %s and says what to check", err, counter)
	}
	if len(b.placed) != 0 || rt.Status == "stopped" {
		t.Fatalf("sent %+v, status %s", b.placed, rt.Status)
	}
	if err := Flatten(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if len(b.placed) != 0 || b.free != 2 || NetSize(rt) != 0 || rt.Status != "stopped" {
		t.Errorf("sent %+v, free %g, net %g, status %s; want nothing sold", b.placed, b.free, NetSize(rt), rt.Status)
	}
}

// A close the venue does not find is not taken as gone while it is fresh.
// Once it is old, a close that never arrived is sent again.
func TestFreshCloseThatIsNotFoundIsUnsettled(t *testing.T) {
	noPause(t)
	clock := time.Now()
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })
	b, rt, save := held(t, gridBot)
	b.placeErr = func(exchangex.PlaceReq) (bool, error) { return false, errors.New("timeout") }
	if err := Flatten(context.Background(), gridBot, b, rt, save); err == nil {
		t.Fatal("want the failed send as an error")
	}
	b.placeErr = nil
	clock = clock.Add(pendingGrace - time.Second)
	if err := Flatten(context.Background(), gridBot, b, rt, save); err == nil || len(b.placed) != 1 || rt.Status == "stopped" {
		t.Fatalf("fresh: error %v, sent %+v, status %s", err, b.placed, rt.Status)
	}
	clock = clock.Add(time.Second)
	if err := Flatten(context.Background(), gridBot, b, rt, save); err != nil {
		t.Fatal(err)
	}
	if len(b.placed) != 2 || b.free != 2 || rt.Status != "stopped" {
		t.Errorf("old: sent %+v, free %g, status %s", b.placed, b.free, rt.Status)
	}
}

// On spot a close never sells more than the bot bought, whatever the
// account holds: after several fills, some seen only on a late read, and
// with a close whose end shows late.
func TestSpotCloseNeverSellsMoreThanTheBotBought(t *testing.T) {
	for _, late := range []int{finalReads - 1, finalReads, 1000} {
		noPause(t)
		b, rt, save := held(t, gridBot)
		b.fill(t, "buy", 90) // the bot learns of this one from the read after its cancel
		b.free = 100
		v := lagging(b, 0)
		v.lag = func(cid string) int {
			if v.closes[cid] {
				return late
			}
			return finalReads - 1
		}
		for try := 0; try < 3; try++ {
			_ = Flatten(context.Background(), gridBot, v, rt, save)
		}
		sold := 0.0
		for _, p := range b.placed {
			sold += p.Qty
		}
		if sold != 2 || b.free != 98 {
			t.Errorf("%d late reads: sold %g in %d orders, free %g; the bot bought 2", late, sold, len(b.placed), b.free)
		}
	}
}

// An old answer never takes back a fill that is recorded.
func TestApplyKeepsWhatFilled(t *testing.T) {
	o := store.Order{Qty: 1, Filled: 0.6, Status: StatusOpen}
	apply(&o, exchangex.Order{Status: StatusCanceled, Filled: 0.2})
	if o.Status != StatusCanceled || o.Filled != 0.6 {
		t.Errorf("part filled: %+v", o)
	}
	o = store.Order{Qty: 1, Filled: 1, Status: StatusFilled}
	apply(&o, exchangex.Order{Status: StatusOpen})
	if o.Status != StatusFilled || o.Filled != 1 {
		t.Errorf("filled: %+v", o)
	}
}

// The three limits hold together. Five reads 400 ms apart give a venue
// 1.6 seconds to show how an order ended.
// The second try of a flatten gives a slow order the same time once more.
// The waits of two tries and one close are 4.8 seconds, so a bot is not kept
// long from its close.
func TestFinalReadLimits(t *testing.T) {
	if finalReads != 5 || finalReadGap != 400*time.Millisecond || flattenTries != 2 {
		t.Errorf("%d reads, %v apart, %d tries; want 5, 400ms and 2", finalReads, finalReadGap, flattenTries)
	}
}

// A status read that fails after a cancel says nothing of the order: it may
// have filled. The cancel fails with the venue's error and the order stays
// open in the record; the other orders are cancelled. On spot a flatten then
// sells nothing.
func TestCancelFailsWhenTheReadAfterItFails(t *testing.T) {
	noPause(t)
	b, rt, save := held(t, gridBot)
	first := &rt.Orders[0]
	v := lagging(b, 0)
	noAnswer := errors.New("fake: the venue did not answer")
	v.readErr = func(cid string) error {
		if cid == first.ClientOID {
			return noAnswer
		}
		return nil
	}
	err := CancelAll(context.Background(), gridBot, v, rt, save)
	if !errors.Is(err, noAnswer) || !strings.Contains(err.Error(), first.ClientOID) || !strings.Contains(err.Error(), checkVenue) {
		t.Fatalf("error %v, want the venue's, naming %s", err, first.ClientOID)
	}
	if first.Status != StatusOpen || countStatus(rt, StatusOpen) != 1 {
		t.Errorf("%+v, %d orders open; want this one open and no other", *first, countStatus(rt, StatusOpen))
	}
	if err := Flatten(context.Background(), gridBot, v, rt, save); !errors.Is(err, noAnswer) || len(b.placed) != 0 || rt.Status == "stopped" {
		t.Errorf("flatten: error %v, sent %+v, status %s", err, b.placed, rt.Status)
	}
}

// A close whose status read fails, or whose wait is interrupted, is not
// settled: the flatten fails at once with that cause and sends no other
// close. The next flatten finds how it ended.
func TestCloseIsUnsettledWhenItCannotBeFollowed(t *testing.T) {
	noAnswer := errors.New("fake: the venue did not answer")
	for name, want := range map[string]error{"the read fails": noAnswer, "the wait is interrupted": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			noPause(t)
			b, rt, save := held(t, gridBot)
			v := lagging(b, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if want == noAnswer {
				v.readErr = func(cid string) error {
					if v.closes[cid] {
						return noAnswer
					}
					return nil
				}
			} else {
				cancel()
				v.lag = func(cid string) int {
					if v.closes[cid] {
						return 1
					}
					return 0
				}
			}
			err := Flatten(ctx, gridBot, v, rt, save)
			if !errors.Is(err, want) || !strings.Contains(err.Error(), checkVenue) {
				t.Errorf("error %v, want %v and what to check", err, want)
			}
			if len(b.placed) != 1 || rt.Status == "stopped" {
				t.Fatalf("sent %+v, status %s; want one close and no stop", b.placed, rt.Status)
			}
			if n := v.reads[b.placed[0].ClientOID]; n != 1 {
				t.Errorf("the close was read %d times, want 1", n)
			}
			v.readErr = nil
			if err := Flatten(context.Background(), gridBot, v, rt, save); err != nil {
				t.Fatalf("the next flatten: %v", err)
			}
			if len(b.placed) != 1 || b.free != 2 || rt.Status != "stopped" {
				t.Errorf("after the next flatten: sent %+v, free %g, status %s", b.placed, b.free, rt.Status)
			}
		})
	}
}

// A venue that answers a close with "filled" has settled it: Cuwan does not
// ask again, so a read that would fail does not make the flatten fail.
func TestCloseTheVenueCallsFilledIsNotReadAgain(t *testing.T) {
	noPause(t)
	b, rt, save := held(t, gridBot)
	v := lagging(b, 0)
	v.tells = true
	v.readErr = func(cid string) error {
		if v.closes[cid] {
			return errors.New("fake: the venue did not answer")
		}
		return nil
	}
	if err := Flatten(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if len(b.placed) != 1 || v.reads[b.placed[0].ClientOID] != 0 || NetSize(rt) != 0 || rt.Status != "stopped" {
		t.Errorf("sent %+v, reads %v, net %g, status %s", b.placed, v.reads, NetSize(rt), rt.Status)
	}
}

// A close that filled in part and never shows its end is saved with that
// part, so the next process knows of it.
func TestUnsettledCloseIsSavedWithWhatItFilled(t *testing.T) {
	noPause(t)
	b, rt, _ := held(t, futBot())
	v := lagging(b, 0)
	v.filled = 0.4
	v.lag = func(cid string) int {
		if v.closes[cid] {
			return 1000
		}
		return 0
	}
	var saved []store.Order
	save := func() error { saved = slices.Clone(rt.Orders); return nil }
	if err := Flatten(context.Background(), futBot(), v, rt, save); err == nil {
		t.Fatal("want an error for the unsettled close")
	}
	if last := saved[len(saved)-1]; !last.Close || last.Filled != 0.4 {
		t.Errorf("saved %+v, want the close with 0.4 filled", last)
	}
}

// A flatten that could not save a cancel stops there and says so, also when
// the next save would work: it sends no close from a record that is behind,
// and no cancel a second time.
func TestFlattenStopsAfterAFailedSave(t *testing.T) {
	for name, refused := range map[string]bool{"every cancel goes through": false, "one cancel refused": true} {
		t.Run(name, func(t *testing.T) {
			noPause(t)
			bot := futBot()
			b, rt, _ := held(t, bot)
			left := rt.Orders[0].ClientOID
			tooMany := errors.New("fake: too many requests")
			if refused {
				b.cancelErr = func(cid string) error {
					if cid == left {
						return tooMany
					}
					return nil
				}
			}
			saves, readOnly := 0, errors.New("fake: the cuwan folder is read-only")
			save := func() error {
				if saves++; saves == 1 {
					return readOnly
				}
				return nil
			}
			onBook := countStatus(rt, StatusOpen)
			err := Flatten(context.Background(), bot, b, rt, save)
			if !errors.Is(err, readOnly) || errors.Is(err, tooMany) != refused {
				t.Errorf("error %v, want the failed save, and the refused cancel only when there is one", err)
			}
			if len(b.placed) != 0 || rt.Status == "stopped" {
				t.Errorf("sent %+v, status %s; want no close and no stop", b.placed, rt.Status)
			}
			if b.cancels != onBook {
				t.Errorf("%d cancels for %d orders", b.cancels, onBook)
			}
		})
	}
}

// When an order does not settle and the close fails too, the error holds
// both: a person has two things to look at.
func TestFlattenNamesTheOrderAndTheFailedClose(t *testing.T) {
	noPause(t)
	bot := futBot()
	b, rt, save := held(t, bot)
	b.pos[0].Size = 0.5 // less than the bot's own 1
	left := rt.Orders[0].ClientOID
	err := Flatten(context.Background(), bot, lagging(b, 1000, left), rt, save)
	if err == nil || !strings.Contains(err.Error(), left) || !strings.Contains(err.Error(), "does not cover") {
		t.Errorf("error %v, want one that names %s and the close", err, left)
	}
	if len(b.placed) != 0 || rt.Status == "stopped" {
		t.Errorf("sent %+v, status %s", b.placed, rt.Status)
	}
}

// Of several failures the first is reported: the later ones often only
// follow from it.
func TestCancelAllReportsTheFirstFailures(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, _, _ := start(t, b, gridBot)
	firstCancel, laterCancel := errors.New("fake: too many requests"), errors.New("fake: the key is turned off")
	refused := map[string]error{rt.Orders[1].ClientOID: firstCancel, rt.Orders[3].ClientOID: laterCancel}
	b.cancelErr = func(cid string) error { return refused[cid] }
	firstSave, laterSave := errors.New("fake: the disk is full"), errors.New("fake: the folder is gone")
	saves := 0
	save := func() error {
		if saves++; saves == 1 {
			return firstSave
		}
		return laterSave
	}
	err := CancelAll(context.Background(), gridBot, b, rt, save)
	if !errors.Is(err, firstCancel) || !errors.Is(err, firstSave) || errors.Is(err, laterCancel) || errors.Is(err, laterSave) {
		t.Fatalf("error %v, want the first refusal and the first failed save only", err)
	}
	for cid := range refused {
		if !strings.Contains(err.Error(), cid) {
			t.Errorf("error %v does not name %s", err, cid)
		}
	}
	if saves != 3 {
		t.Errorf("%d saves, want one for each of the 3 cancelled orders", saves)
	}
}

// Every cancel and every read names the symbol and both IDs of the order:
// some venues find an order by its exchange ID only, and only on its symbol.
func TestFlattenAsksBySymbolAndBothIDs(t *testing.T) {
	noPause(t)
	bot := futBot()
	b, rt, save := held(t, bot)
	want := map[string]bool{}
	for _, o := range rt.Orders {
		if o.Status == StatusOpen {
			want["cancel S "+o.ExchangeID+" "+o.ClientOID] = true
			want["read S "+o.ExchangeID+" "+o.ClientOID] = true
		}
	}
	v := lagging(b, 0)
	if err := Flatten(context.Background(), bot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	last := rt.Orders[len(rt.Orders)-1]
	if !last.Close || last.ExchangeID == "" {
		t.Fatalf("%+v, want the close with its exchange ID", last)
	}
	want["read S "+last.ExchangeID+" "+last.ClientOID] = true
	got := map[string]bool{}
	for _, a := range v.asked {
		got[a] = true
		if !want[a] {
			t.Errorf("asked the venue %q", a)
		}
	}
	for a := range want {
		if !got[a] {
			t.Errorf("never asked the venue %q", a)
		}
	}
}

// On futures a grid order sent a moment ago and not found does not keep the
// protective close from being sent: the size the bot knows of is closed
// reduce-only, and the flatten still fails, naming the order.
func TestFreshOrderThatIsNotFoundDoesNotKeepAFuturesClose(t *testing.T) {
	noPause(t)
	bot := futBot()
	b, rt, save := held(t, bot)
	counter := ""
	for _, o := range rt.Orders {
		if o.Parent != "" {
			counter = o.ClientOID
		}
	}
	v := lagging(b, 1000, counter)
	v.missing = true
	err := Flatten(context.Background(), bot, v, rt, save)
	if counter == "" || err == nil || !strings.Contains(err.Error(), counter) || !strings.Contains(err.Error(), checkVenue) {
		t.Fatalf("error %v, want one that names %q and says what to check", err, counter)
	}
	if len(b.placed) != 1 || !b.placed[0].ReduceOnly || b.placed[0].Side != "sell" || b.placed[0].Qty != 1 {
		t.Fatalf("sent %+v, want one reduce-only sell of 1", b.placed)
	}
	if NetSize(rt) != 0 || b.pos[0].Size != 0 || rt.Status == "stopped" {
		t.Errorf("net %g, position %g, status %s", NetSize(rt), b.pos[0].Size, rt.Status)
	}
}

// The book may be behind the fill the run has recorded: a step keeps the
// larger one, and takes a new fill from the book.
func TestStepKeepsARecordedFill(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	o := &rt.Orders[0]
	o.Filled = 0.6
	for _, c := range []struct{ book, want float64 }{{0.2, 0.6}, {0.7, 0.7}} {
		b.orders[o.ClientOID].Filled = c.book
		if _, err := Step(context.Background(), gridBot, b, rt, save); err != nil {
			t.Fatal(err)
		}
		if o.Filled != c.want || o.Status != StatusOpen {
			t.Errorf("the book says %g: %+v, want %g filled", c.book, *o, c.want)
		}
	}
}

// A counter order the venue refuses never existed, so it does not keep a spot
// bot from its protective close. One whose answer is unclear may exist and
// may have filled, so there the close waits.
func TestSpotCloseAfterACounterOrderThatDidNotGoThrough(t *testing.T) {
	for _, refused := range []bool{true, false} {
		noPause(t)
		b := newBook(100)
		rt, save, _ := start(t, b, gridBot)
		b.fill(t, "buy", 95)
		b.free = 1
		b.placeErr = func(r exchangex.PlaceReq) (bool, error) {
			if r.IOC {
				return true, nil
			}
			err := errors.New("fake: not taken")
			if refused {
				err = exchangex.Refused(err)
			}
			return false, err
		}
		if _, err := Step(context.Background(), gridBot, b, rt, save); err == nil {
			t.Fatal("the counter order went through")
		}
		last := rt.Orders[len(rt.Orders)-1]
		if last.Status != StatusPending || last.Refused != refused {
			t.Fatalf("refused=%v: recorded %+v; want it pending, so its level waits", refused, last)
		}
		b.placed = nil
		err := Flatten(context.Background(), gridBot, b, rt, save)
		if refused && (err != nil || len(b.placed) != 1 || b.free != 0 || NetSize(rt) != 0 || rt.Status != "stopped") {
			t.Errorf("refused: error %v, sent %+v, free %g, net %g, status %s", err, b.placed, b.free, NetSize(rt), rt.Status)
		}
		if !refused && (err == nil || !strings.Contains(err.Error(), last.ClientOID) || len(b.placed) != 0 || rt.Status == "stopped") {
			t.Errorf("unclear: error %v, sent %+v, status %s", err, b.placed, rt.Status)
		}
	}
}

// An order the venue finds after all counts as it is, also when the answer
// to its send was a refusal.
func TestRefusedOrderThatTheVenueFindsCounts(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	o := &rt.Orders[0]
	o.Status, o.Refused = StatusPending, true
	b.orders[o.ClientOID].Status, b.orders[o.ClientOID].Filled = StatusFilled, o.Qty
	if err := CancelAll(context.Background(), gridBot, b, rt, save); err != nil {
		t.Fatal(err)
	}
	if o.Status != StatusFilled || o.Refused || NetSize(rt) != o.Qty {
		t.Errorf("recorded %+v, net %g", *o, NetSize(rt))
	}
}

// When the venue does not answer about a pending order, the error names it.
func TestReconcileNamesTheOrderItCannotRead(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	rt.Orders[1].Status = StatusPending
	v := lagging(b, 0)
	v.readErr = func(string) error { return errors.New("fake: no answer") }
	err := Reconcile(context.Background(), gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), rt.Orders[1].ClientOID) || !strings.Contains(err.Error(), "no answer") {
		t.Errorf("error %v", err)
	}
}
