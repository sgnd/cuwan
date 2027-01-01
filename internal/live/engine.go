// Package live runs a grid bot against a venue driver.
//
// Rules the engine keeps:
//   - Every order is saved as "pending" before it is sent, and saved again
//     once the venue answers. A pending order is found again by its client
//     order ID, so a timed-out send is never lost.
//   - An order that left the book counts as filled only when the venue says
//     so (OrderStatus).
//   - The guard runs first on every step, before any exit setting, and has
//     no switch. A failed protective close is a CloseError: the caller halts
//     the bot and tells a person.
package live

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/store"
)

// Order states kept in the runtime, beside the venue's open, filled,
// canceled and unknown.
const (
	StatusPending  = "pending" // saved, send not confirmed
	StatusOpen     = exchangex.StatusOpen
	StatusFilled   = exchangex.StatusFilled
	StatusCanceled = exchangex.StatusCanceled
	StatusFailed   = "failed" // the venue never got it
	StatusUnknown  = exchangex.StatusUnknown
)

const (
	// MaxLeverage is the futures leverage cap. It has no switch.
	MaxLeverage = 20.0
	// closeSlip makes a close's limit price cross the book.
	closeSlip = 0.005
	// closeAttempts is how many IOC closes are tried, each with a wider price.
	closeAttempts = 3
	// A pending order counts as never sent only after pendingMisses lookups
	// over at least pendingGrace.
	pendingMisses = 3
	pendingGrace  = 2 * time.Minute
	// An order whose end is due (cancelled, or sent as IOC) is read up to
	// finalReads times, finalReadGap apart, until the venue shows its end.
	finalReads   = 5
	finalReadGap = 400 * time.Millisecond
	// flattenTries is how often a flatten tries to cancel the bot's orders.
	flattenTries = 2
	// Eps is the size below which a position counts as flat.
	Eps = 1e-12
)

// now is the clock; tests replace it.
var now = time.Now

// pause waits for d, or until ctx ends; tests replace it.
var pause = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Saver persists the runtime. The engine calls it before and after every
// order it sends.
type Saver func() error

// CloseError means a protective close failed. Halt and alert.
type CloseError struct{ Err error }

func (e *CloseError) Error() string { return "live: protective close failed: " + e.Err.Error() }
func (e *CloseError) Unwrap() error { return e.Err }

// Result says whether the bot stopped during a step, and why.
type Result struct {
	Stopped bool
	Reason  string
}

// ErrNoSize means the bot has neither an order size nor a quote amount.
var ErrNoSize = errors.New("live: the bot has no order size; set --order-size (base asset) or --quote-amount (quote asset)")

// OrderQty is the size of one grid order at price px: the bot's order size,
// or its quote amount divided by px. There is no default size.
func OrderQty(bot *store.Bot, px float64) (float64, error) {
	switch {
	case bot.OrderSize > 0:
		return bot.OrderSize, nil
	case bot.QuoteAmount > 0 && px > 0:
		return bot.QuoteAmount / px, nil
	}
	return 0, ErrNoSize
}

// CapLeverage clamps leverage to MaxLeverage.
func CapLeverage(lev float64) float64 { return math.Min(lev, MaxLeverage) }

// clientOID is a client order ID unique to this run, price, side and count.
func clientOID(bot *store.Bot, rt *store.Runtime, px float64, side string) string {
	raw := fmt.Sprintf("cuwan|%s|%s|%.8f|%s|%d", bot.Name, RunID(rt), px, side, len(rt.Orders)+1)
	sum := sha256.Sum256([]byte(raw))
	return "cw" + hex.EncodeToString(sum[:10])
}

// RunID returns the run's random ID, making one on first use.
func RunID(rt *store.Runtime) string {
	if rt.Meta == nil {
		rt.Meta = map[string]string{}
	}
	if rt.Meta["run_id"] == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		rt.Meta["run_id"] = hex.EncodeToString(b)
	}
	return rt.Meta["run_id"]
}

