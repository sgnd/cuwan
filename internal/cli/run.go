package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
)

// startLoop is a seam so tests skip the blocking loop.
var startLoop = runLoop

// runEvery is the loop interval.
var runEvery = 5 * time.Second

// maxStepErrors failed steps in a row halt the bot.
const maxStepErrors = 6

// loopSignals delivers the signals that halt a live bot, from the moment
// `run start` holds the bot's lock. Tests replace it, so no test sends a
// real signal to its own process.
var loopSignals = func() (<-chan os.Signal, func()) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	return c, func() { signal.Stop(c) }
}

// stopWait is how long `run stop` waits for a running loop to let go.
var stopWait = 60 * time.Second

// haltWait bounds the cancels of a halt, so a loop ended by a signal lets
// go well within stopWait even when the venue does not answer. Tests
// shorten it.
var haltWait = 30 * time.Second

// signalLoop asks the live loop with this process ID to end. Tests replace
// it, so no test signals a real process.
var signalLoop = live.SignalLoop

// markLoop writes this process's ID into the bot's lock. Tests replace it
// to make the write fail.
var markLoop = live.MarkLoop

// bot loads a bot with its futures flag set from its exchange's market. fit
// is the error when the bot's leverage does not fit that market.
func (e *env) bot(name string) (b store.Bot, fit error, err error) {
	err = e.st.View(func(s *store.State) error {
		var ok bool
		if b, ok = s.Bots[name]; !ok {
			return fmt.Errorf("no bot %q", name)
		}
		x, ok := s.Exchanges[b.Exchange]
		if !ok {
			return fmt.Errorf("bot %s uses exchange %q, which does not exist", name, b.Exchange)
		}
		fit = fitMarket(&b, x)
		return nil
	})
	return b, fit, err
}

// saver writes the runtime back into the store.
func (e *env) saver(rt *store.Runtime) live.Saver {
	return func() error {
		return e.st.Update(func(s *store.State) error { s.Runtimes[rt.Bot] = *rt; return nil })
	}
}

func runStart(args []string) int {
	f, err := parse(args, nil, []string{"dry-run"})
	if err == nil {
		_, err = needOne(f, "cuwan run start NAME [--dry-run]")
	}
	if err != nil {
		return out.Fail("run.start", err, 2)
	}
	return withEnv("run.start", func(e *env) int { return start(e, f) })
}

