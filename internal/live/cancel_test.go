package live

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
)

// behind is a venue whose status reads are behind its book: the first stale
// reads after a cancel still show the order open with nothing filled.
type behind struct {
	*book
	stale int    // how many reads are behind
	word  string // what those reads say
	reads int
}

func (b *behind) OrderStatus(ctx context.Context, symbol, id, cid string) (exchangex.Order, error) {
	o, err := b.book.OrderStatus(ctx, symbol, id, cid)
	b.reads++
	if err == nil && b.reads <= b.stale {
		o.Status, o.Filled = b.word, 0
	}
	return o, err
}

// noPause makes the waits between status reads instant and counts them.
func noPause(t *testing.T) *int {
	t.Helper()
	n, prev := 0, pause
	pause = func(ctx context.Context, d time.Duration) error {
		if d != cancelReadGap {
			t.Errorf("waited %v, want %v", d, cancelReadGap)
		}
		n++
		return ctx.Err()
	}
	t.Cleanup(func() { pause = prev })
	return &n
}

// An order that filled right before its cancel is recorded as filled, also
// when the venue's first status reads still show it open.
func TestCancelFindsAFillTheFirstReadsMiss(t *testing.T) {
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
	v := &behind{book: b, stale: cancelReads - 1, word: StatusOpen}
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if first.Status != StatusFilled || first.Filled != first.Qty || NetSize(rt) == 0 {
		t.Errorf("%+v, net %v; want the fill", *first, NetSize(rt))
	}
	if *waits != cancelReads-1 {
		t.Errorf("%d waits, want %d", *waits, cancelReads-1)
	}
}

// An order that stays open in every read is not called cancelled: the
// cancel fails, names it and leaves it open, and the next one settles it.
func TestCancelFailsWhileTheVenueShowsTheOrderOpen(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	first := &rt.Orders[0]
	v := &behind{book: b, stale: cancelReads, word: StatusOpen}
	err := CancelAll(context.Background(), gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), first.ClientOID) || !strings.Contains(err.Error(), "still shows") {
		t.Fatalf("error %v, want one naming %s", err, first.ClientOID)
	}
	if first.Status != StatusOpen {
		t.Errorf("status %s, want open", first.Status)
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

// A state Cuwan has no word for does not keep a bot from stopping: after
// the same reads the order counts as cancelled, as its cancel was taken.
func TestCancelEndsOnAnUnknownState(t *testing.T) {
	noPause(t)
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	v := &behind{book: b, stale: cancelReads, word: StatusUnknown}
	if err := CancelAll(context.Background(), gridBot, v, rt, save); err != nil {
		t.Fatal(err)
	}
	if rt.Orders[0].Status != StatusCanceled {
		t.Errorf("status %s", rt.Orders[0].Status)
	}
}

// The waits end with the context, so a halt keeps its time limit.
func TestCancelWaitsEndWithTheContext(t *testing.T) {
	b := newBook(100)
	rt, save, _ := start(t, b, gridBot)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := &behind{book: b, stale: 1000, word: StatusOpen}
	err := CancelAll(ctx, gridBot, v, rt, save)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("error %v", err)
	}
	if v.reads != len(rt.Orders) || rt.Orders[0].Status != StatusOpen {
		t.Errorf("%d reads, status %s; want one read an order and no change", v.reads, rt.Orders[0].Status)
	}
}