// gridPrices are the bot's levels from lower to upper inclusive.
func gridPrices(lo, hi float64, levels int) ([]float64, error) {
	if lo <= 0 || hi <= lo {
		return nil, fmt.Errorf("live: need 0 < lower < upper")
	}
	if levels < 2 {
		return nil, fmt.Errorf("live: levels must be at least 2")
	}
	step := (hi - lo) / float64(levels-1)
	out := make([]float64, levels)
	for i := range out {
		out[i] = lo + step*float64(i)
	}
	out[levels-1] = hi
	return out, nil
}

// place fits the order to the venue filters, saves it as pending, sends it,
// then saves the answer. crossing marks an order meant to fill at once.
func place(ctx context.Context, ex exchangex.Exchange, rt *store.Runtime, save Saver, req exchangex.PlaceReq, crossing, isClose bool, parent string) (int, error) {
	rules, err := ex.Rules(ctx, req.Symbol)
	if err != nil {
		return -1, err
	}
	if req, err = roundReq(req, rules, crossing); err != nil {
		return -1, err
	}
	rt.Orders = append(rt.Orders, store.Order{
		ClientOID: req.ClientOID, Side: req.Side, Price: req.Price, Qty: req.Qty,
		ReduceOnly: req.ReduceOnly, Close: isClose, Status: StatusPending, SentAt: now(), Parent: parent,
	})
	i := len(rt.Orders) - 1
	if err := save(); err != nil {
		return i, err // nothing sent
	}
	o, err := ex.PlaceOrder(ctx, req)
	if err != nil {
		err = fmt.Errorf("place %s: %w (kept as pending; found again by client order ID)", req.ClientOID, err)
		if errors.Is(err, exchangex.ErrRefused) {
			// It stays pending, so its grid level waits before the next try.
			rt.Orders[i].Refused = true
			return i, joined(err, save())
		}
		return i, err
	}
	rt.Orders[i].ExchangeID = o.ID
	rt.Orders[i].Status = StatusOpen
	if o.Status == StatusFilled {
		rt.Orders[i].Status = StatusFilled
		rt.Orders[i].Filled = req.Qty
	}
	return i, save()
}

// PlaceGrid places the grid around mid, one order at a time. Before each
// order it calls stop, when there is one, and returns the error stop gives:
// the placing then ends between two orders, never inside one.
func PlaceGrid(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver, mid float64, stop func() error) error {
	lo, hi := Bounds(bot, rt)
	prices, err := gridPrices(lo, hi, bot.Levels)
	if err != nil {
		return err
	}
	for _, px := range prices {
		if stop != nil {
			if err := stop(); err != nil {
				return err
			}
		}
		side := exchangex.SideSell
		if px < mid {
			side = exchangex.SideBuy
		}
		qty, err := OrderQty(bot, px)
		if err != nil {
			return err
		}
		req := exchangex.PlaceReq{Symbol: bot.Symbol, Side: side, Price: px, Qty: qty, ClientOID: clientOID(bot, rt, px, side)}
		if _, err := place(ctx, ex, rt, save, req, false, false, ""); err != nil {
			return err
		}
	}
	return nil
}

// Reconcile resolves pending orders by client order ID.
func Reconcile(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	changed := false
	for i := range rt.Orders {
		o := &rt.Orders[i]
		if o.Status != StatusPending {
			continue
		}
		got, err := ex.OrderStatus(ctx, bot.Symbol, "", o.ClientOID)
		if errors.Is(err, exchangex.ErrOrderNotFound) {
			// Right after a timeout the venue may not know the order yet.
			o.Misses++
			if o.Misses >= pendingMisses && now().Sub(o.SentAt) >= pendingGrace {
				o.Status = StatusFailed
				reopenParent(rt, o.Parent) // its grid level gets a new counter order
			}
			changed = true
			continue
		}
		if err != nil {
			return fmt.Errorf("status of %s: %w", o.ClientOID, err)
		}
		apply(o, got)
		changed = true
	}
	if changed {
		return save()
	}
	return nil
}