func start(e *env, f *flags) int {
	ctx := context.Background()
	bot, fit, err := e.bot(f.pos[0])
	if err != nil {
		return out.Fail("run.start", err, 1)
	}
	if fit != nil {
		return out.Fail("run.start", fmt.Errorf("bot %s does not fit its exchange: %w; remove it and run `cuwan bot add` again", bot.Name, fit), 1)
	}
	var twin string
	_ = e.st.View(func(s *store.State) error { twin, _ = caseTwin(s, bot.Name); return nil })
	if twin != "" {
		return out.Fail("run.start", fmt.Errorf("bots %q and %q differ only in case and would share one lock on macOS; remove one of them with `cuwan bot rm`", bot.Name, twin), 1)
	}
	x, drv, err := e.driver(bot.Exchange)
	if err != nil {
		return out.Fail("run.start", err, 1)
	}
	t, err := drv.Ticker(ctx, bot.Symbol)
	if err != nil {
		return out.Fail("run.start", err, 1)
	}
	if f.set["dry-run"] {
		return dryRun(&bot, t.Price)
	}
	if exchangex.TestnetOnly(x.Venue) && !x.Testnet {
		return out.Fail("run.start", fmt.Errorf("%s runs on its testnet only until its testnet run is recorded; add the exchange with --testnet", x.Venue), 1)
	}
	size := fmt.Sprintf("%g per order", bot.OrderSize)
	if bot.OrderSize == 0 {
		size = fmt.Sprintf("%g quote per order", bot.QuoteAmount)
	}
	lev := "spot"
	if bot.Futures {
		lev = fmt.Sprintf("%gx futures", live.CapLeverage(bot.Leverage))
	}
	q := fmt.Sprintf("Start live bot %q on %q (%s, %s, %s, %d levels %g-%g) at about %g?",
		bot.Name, x.Name, x.Venue, lev, size, bot.Levels, bot.Lower, bot.Upper, t.Price)
	if err := confirm("cuwan run start "+bot.Name, q, "Start"); err != nil {
		return out.Fail("run.start", err, 1)
	}
	// Fail closed: a live run needs a key proven unable to withdraw.
	p, err := drv.Permissions(ctx)
	if err != nil {
		return out.Fail("run.start", fmt.Errorf("refusing: cannot check the key's permissions: %w", err), 1)
	}
	if p.CanWithdraw {
		return out.Fail("run.start", errors.New("refusing: the key can withdraw or transfer funds"), 1)
	}
	lock, err := live.TryLock(e.dir, bot.Name)
	if err != nil {
		return out.Fail("run.start", err, 1)
	}
	defer lock.Unlock()
	// From here on a signal halts the bot, its orders cancelled first, also
	// while the grid is placed or a run is resumed.
	sig, stopSignals := loopSignals()
	defer stopSignals()
	// `run stop` finds this process by the ID in the lock, so it reaches the
	// start too, not only the loop.
	if err := markLoop(e.dir, bot.Name); err != nil {
		return out.Fail("run.start", fmt.Errorf("cannot write this process's ID for `run stop`: %w; nothing was placed or cancelled", err), 1)
	}

	var prev store.Runtime
	had := false
	_ = e.st.View(func(s *store.State) error { prev, had = s.Runtimes[bot.Name]; return nil })
	if had && prev.Status != "stopped" {
		return resume(e, &bot, drv, &prev, sig)
	}
	if bot.Futures {
		if err := drv.SetLeverage(ctx, bot.Symbol, live.CapLeverage(bot.Leverage)); err != nil {
			return out.Fail("run.start", err, 1)
		}
	}
	rt := &store.Runtime{Bot: bot.Name, Status: "running", StartedAt: time.Now().UTC(), Meta: map[string]string{}}
	save := e.saver(rt)
	err = live.PlaceGrid(ctx, &bot, drv, rt, save, t.Price, func() error { return caught(sig) })
	if se := (*signalError)(nil); errors.As(err, &se) {
		return halt(e, &bot, drv, rt, "the start ended by a signal ("+se.sig.String()+") while it placed the grid")
	}
	if err != nil {
		return halt(e, &bot, drv, rt, "the grid could not be placed: "+err.Error())
	}
	if err := e.audit("run.start", map[string]any{"bot": bot.Name, "orders": len(rt.Orders)}); err != nil {
		return halt(e, &bot, drv, rt, "the audit log could not be written after the grid was placed: "+err.Error())
	}
	out.Print(os.Stdout, "run.start", map[string]any{"name": bot.Name, "orders": len(rt.Orders), "resumed": false},
		fmt.Sprintf("started %s with %d orders; the loop runs until you stop it", bot.Name, len(rt.Orders)))
	return startLoop(e, &bot, drv, rt, sig)
}

// resume takes over a running runtime by client order ID. A resume that
// fails halts the bot: its orders are on the exchange, and nothing would
// watch them.
func resume(e *env, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, sig <-chan os.Signal) int {
	if rt.Status != "running" {
		return out.Fail("run.start", fmt.Errorf("bot %s is %s; only a running bot resumes; run `cuwan run stop %s` first", bot.Name, rt.Status, bot.Name), 1)
	}
	if err := live.Resume(context.Background(), bot, drv, rt, e.saver(rt)); err != nil {
		reason := "the resume failed: " + err.Error()
		if s := caught(sig); s != nil {
			reason = "the start " + s.Error() + " while it resumed the run, and " + reason
		}
		return halt(e, bot, drv, rt, reason)
	}
	if err := caught(sig); err != nil {
		return halt(e, bot, drv, rt, "the start "+err.Error()+" while it resumed the run")
	}
	if err := e.audit("run.resume", map[string]any{"bot": bot.Name, "orders": len(rt.Orders)}); err != nil {
		return halt(e, bot, drv, rt, "the audit log could not be written after the run was resumed: "+err.Error())
	}
	out.Print(os.Stdout, "run.start", map[string]any{"name": bot.Name, "orders": len(rt.Orders), "resumed": true},
		fmt.Sprintf("resumed %s with %d orders, found again by client order ID", bot.Name, len(rt.Orders)))
	return startLoop(e, bot, drv, rt, sig)
}

