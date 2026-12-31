package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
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

// saver writes the runtime back into the store.
func (e *env) saver(rt *store.Runtime) live.Saver {
	return func() error {
		return e.st.Update(func(s *store.State) error { s.Runtimes[rt.Bot] = *rt; return nil })
	}
}

func runStart(args []string) int {
	f, err := parse(args, nil, []string{"dry-run"})
	if err == nil {
		_, err = needOne(f, usage["run start"])
	}
	if err != nil {
		return out.Fail("run.start", err, 2)
	}
	return withEnv("run.start", func(e *env) int { return start(e, f) })
}

// fits checks a loaded bot before a start or a resume.
func fits(l *loaded) error {
	if l.fit != nil {
		return fmt.Errorf("bot %s does not fit its exchange: %w; remove it and run `cuwan bot add` again", l.bot.Name, l.fit)
	}
	if l.twin != "" {
		return fmt.Errorf("bots %q and %q differ only in case and would share one lock on macOS; remove one of them with `cuwan bot rm`", l.bot.Name, l.twin)
	}
	return nil
}

func start(e *env, f *flags) int {
	ctx := context.Background()
	l, err := e.load(f.pos[0])
	if err == nil {
		err = fits(&l)
	}
	if err != nil {
		return out.Fail("run.start", err, 1)
	}
	bot := l.bot
	drv, err := e.open(l.x, l.secret)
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
	if exchangex.TestnetOnly(l.x.Venue) && !l.x.Testnet {
		return out.Fail("run.start", testnetOnly(l.x.Venue), 1)
	}
	shown := l.terms()
	if l.running() {
		if err := canResume(&l.rt, shown); err != nil {
			return out.Fail("run.start", err, 1)
		}
	}
	price, err := askToStart(ctx, &l, shown, drv, t.Price)
	if err != nil {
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

	// Under the lock nothing in cuwan changes the bot or its key. Read them
	// once more: what runs is what the person saw, or nothing runs.
	now, err := e.load(bot.Name)
	if err == nil {
		err = sameRun(&l, &now, shown)
	}
	if err != nil {
		return out.Fail("run.start", changed(bot.Name, err.Error()+"; nothing was placed or cancelled"), 1)
	}
	if now.running() {
		return resume(e, &bot, drv, &now.rt, shown, sig)
	}
	if bot.Futures {
		if err := drv.SetLeverage(ctx, bot.Symbol, live.CapLeverage(bot.Leverage)); err != nil {
			return out.Fail("run.start", err, 1)
		}
	}
	// The run keeps the sum of what the person saw: a resume and a stop
	// check against it.
	rt := &store.Runtime{Bot: bot.Name, Status: "running", StartedAt: time.Now().UTC(), Meta: map[string]string{"plan": shown.sum()}}
	save := e.saver(rt)
	err = live.PlaceGrid(ctx, &bot, drv, rt, save, price, func() error { return caught(sig) })
	if se := (*signalError)(nil); errors.As(err, &se) {
		return halt(e, &bot, drv, rt, "the start ended by a signal ("+se.sig.String()+") while it placed the grid")
	}
	if err != nil {
		return halt(e, &bot, drv, rt, "the grid could not be placed: "+err.Error())
	}
	if err := e.audit("run.start", map[string]any{"bot": bot.Name, "orders": len(rt.Orders), "plan": rt.Meta["plan"]}); err != nil {
		return halt(e, &bot, drv, rt, "the audit log could not be written after the grid was placed: "+err.Error())
	}
	out.Print(os.Stdout, "run.start", map[string]any{"name": bot.Name, "orders": len(rt.Orders), "resumed": false},
		fmt.Sprintf("started %s with %d orders; the loop runs until you stop it", bot.Name, len(rt.Orders)))
	return startLoop(e, &bot, drv, rt, sig)
}

// maxAsks bounds how often a start asks again while the price moves.
const maxAsks = 3

// askToStart asks the person, then reads the price again: the grid is
// split at the price the person saw. When it moved more than one grid
// level, the person is asked again with the new price. It returns the
// price the grid is split at. A resume places no grid and is asked once.
func askToStart(ctx context.Context, l *loaded, shown terms, drv exchangex.Exchange, price float64) (float64, error) {
	for asks := 1; ; asks++ {
		if err := confirm("cuwan run start "+shellArg(l.bot.Name), startQuestion(l, shown, price), "Start"); err != nil {
			return 0, err
		}
		if l.running() {
			return price, nil
		}
		t, err := drv.Ticker(ctx, l.bot.Symbol)
		if err != nil {
			return 0, fmt.Errorf("cannot read the price again after the question: %w; nothing was placed", err)
		}
		if math.Abs(t.Price-price) <= shown.step() {
			return t.Price, nil
		}
		if asks == maxAsks {
			return 0, fmt.Errorf("the price moved more than one grid level (%g) after each of %d questions, last from %g to %g; nothing was placed; try again when it is calmer", shown.step(), asks, price, t.Price)
		}
		price = t.Price
	}
}

// sameRun checks that a second read of the bot, under its lock, is what the
// first read showed the person: the same terms, and the same run to resume
// or none.
func sameRun(was, now *loaded, shown terms) error {
	switch {
	case fits(now) != nil:
		return fits(now)
	case now.terms().sum() != shown.sum():
		return errors.New("its settings, its exchange or the exchange's key are not what the question showed")
	case now.running() != was.running() || now.rt.Meta["run_id"] != was.rt.Meta["run_id"]:
		return errors.New("its run is not the one the question showed")
	}
	return nil
}

// canResume checks that a run may resume with the terms shown: it is
// running, and it started with these terms. A run of cuwan 1.0.0 has no
// record of its terms; it resumes with the ones shown.
func canResume(rt *store.Runtime, shown terms) error {
	if rt.Status != "running" {
		return fmt.Errorf("bot %s is %s; only a running bot resumes; run `cuwan run stop %s` first", rt.Bot, rt.Status, rt.Bot)
	}
	if movedSinceStart(rt, shown) {
		return fmt.Errorf("bot %s: %w; it does not resume, and nothing was placed or cancelled; put back the key it started with (`cuwan secret set`), or run `cuwan run stop %s`", rt.Bot, errMoved, rt.Bot)
	}
	return nil
}

// resume takes over a running runtime by client order ID. A resume that
// fails halts the bot: its orders are on the exchange, and nothing would
// watch them.
func resume(e *env, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, shown terms, sig <-chan os.Signal) int {
	if err := canResume(rt, shown); err != nil {
		return out.Fail("run.start", err, 1)
	}
	if rt.Meta == nil {
		rt.Meta = map[string]string{}
	}
	rt.Meta["plan"] = shown.sum() // a run of cuwan 1.0.0 gets its record here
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
	if err := e.audit("run.resume", map[string]any{"bot": bot.Name, "orders": len(rt.Orders), "plan": rt.Meta["plan"]}); err != nil {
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
// from outside ends the loop. A panic inside the loop halts the bot too,
// then the panic and its stack go to stderr and the loop returns non-zero.
func runLoop(e *env, bot *store.Bot, drv exchangex.Exchange, rt *store.Runtime, sig <-chan os.Signal) (code int) {
	defer func() {
		if r := recover(); r != nil {
			code = halt(e, bot, drv, rt, fmt.Sprintf("the loop stopped on a panic: %v", r))
			fmt.Fprintf(os.Stderr, "panic: %v\n\n%s", r, debug.Stack())
		}
	}()
	tick := time.NewTicker(runEvery)
	defer tick.Stop()
	ctx := context.Background()
	save := e.saver(rt)
	fails := 0
	gone := notFound(rt)
	for {
		select {
		case s := <-sig:
			return halt(e, bot, drv, rt, "the loop ended by a signal ("+s.String()+")")
		case <-tick.C:
		}
		res, err := live.Step(ctx, bot, drv, rt, save)
		lost := lostOrders(rt, gone)
		if lost != "" {
			gone = notFound(rt)
			_ = e.audit("run.order_not_found", map[string]any{"bot": bot.Name, "note": lost})
			alert(bot.Name, lost)
		}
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
			if lost != "" {
				return out.Fail("run.loop", fmt.Errorf("bot %s stopped: %s; %s", bot.Name, res.Reason, lost), 1)
			}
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
	gone := notFound(rt)
	if err := live.CancelAll(ctx, bot, drv, rt, e.saver(rt)); err != nil {
		reason += "; " + err.Error()
	}
	if lost := lostOrders(rt, gone); lost != "" {
		reason += "; " + lost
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
		_, err = needOne(f, usage["run status"])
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
		_, err = needOne(f, usage["run stop"])
	}
	if err != nil {
		return out.Fail("run.stop", err, 2)
	}
	name, flatten := f.pos[0], f.set["flatten"]
	return withEnv("run.stop", func(e *env) int {
		l, err := e.load(name) // a stop always runs: a bot that no longer fits its market still stops
		if err != nil {
			return out.Fail("run.stop", err, 1)
		}
		shown, gone := l.terms(), notFound(&l.rt)
		if flatten && movedSinceStart(&l.rt, shown) {
			return out.Fail("run.stop", flattenMoved(name), 1)
		}
		// A plain stop of a bot that holds no position only lowers risk, so
		// a person's script or an agent runs it without a question. A close
		// at the market, and a stop that leaves a position unwatched, need a
		// person's yes.
		confirmed := false
		if flatten || holdsPosition(&l.rt) || filledOnVenue(e, &l) {
			command := "cuwan run stop " + shellArg(name)
			if flatten {
				command += " --flatten"
			}
			if err := confirm(command, stopQuestion(&l, shown, flatten), "Stop"); err != nil {
				return out.Fail("run.stop", err, 1)
			}
			confirmed = true
		}
		return stop(e, name, flatten, confirmed, shown, gone)
	})
}

// flattenMoved refuses a close on an account the run did not start on: the
// close would trade a position that is not the bot's.
func flattenMoved(name string) error {
	return fmt.Errorf("bot %s: %w; --flatten would close on another account, so nothing was cancelled or closed; run `cuwan run stop %s` without --flatten and close the position on the exchange", name, errMoved, name)
}

// errUnwatched says what a plain stop of a bot that holds a position leaves.
const errUnwatched = "the position stays open on the exchange and Cuwan no longer runs the preventive close"

// stopHoldsPosition is the answer of a plain stop that found a position no
// person was asked about.
func stopHoldsPosition(name string) error {
	return fmt.Errorf("NEEDS_PERSON: bot %s now holds a position, and after a stop %s; a person runs `cuwan run stop %s`, or `cuwan run stop %s --flatten` to close it first", name, errUnwatched, shellArg(name), shellArg(name))
}

// holdsPosition reports whether the run may hold a position, from the fills
// the run recorded: the same net that the preventive close and --flatten
// use. An order whose fill is not known yet (pending or unknown), or a net
// that is not a finite number, counts as a position.
func holdsPosition(rt *store.Runtime) bool {
	for _, o := range rt.Orders {
		if o.Status == live.StatusPending || o.Status == live.StatusUnknown {
			return true
		}
	}
	net := live.NetSize(rt)
	return math.IsNaN(net) || math.IsInf(net, 0) || math.Abs(net) >= live.Eps
}

// filledOnVenue reports whether an order the run records as open has a
// fill on the exchange that the record does not have yet: between two
// steps of the loop, or after a crash. It only reads, with the order
// status read that Reconcile uses. A read that fails counts as a fill, so
// the stop asks.
func filledOnVenue(e *env, l *loaded) bool {
	var open []store.Order
	for _, o := range l.rt.Orders {
		if o.Status == live.StatusOpen {
			open = append(open, o)
		}
	}
	if len(open) == 0 {
		return false
	}
	drv, err := e.open(l.x, l.secret)
	if err != nil {
		return true
	}
	ctx := context.Background()
	for _, o := range open {
		got, err := drv.OrderStatus(ctx, l.bot.Symbol, o.ExchangeID, o.ClientOID)
		if err != nil || got.Filled > o.Filled || got.Status == live.StatusFilled {
			return true
		}
	}
	return false
}

// stopChanged is what a stop did when the bot changed after the question.
const stopChanged = "this stop cancelled and closed nothing itself (a live loop of the bot, if one ran, halted and cancelled its orders)"

// stop ends a bot's run with the terms the person saw in the question.
// confirmed says a person said yes; without it a stop that finds a position
// under the lock stops there. gone are the orders already recorded as not
// found before: the loop's own halt may add to them, and the stop names
// what was added.
func stop(e *env, name string, flatten, confirmed bool, shown terms, gone map[string]bool) int {
	ctx := context.Background()
	lock, err := takeOver(e.dir, name)
	if err != nil {
		return out.Fail("run.stop", err, 1)
	}
	defer lock.Unlock()
	// The live loop, if one ran, has halted with the key it started with.
	// What this stop sends goes out with the key read now, under the bot's
	// lock: it must be the one the question showed.
	l, err := e.load(name)
	if err != nil {
		return out.Fail("run.stop", changed(name, stopChanged), 1)
	}
	bot, rt := l.bot, l.rt
	// fail ends the stop with err, and names the orders the exchange did not
	// find: they no longer keep the bot from stopping, so only this says it.
	fail := func(err error) int {
		if lost := lostOrders(&rt, gone); lost != "" {
			err = fmt.Errorf("%w; %s", err, lost)
		}
		return out.Fail("run.stop", err, 1)
	}
	if l.terms().sum() != shown.sum() {
		return fail(changed(name, stopChanged))
	}
	if !l.running() {
		if lostOrders(&rt, gone) != "" {
			return fail(errors.New(name + " is not running"))
		}
		out.Print(os.Stdout, "run.stop", map[string]string{"name": name}, name+" is not running")
		return 0
	}
	if flatten && movedSinceStart(&rt, shown) {
		return fail(flattenMoved(name))
	}
	if !confirmed && (holdsPosition(&rt) || filledOnVenue(e, &l)) {
		// The loop filled an order after the first look; its halt, if it
		// ran, cancelled the bot's orders, so the position now stays
		// unwatched until a person acts.
		return fail(stopHoldsPosition(name))
	}
	drv, err := e.open(l.x, l.secret)
	if err != nil {
		return fail(err)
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
		return fail(fmt.Errorf("flatten: %w (the bot is not marked stopped; check your position and balance on the exchange before you retry or close by hand)", err))
	case err != nil:
		return fail(fmt.Errorf("%w (bot left as is; check your position and balance on the exchange before you retry)", err))
	}
	if !confirmed && holdsPosition(&rt) {
		// An order filled between the look under the lock and its cancel. No
		// person said yes to a position nobody watches: the bot is halted,
		// not stopped, so `run stop --flatten` can still close it.
		rt.Status = "halted"
		if rt.Meta == nil {
			rt.Meta = map[string]string{}
		}
		rt.Meta["halt_reason"] = "an order filled while a stop cancelled the bot's orders"
		if err := save(); err != nil {
			return stopNotSaved(ctx, &bot, drv, &rt, onBook, flatten, err)
		}
		_ = e.audit("run.halt", map[string]any{"bot": name, "reason": rt.Meta["halt_reason"]})
		alert(name, "HALTED: "+rt.Meta["halt_reason"]+"; it holds a position")
		return fail(stopHoldsPosition(name))
	}
	rt.Status = "stopped"
	if err := save(); err != nil {
		return stopNotSaved(ctx, &bot, drv, &rt, onBook, flatten, err)
	}
	if err := e.audit("run.stop", map[string]any{"bot": name, "flatten": flatten}); err != nil {
		return fail(err)
	}
	res := map[string]any{"name": name, "flatten": flatten, "net": live.NetSize(&rt)}
	text := "stopped " + name
	if !flatten && movedSinceStart(&rt, shown) {
		// The question of a confirmed stop showed this; a plain stop says it here.
		res["warning"] = errMoved.Error() + "; cuwan cancelled with the key now stored, so check the exchange by hand"
		text += "; WARNING: " + res["warning"].(string)
	}
	if note := live.SoldNote(&bot, &rt); flatten && note != "" {
		res["note"] = note
		text += "; " + note
	}
	if lostOrders(&rt, gone) != "" {
		return fail(errors.New(text))
	}
	out.Print(os.Stdout, "run.stop", res, text)
	return 0
}

// sentClose returns the client order ID of a close that was sent and whose
// end is not known, or "". A pending close without an exchange ID was sent
// when an earlier stop recorded it (onBook) and the exchange did not refuse
// it; one of this stop was never sent, as its record could not be saved.
func sentClose(rt *store.Runtime, onBook []string) string {
	for _, o := range rt.Orders {
		if !o.Close || o.Refused {
			continue
		}
		switch o.Status {
		case live.StatusOpen, live.StatusUnknown:
			return o.ClientOID
		case live.StatusPending:
			if o.ExchangeID != "" || slices.Contains(onBook, o.ClientOID) {
				return o.ClientOID
			}
		}
	}
	return ""
}

// notFound is the set of orders recorded as failed: the exchange did not
// find them.
func notFound(rt *store.Runtime) map[string]bool {
	ids := map[string]bool{}
	for _, o := range rt.Orders {
		if o.Status == live.StatusFailed {
			ids[o.ClientOID] = true
		}
	}
	return ids
}

// lostOrders names the orders the exchange did not find since before, or is
// "" when there are none. Such an order was never placed, or the exchange
// no longer shows it; nobody knows whether it filled. An order the exchange
// refused is not one of them: it never existed.
func lostOrders(rt *store.Runtime, before map[string]bool) string {
	var ids []string
	for _, o := range rt.Orders {
		if o.Status == live.StatusFailed && !o.Refused && !before[o.ClientOID] {
			ids = append(ids, o.ClientOID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return "the exchange does not find " + strings.Join(ids, ", ") + ", so its state is not known; check your position and balance on the exchange"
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
		{"not found on the exchange (state not known)", notFound},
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
	} else if id := sentClose(rt, onBook); flatten && id != "" {
		parts = append(parts, "the close "+id+" was sent and its end is not known, so check your position and balance on the exchange before you close anything by hand")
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