// apply copies a venue answer onto a runtime order. A venue may answer from
// a copy that is behind its book, so a fill that is recorded never shrinks
// and a filled order stays filled.
func apply(o *store.Order, got exchangex.Order) {
	o.Refused = false // the venue has it, whatever it said before
	if got.ID != "" {
		o.ExchangeID = got.ID
	}
	o.Filled = math.Max(o.Filled, got.Filled)
	if o.Status == StatusFilled {
		return
	}
	o.Status = got.Status
	if got.Status == StatusFilled && o.Filled == 0 {
		o.Filled = o.Qty
	}
}

// final reports whether a venue state ends an order.
func final(status string) bool { return status == StatusFilled || status == StatusCanceled }

// Step reconciles, runs the guard, applies the exits, and refills filled
// grid orders.
func Step(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) (Result, error) {
	if rt.Meta == nil {
		rt.Meta = map[string]string{}
	}
	if err := Reconcile(ctx, bot, ex, rt, save); err != nil {
		return Result{}, err
	}
	t, err := ex.Ticker(ctx, bot.Symbol)
	if err != nil {
		return Result{}, err
	}
	rt.Meta["last_price"] = fmt.Sprintf("%g", t.Price)

	reason, err := guard(ctx, bot, ex, rt, t.Price)
	if err != nil {
		return Result{}, err
	}
	if reason != "" {
		rt.Meta["guard"] = reason
		if err := Flatten(ctx, bot, ex, rt, save); err != nil {
			return Result{}, &CloseError{Err: err}
		}
		return Result{Stopped: true, Reason: withSoldNote(reason, bot, rt)}, nil
	}
	// Range exits run only after the guard, so no exit setting can skip it.
	if res, done, err := exits(ctx, bot, ex, rt, save, t.Price); done || err != nil {
		return res, err
	}
	if err := syncBook(ctx, bot, ex, rt, save); err != nil {
		return Result{}, err
	}
	return Result{}, refill(ctx, bot, ex, rt, save)
}

// syncBook updates open grid orders from the book, asking the venue about each
// order that left it.
func syncBook(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	open, err := ex.OpenOrders(ctx, bot.Symbol)
	if err != nil {
		return err
	}
	onBook := map[string]exchangex.Order{}
	for _, o := range open {
		if o.ID != "" {
			onBook["id:"+o.ID] = o
		}
		if o.ClientOID != "" {
			onBook["cid:"+o.ClientOID] = o
		}
	}
	for i := range rt.Orders {
		o := rt.Orders[i]
		if (o.Status != StatusOpen && o.Status != StatusUnknown) || o.Close {
			continue
		}
		b, ok := onBook["id:"+o.ExchangeID]
		if !ok || o.ExchangeID == "" {
			b, ok = onBook["cid:"+o.ClientOID]
			ok = ok && o.ClientOID != ""
		}
		if ok {
			rt.Orders[i].Filled = math.Max(o.Filled, b.Filled) // partial fills count toward the net size
			continue
		}
		got, err := ex.OrderStatus(ctx, bot.Symbol, o.ExchangeID, o.ClientOID)
		if err != nil {
			return err
		}
		apply(&rt.Orders[i], got)
		if err := save(); err != nil {
			return err
		}
	}
	return nil
}

// refill gives every filled grid order one counter order one level away,
// however it got filled.
func refill(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	step := gridStep(bot)
	for i, n := 0, len(rt.Orders); i < n; i++ {
		o := rt.Orders[i]
		if o.Status != StatusFilled || o.Close || o.Countered {
			continue
		}
		opp, px := exchangex.SideSell, o.Price+step
		if o.Side == exchangex.SideSell {
			opp, px = exchangex.SideBuy, o.Price-step
		}
		rt.Orders[i].Countered = true
		if px <= 0 {
			continue
		}
		req := exchangex.PlaceReq{Symbol: bot.Symbol, Side: opp, Price: px, Qty: o.Qty, ClientOID: clientOID(bot, rt, px, opp)}
		if _, err := place(ctx, ex, rt, save, req, false, false, o.ClientOID); err != nil {
			return err
		}
	}
	return save()
}

// reopenParent lets a grid order be countered again after its counter
// order failed.
func reopenParent(rt *store.Runtime, parent string) {
	if parent == "" {
		return
	}
	for i := range rt.Orders {
		if rt.Orders[i].ClientOID == parent {
			rt.Orders[i].Countered = false
		}
	}
}