func dryRun(bot *store.Bot, mid float64) int {
	type planned struct {
		Side  string  `json:"side"`
		Price float64 `json:"price"`
		Qty   float64 `json:"qty"`
	}
	var orders []planned
	step := (bot.Upper - bot.Lower) / float64(bot.Levels-1)
	for i := 0; i < bot.Levels; i++ {
		px := bot.Lower + step*float64(i)
		side := exchangex.SideSell
		if px < mid {
			side = exchangex.SideBuy
		}
		q, err := live.OrderQty(bot, px)
		if err != nil {
			return out.Fail("run.start", err, 1)
		}
		orders = append(orders, planned{side, px, q})
	}
	out.Print(os.Stdout, "run.start", map[string]any{"name": bot.Name, "dry_run": true, "orders": orders},
		fmt.Sprintf("dry run %s: %d orders around %g, nothing sent", bot.Name, len(orders), mid))
	return 0
}

// runLoop steps the engine while this process holds the bot's lock. It
// ends on a signal from sig, a stop by the guard or an exit, or too many
// failed steps in a row. A signal (Ctrl-C, `run stop`, the system stopping
// the process) halts the bot: its orders are cancelled first. Nothing else
// from outside ends the loop.
func runLoop(e *env, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, sig <-chan os.Signal) int {
	tick := time.NewTicker(runEvery)
	defer tick.Stop()
	ctx := context.Background()
	save := e.saver(rt)
	fails := 0
	for {
		select {
		case s := <-sig:
			return halt(e, bot, drv, rt, "the loop ended by a signal ("+s.String()+")")
		case <-tick.C:
		}
		res, err := live.Step(ctx, bot, drv, rt, save)
		var ce *live.CloseError
		if errors.As(err, &ce) {
			return halt(e, bot, drv, rt, ce.Error())
		}
		if err != nil {
			fails++
			_ = e.audit("run.step_error", map[string]any{"bot": bot.Name, "error": err.Error(), "in_a_row": fails})
			if fails >= maxStepErrors {
				return halt(e, bot, drv, rt, fmt.Sprintf("%d failed steps in a row, last: %v", fails, err))
			}
			continue
		}
		fails = 0
		if res.Stopped {
			_ = e.audit("run.stopped", map[string]any{"bot": bot.Name, "reason": res.Reason})
			alert(bot.Name, res.Reason)
			return 0
		}
	}
}

// signalError is a signal that arrived before the loop ran.
type signalError struct{ sig os.Signal }

func (e *signalError) Error() string { return "ended by a signal (" + e.sig.String() + ")" }

// caught returns a signalError when a signal has arrived on sig, else nil.
// It does not wait.
func caught(sig <-chan os.Signal) error {
	select {
	case s := <-sig:
		return &signalError{s}
	default:
		return nil
	}
}

// halt cancels what it can, marks the bot halted, and tells a person. When
// the cuwan folder cannot be written, the cancels still go out, but the
// halted status is not stored; the alert says so.
func halt(e *env, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, reason string) int {
	ctx, cancel := context.WithTimeout(context.Background(), haltWait)
	defer cancel()
	if err := live.CancelAll(ctx, bot, drv, rt, e.saver(rt)); err != nil {
		reason += "; " + err.Error()
	}
	rt.Status = "halted"
	if rt.Meta == nil {
		rt.Meta = map[string]string{}
	}
	rt.Meta["halt_reason"] = reason
	if err := e.saver(rt)(); err != nil {
		reason += "; the halted status could not be saved in the cuwan folder (" + err.Error() + "), so `cuwan run status` may still show it running"
	}
	_ = e.audit("run.halt", map[string]any{"bot": bot.Name, "reason": reason})
	reason += "; check the bot's open orders and position on the exchange"
	alert(bot.Name, "HALTED: "+reason)
	return out.Fail("run.loop", fmt.Errorf("bot %s halted: %s", bot.Name, reason), 1)
}

func alert(bot, msg string) { fmt.Fprintf(os.Stderr, "cuwan ALERT [%s]: %s\n", bot, msg) }

func runStatus(args []string) int {
	f, err := parse(args, nil, nil)
	if err == nil {
		_, err = needOne(f, "cuwan run status NAME")
	}
	if err != nil {
		return out.Fail("run.status", err, 2)
	}
	return withEnv("run.status", func(e *env) int {
		var rt store.Runtime
		ok := false
		_ = e.st.View(func(s *store.State) error { rt, ok = s.Runtimes[f.pos[0]]; return nil })
		if !ok {
			return out.Fail("run.status", fmt.Errorf("bot %s has not run", f.pos[0]), 1)
		}
		out.Print(os.Stdout, "run.status", rt, fmt.Sprintf("%s status=%s orders=%d net=%g", rt.Bot, rt.Status, len(rt.Orders), live.NetSize(&rt)))
		return 0
	})
}

func runStop(args []string) int {
	f, err := parse(args, nil, []string{"flatten"})
	if err == nil {
		_, err = needOne(f, "cuwan run stop NAME [--flatten]")
	}
	if err != nil {
		return out.Fail("run.stop", err, 2)
	}
	q := fmt.Sprintf("Stop live bot %q and cancel its orders?", f.pos[0])
	if f.set["flatten"] {
		q = fmt.Sprintf("Stop live bot %q, cancel its orders and close its position?", f.pos[0])
	}
	if err := confirm("cuwan run stop "+strings.Join(args, " "), q, "Stop"); err != nil {
		return out.Fail("run.stop", err, 1)
	}
	return withEnv("run.stop", func(e *env) int { return stop(e, f.pos[0], f.set["flatten"]) })
}

func stop(e *env, name string, flatten bool) int {
	ctx := context.Background()
	bot, _, err := e.bot(name) // a stop always runs: the flag still follows the market
	if err != nil {
		return out.Fail("run.stop", err, 1)
	}
	lock, err := takeOver(e.dir, name)
	if err != nil {
		return out.Fail("run.stop", err, 1)
	}
	defer lock.Unlock()
	var rt store.Runtime
	ok := false
	_ = e.st.View(func(s *store.State) error { rt, ok = s.Runtimes[name]; return nil })
	if !ok || rt.Status == "stopped" {
		out.Print(os.Stdout, "run.stop", map[string]string{"name": name}, name+" is not running")
		return 0
	}
	_, drv, err := e.driver(bot.Exchange)
	if err != nil {
		return out.Fail("run.stop", err, 1)
	}
	onBook := liveOrders(&rt)
	var notSaved error // the first save that failed: cuwan cannot save to its folder
	save := func() error {
		err := e.saver(&rt)()
		if err != nil && notSaved == nil {
			notSaved = err
		}
		return err
	}
	if flatten {
		err = live.Flatten(ctx, &bot, drv, &rt, save)
	} else if err = live.Reconcile(ctx, &bot, drv, &rt, save); err == nil {
		err = live.CancelAll(ctx, &bot, drv, &rt, save)
	}
	switch {
	case notSaved != nil:
		return stopNotSaved(ctx, &bot, drv, &rt, onBook, flatten, notSaved)
	case err != nil && flatten:
		alert(name, "flatten failed: "+err.Error())
		return out.Fail("run.stop", fmt.Errorf("flatten: %w (bot left as is; retry or close by hand)", err), 1)
	case err != nil:
		return out.Fail("run.stop", fmt.Errorf("%w (bot left as is; retry)", err), 1)
	}
	rt.Status = "stopped"
	if err := save(); err != nil {
		return stopNotSaved(ctx, &bot, drv, &rt, onBook, flatten, err)
	}
	if err := e.audit("run.stop", map[string]any{"bot": name, "flatten": flatten}); err != nil {
		return out.Fail("run.stop", err, 1)
	}
	res := map[string]any{"name": name, "flatten": flatten, "net": live.NetSize(&rt)}
	text := "stopped " + name
	if note := live.SoldNote(&bot, &rt); flatten && note != "" {
		res["note"] = note
		text += "; " + note
	}
	out.Print(os.Stdout, "run.stop", res, text)
	return 0
}