// NetSize is the bot's own position from its fills: buys minus sells.
func NetSize(rt *store.Runtime) float64 {
	n := 0.0
	for _, o := range rt.Orders {
		if o.Side == exchangex.SideBuy {
			n += o.Filled
		} else {
			n -= o.Filled
		}
	}
	return n
}

// SoldNote says, for a spot bot that sold more than it bought, that there
// is nothing to sell back and how much it sold; "" for any other bot.
func SoldNote(bot *store.Bot, rt *store.Runtime) string {
	net := NetSize(rt)
	if bot.Futures || net > -Eps {
		return ""
	}
	return fmt.Sprintf("nothing to sell back: on spot the bot sold %g %s more than it bought; cuwan does not buy it back", -net, bot.Symbol)
}

// withSoldNote adds SoldNote to reason, when there is one.
func withSoldNote(reason string, bot *store.Bot, rt *store.Runtime) string {
	if note := SoldNote(bot, rt); note != "" {
		return reason + "; " + note
	}
	return reason
}

// position returns the venue's signed position on the bot's symbol.
func position(ctx context.Context, bot *store.Bot, ex exchangex.Exchange) (exchangex.Position, error) {
	ps, err := ex.Positions(ctx)
	if err != nil {
		return exchangex.Position{}, err
	}
	for _, p := range ps {
		if p.Symbol != bot.Symbol || p.Size == 0 {
			continue
		}
		if (p.Side == "short" || p.Side == exchangex.SideSell) && p.Size > 0 {
			p.Size = -p.Size
		}
		return p, nil
	}
	return exchangex.Position{}, nil
}

// Flatten cancels the bot's open orders and closes the bot's own net size:
// reduce-only on futures, a sell of the bought base asset on spot. On spot
// a bot that sold more than it bought has nothing to sell back, and it
// never buys back by itself (SoldNote says so). It refuses when the venue
// position or balance does not cover the bot's own size, and checks that
// the close filled.
//
// An order that does not cancel, or whose end does not show after its
// cancel, does not keep a futures bot
// from its protective close: the size the bot knows of is closed
// reduce-only, and Flatten still fails, so a person looks at the rest.
// Reduce-only limits that close to the account's position, not to the
// bot's. On spot a sell has no limit at all, so Flatten stops there. It
// also stops when the unsettled order is an earlier close: another one
// could close the same size twice.
func Flatten(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	if err := Reconcile(ctx, bot, ex, rt, save); err != nil {
		return err
	}
	left, unsaved := cancelOrders(ctx, bot, ex, rt, save)
	for try := 1; left != nil && unsaved == nil && try < flattenTries; try++ {
		left, unsaved = cancelOrders(ctx, bot, ex, rt, save)
	}
	if unsaved != nil || (left != nil && (!bot.Futures || closeUnsettled(rt))) {
		return joined(left, unsaved)
	}
	if err := closeNet(ctx, bot, ex, rt, save); err != nil {
		return joined(left, err)
	}
	if left != nil {
		return fmt.Errorf("%w; the size cuwan knows of is closed", left)
	}
	rt.Status = "stopped"
	return save()
}

// closeUnsettled reports whether a close was sent whose end is not known.
func closeUnsettled(rt *store.Runtime) bool {
	for _, o := range rt.Orders {
		if o.Close && (o.Status == StatusOpen || o.Status == StatusPending || o.Status == StatusUnknown) {
			return true
		}
	}
	return false
}

// joined is a and b as one error, a first; either may be nil.
func joined(a, b error) error {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	return fmt.Errorf("%w; %w", a, b)
}

// CancelAll cancels the bot's open and pending orders (pending ones by
// client order ID) and records any fill that landed before the cancel.
// Neither a cancel nor a save that fails stops the others: the error names
// every order it could not cancel, with the first failure, and says when
// the cancels could not be recorded. A save fails when the cuwan folder
// cannot be written, and then every later save fails too; stopping there
// would leave the rest of the orders on the book with nothing watching
// them. Cancelling again is safe: a cancelled order is never refilled.
func CancelAll(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	return joined(cancelOrders(ctx, bot, ex, rt, save))
}