// liveOrders returns the client order IDs of the orders that may be on the
// exchange: open, pending or unknown.
func liveOrders(rt *store.Runtime) []string {
	var ids []string
	for _, o := range rt.Orders {
		if o.Status == live.StatusOpen || o.Status == live.StatusPending || o.Status == live.StatusUnknown {
			ids = append(ids, o.ClientOID)
		}
	}
	return ids
}

// stopNotSaved ends a stop when cuwan cannot save to its folder (a full disk,
// say). It still
// cancels every order of the bot, records nothing, and says which of the
// orders that were on the exchange (onBook) it cancelled and which it did
// not. With --flatten it does not close the position: a close order is
// recorded before it is sent, and here it cannot be.
func stopNotSaved(ctx context.Context, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, onBook []string, flatten bool, saveErr error) int {
	// Nothing can be recorded, so the cancels are not saved one by one; the
	// message below says what they did. CancelAll's error then only names
	// the orders it could not cancel, with the venue's first refusal.
	why := ""
	if err := live.CancelAll(ctx, bot, drv, rt, func() error { return nil }); err != nil {
		if first := errors.Unwrap(err); first != nil {
			err = first
		}
		why = " (" + err.Error() + ")"
	}
	status := map[string]string{}
	for _, o := range rt.Orders {
		status[o.ClientOID] = o.Status
	}
	var cancelled, notFound, filled, left []string
	for _, id := range onBook {
		switch status[id] {
		case live.StatusCanceled:
			cancelled = append(cancelled, id)
		case live.StatusFailed:
			// The venue did not find it after its cancel: it was never
			// placed, or the venue no longer keeps it (some forget an old
			// cancelled order).
			notFound = append(notFound, id)
		case live.StatusFilled:
			filled = append(filled, id)
		default:
			left = append(left, id)
		}
	}
	var parts []string
	for _, p := range []struct {
		label string
		ids   []string
	}{
		{"cancelled on the exchange", cancelled},
		{"not found on the exchange (already gone, or never placed)", notFound},
		{"filled before its cancel", filled},
		{"not cancelled", left},
	} {
		if len(p.ids) > 0 {
			parts = append(parts, p.label+": "+strings.Join(p.ids, ", "))
		}
	}
	if len(left) > 0 {
		parts[len(parts)-1] += why
	}
	if note := live.SoldNote(bot, rt); flatten && note != "" {
		parts = append(parts, note) // spot, sold more than it bought: nothing to close, cuwan never buys back
	} else if net := live.NetSize(rt); flatten && math.Abs(net) >= live.Eps {
		parts = append(parts, fmt.Sprintf("the bot's own position of %g is not closed: cuwan records a close order before it sends it, so close it on the exchange", net))
	}
	parts = append(parts,
		"the cuwan folder could not record this stop ("+saveErr.Error()+"), so `cuwan run status` may still show the bot running",
		"check the bot's open orders and position on the exchange")
	msg := strings.Join(parts, "; ")
	alert(bot.Name, msg)
	return out.Fail("run.stop", fmt.Errorf("bot %s: %s", bot.Name, msg), 1)
}

// takeOver gets the bot's lock. When a live loop holds it, takeOver signals
// that loop, which cancels the bot's orders, marks it halted and lets go.
func takeOver(dir, bot string) (*live.Lock, error) {
	signalled := false
	for deadline := time.Now().Add(stopWait); ; time.Sleep(100 * time.Millisecond) {
		lock, err := live.TryLock(dir, bot)
		if !errors.Is(err, live.ErrLocked) {
			return lock, err
		}
		if !time.Now().Before(deadline) {
			break
		}
		if signalled {
			continue
		}
		// `run start` names its process right after it takes the lock, and
		// another `run stop` holds the lock without an ID: look again.
		if pid, ok := live.LoopPID(dir, bot); ok {
			if err := signalLoop(pid); err != nil {
				return nil, fmt.Errorf("cannot signal the running loop: %w; nothing was cancelled", err)
			}
			signalled = true
		}
	}
	if signalled {
		return nil, fmt.Errorf("the running loop did not let go within %s; run `cuwan run status %s` to see what it cancelled", stopWait, bot)
	}
	return nil, fmt.Errorf("the bot's lock stayed taken for %s with no process ID in it: another `cuwan run stop` may be running; nothing was cancelled, try again in a moment", stopWait)
}