// cancelOrders is CancelAll with its two failures apart: the orders not
// known to be cancelled, and the first save that failed.
//
// It sends every cancel before it reads any state, so a venue that is slow
// to show one order's end keeps no other order on the book. The orders then
// wait together: an order that still shows open may have filled right
// before its cancel, so it is read again.
func cancelOrders(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) (notCancelled, unsaved error) {
	failed := map[int]error{}
	var waiting []int
	for i := range rt.Orders {
		o := &rt.Orders[i]
		if o.Status != StatusOpen && o.Status != StatusPending && o.Status != StatusUnknown {
			continue
		}
		if err := ex.CancelOrder(ctx, bot.Symbol, o.ExchangeID, o.ClientOID); err != nil && !errors.Is(err, exchangex.ErrOrderNotFound) {
			failed[i] = fmt.Errorf("cancel %s: %w", o.ClientOID, err)
			continue
		}
		waiting = append(waiting, i)
	}
	for read := 1; len(waiting) > 0; read++ {
		var again []int
		for _, i := range waiting {
			done, err := readCancelled(ctx, bot, ex, &rt.Orders[i], read == finalReads)
			switch {
			case err != nil:
				failed[i] = err
			case !done:
				again = append(again, i)
			default:
				if err := save(); err != nil && unsaved == nil {
					unsaved = fmt.Errorf("the cancels that went through are not recorded in the cuwan folder: %w", err)
				}
			}
		}
		waiting = again
		if len(waiting) == 0 {
			break
		}
		if err := pause(ctx, finalReadGap); err != nil {
			for _, i := range waiting {
				failed[i] = fmt.Errorf("status of %s after its cancel: %w", rt.Orders[i].ClientOID, err)
			}
			break
		}
	}
	var left []string
	var first error
	for i := range rt.Orders {
		if err := failed[i]; err != nil {
			left = append(left, rt.Orders[i].ClientOID)
			if first == nil {
				first = err
			}
		}
	}
	if first != nil {
		notCancelled = fmt.Errorf("%d orders not cancelled (%s): %w; %s", len(left), strings.Join(left, ", "), first, checkVenue)
	}
	return notCancelled, unsaved
}

// readCancelled records what the venue says of an order after its cancel.
// done is false while the answer may be behind the book: the order still
// shows open, or it is not found. On the last read an
// order without a known end is an error and keeps that state, open or
// unknown, so no caller takes it for cancelled without a fill. An order not
// found by then is gone, as venues drop old cancelled orders; one sent less
// than pendingGrace ago is not, since it may have filled: a lost fill makes
// the bot's own size wrong, and the close that follows from it.
func readCancelled(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, o *store.Order, last bool) (done bool, err error) {
	got, err := ex.OrderStatus(ctx, bot.Symbol, o.ExchangeID, o.ClientOID)
	switch {
	case errors.Is(err, exchangex.ErrOrderNotFound):
		if o.Refused {
			o.Status = StatusFailed // the venue said so before, and does not have it
			return true, nil
		}
		if !last {
			return false, nil
		}
		if now().Sub(o.SentAt) < pendingGrace {
			return false, fmt.Errorf("the venue does not find %s, sent less than %s ago; try again after that", o.ClientOID, pendingGrace)
		}
		o.Status = StatusFailed // it never reached the venue, or the venue forgot it
		return true, nil
	case err != nil:
		return false, fmt.Errorf("status of %s after its cancel: %w", o.ClientOID, err)
	case final(got.Status):
		apply(o, got)
		return true, nil
	case !last:
		return false, nil
	}
	apply(o, got)
	if o.Status == StatusOpen {
		return false, fmt.Errorf("the venue still shows %s open after its cancel", o.ClientOID)
	}
	return false, fmt.Errorf("the venue gives %s a state cuwan does not know after its cancel", o.ClientOID)
}

// checkVenue ends every error about an order whose end is not known.
const checkVenue = "check your position and balance on the exchange"

// covered returns the venue's own measure of the bot's size: the signed
// futures position, or the free base asset on spot (only a long can be
// closed there).
func covered(ctx context.Context, bot *store.Bot, ex exchangex.Exchange) (float64, error) {
	if bot.Futures {
		p, err := position(ctx, bot, ex)
		return p.Size, err
	}
	rules, err := ex.Rules(ctx, bot.Symbol)
	if err != nil {
		return 0, err
	}
	if rules.Base == "" {
		return 0, fmt.Errorf("live: the venue did not name the base asset of %s", bot.Symbol)
	}
	bals, err := ex.Balances(ctx)
	if err != nil {
		return 0, err
	}
	for _, b := range bals {
		if strings.EqualFold(b.Asset, rules.Base) {
			return b.Free, nil
		}
	}
	return 0, nil
}

func closeNet(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, rt *store.Runtime, save Saver) error {
	start := NetSize(rt)
	if math.Abs(start) < Eps {
		return nil
	}
	futures := bot.Futures
	if !futures && start < 0 {
		return nil // nothing to sell back; buying back is the person's call
	}
	before, err := covered(ctx, bot, ex)
	if err != nil {
		return err
	}
	if before*start <= 0 || math.Abs(before)+Eps < math.Abs(start) {
		return fmt.Errorf("venue holds %g on %s, which does not cover the bot's own size %g; close it by hand", before, bot.Symbol, start)
	}
	for attempt := 1; attempt <= closeAttempts; attempt++ {
		net := NetSize(rt)
		if math.Abs(net) < Eps {
			break
		}
		t, err := ex.Ticker(ctx, bot.Symbol) // fresh price for every try
		if err != nil {
			return err
		}
		slip := closeSlip * float64(attempt)
		side, px := exchangex.SideSell, t.Price*(1-slip)
		if net < 0 {
			side, px = exchangex.SideBuy, t.Price*(1+slip)
		}
		req := exchangex.PlaceReq{
			Symbol: bot.Symbol, Side: side, Price: px, Qty: math.Abs(net), ReduceOnly: futures, IOC: true,
			ClientOID: clientOID(bot, rt, px, side),
		}
		i, err := place(ctx, ex, rt, save, req, true, true, "")
		if err != nil {
			return fmt.Errorf("the close was not confirmed: %w; %s", err, checkVenue)
		}
		if err := settleClose(ctx, bot, ex, &rt.Orders[i]); err != nil {
			return joined(err, save()) // never a second close while this one is unsettled
		}
		if err := save(); err != nil {
			return err
		}
	}
	if left := NetSize(rt); math.Abs(left) >= Eps {
		return fmt.Errorf("%g of %g still open after %d close tries; close it by hand", left, start, closeAttempts)
	}
	after, err := covered(ctx, bot, ex)
	if err != nil {
		return err
	}
	if math.Abs(before)-math.Abs(after)+Eps < math.Abs(start) {
		return fmt.Errorf("venue went from %g to %g, not down by the bot's %g; check the venue", before, after, start)
	}
	return nil
}

// settleClose reads a close order until the venue shows its end: an IOC
// ends filled or canceled, maybe partly filled. A close whose end is not
// known fails, because another one could sell more than the bot's own size.
func settleClose(ctx context.Context, bot *store.Bot, ex exchangex.Exchange, o *store.Order) error {
	if o.Status == StatusFilled {
		return nil // the venue said so when it took the order
	}
	for read := 1; ; read++ {
		got, err := ex.OrderStatus(ctx, bot.Symbol, o.ExchangeID, o.ClientOID)
		if err != nil && !errors.Is(err, exchangex.ErrOrderNotFound) {
			return fmt.Errorf("status of the close %s: %w; %s", o.ClientOID, err, checkVenue)
		}
		if err == nil {
			apply(o, got)
			if final(o.Status) {
				return nil
			}
		}
		if read == finalReads {
			return fmt.Errorf("the venue does not show the end of the close %s, and cuwan sends no other one; %s", o.ClientOID, checkVenue)
		}
		if err := pause(ctx, finalReadGap); err != nil {
			return fmt.Errorf("status of the close %s: %w; %s", o.ClientOID, err, checkVenue)
		}
	}
}
