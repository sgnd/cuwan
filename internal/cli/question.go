package cli

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/store"
)

// loaded is one bot as one read of the store sees it.
type loaded struct {
	bot    store.Bot
	x      store.Exchange
	secret string // the exchange's key: it opens the driver and makes the account fingerprint; never shown
	rt     store.Runtime
	hasRT  bool
	fit    error  // the bot's leverage does not fit its exchange's market
	twin   string // another bot whose name differs only in case
}

// load reads a bot, its exchange, the exchange's key and the bot's runtime
// in one read of the store, so they belong together.
func (e *env) load(name string) (l loaded, err error) {
	err = e.st.View(func(s *store.State) error {
		var ok bool
		if l.bot, ok = s.Bots[name]; !ok {
			return fmt.Errorf("no bot %q", name)
		}
		if l.x, ok = s.Exchanges[l.bot.Exchange]; !ok {
			return fmt.Errorf("bot %s uses exchange %q, which does not exist", name, l.bot.Exchange)
		}
		l.secret = s.Secrets[l.x.Secret]
		l.rt, l.hasRT = s.Runtimes[name]
		l.fit = fitMarket(&l.bot, l.x)
		l.twin, _ = caseTwin(s, name)
		return nil
	})
	return l, err
}

// running reports whether the bot has a run that is not stopped.
func (l *loaded) running() bool { return l.hasRT && l.rt.Status != "stopped" }

// terms are everything that decides what a bot trades, and the account it
// trades on. A person's yes is given to these, so the question shows them
// all, and their sum binds what runs to what was shown.
type terms struct {
	Live        bool
	Exchange    string
	Venue       string
	Market      string
	Bot         string
	Symbol      string
	Futures     bool
	Leverage    float64 // capped; 0 on spot
	Lower       float64
	Upper       float64
	Levels      int
	OrderSize   float64
	QuoteAmount float64
	TakeProfit  float64
	StopLoss    float64
	OnExit      string
	Account     string // fingerprint of the exchange record and its key
}

func termsOf(b store.Bot, x store.Exchange, secret string) terms {
	t := terms{
		Live: !x.Testnet, Exchange: x.Name, Venue: x.Venue, Market: x.Market,
		Bot: b.Name, Symbol: b.Symbol, Futures: x.Market != "spot",
		Lower: b.Lower, Upper: b.Upper, Levels: b.Levels, OrderSize: b.OrderSize, QuoteAmount: b.QuoteAmount,
		TakeProfit: b.TakeProfit, StopLoss: b.StopLoss, OnExit: b.OnExit, Account: account(x, secret),
	}
	if t.Futures {
		t.Leverage = live.CapLeverage(b.Leverage)
	}
	if t.OnExit == "" {
		t.OnExit = live.OnExitPause
	}
	return t
}

func (l *loaded) terms() terms { return termsOf(l.bot, l.x, l.secret) }

// account fingerprints the exchange record and its key. Re-adding the
// exchange or replacing its key changes it; the key itself is not in it.
func account(x store.Exchange, secret string) string {
	return hashParts("cuwan-account-v1", x.Name, x.Venue, x.Market, strconv.FormatBool(x.Testnet),
		x.CreatedAt.UTC().Format(time.RFC3339Nano), x.Secret, secret)
}

// sum binds a run to the terms a person saw. Numbers are written in the
// shortest form that reads back as the same number, as the question shows them.
func (t terms) sum() string {
	num := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	return hashParts("cuwan-terms-v1", strconv.FormatBool(t.Live), t.Exchange, t.Venue, t.Market, t.Bot, t.Symbol,
		strconv.FormatBool(t.Futures), num(t.Leverage), num(t.Lower), num(t.Upper), strconv.Itoa(t.Levels),
		num(t.OrderSize), num(t.QuoteAmount), num(t.TakeProfit), num(t.StopLoss), t.OnExit, t.Account)
}

// hashParts hashes each part with its length in front, so no part can run
// into the next.
func hashParts(parts ...string) string {
	h := sha256.New()
	var n [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mode says in words whether the bot trades real money.
func (t terms) mode() string {
	if t.Live {
		return "LIVE, REAL MONEY"
	}
	return "TESTNET, no real money"
}

// lines are the settings as the question shows them. Names are quoted, so
// a name cannot add lines of its own.
func (t terms) lines() []string {
	where := "LIVE"
	if !t.Live {
		where = "testnet"
	}
	market := "spot"
	if t.Futures {
		market = fmt.Sprintf("futures, %gx leverage", t.Leverage)
	}
	size := fmt.Sprintf("%g per order", t.OrderSize)
	if t.OrderSize == 0 {
		size = fmt.Sprintf("%g quote per order", t.QuoteAmount)
	}
	tp, sl := "none", "none"
	if t.TakeProfit > 0 {
		tp = fmt.Sprintf("%g (flatten and stop)", t.TakeProfit)
	}
	if t.StopLoss > 0 {
		sl = fmt.Sprintf("%g (flatten and stop)", t.StopLoss)
	}
	return []string{
		fmt.Sprintf("exchange: %q (%s %s, %s)", t.Exchange, t.Venue, t.Market, where),
		fmt.Sprintf("symbol: %q", t.Symbol),
		"market: " + market,
		fmt.Sprintf("range: %g to %g, %d levels", t.Lower, t.Upper, t.Levels),
		"order size: " + size,
		t.spend(),
		"take-profit: " + tp,
		"stop-loss: " + sl,
		"on exit: " + onExitText[t.OnExit],
	}
}

var onExitText = map[string]string{
	live.OnExitPause: "pause (cancel the grid while the price is out of range, place it again when it is back)",
	live.OnExitStop:  "stop (flatten and stop when the price leaves the range)",
	live.OnExitTrail: "trail (move the range with the price)",
}

// spend is the most the grid can spend: every level bought at its price.
func (t terms) spend() string {
	total := t.QuoteAmount * float64(t.Levels)
	if t.OrderSize > 0 {
		total = 0
		for i := 0; i < t.Levels; i++ {
			px := t.Upper
			if i < t.Levels-1 {
				px = t.Lower + (t.Upper-t.Lower)/float64(t.Levels-1)*float64(i)
			}
			total += px * t.OrderSize
		}
	}
	num := func(v float64) string { return strconv.FormatFloat(v, 'g', 8, 64) }
	s := "most the grid can spend: " + num(total) + " quote, if every level buys"
	if t.Futures && t.Leverage > 0 {
		s += fmt.Sprintf(" (margin about %s at %gx)", num(total/t.Leverage), t.Leverage)
	}
	if t.OnExit == live.OnExitTrail && t.OrderSize > 0 {
		s += "; trail moves the range, and this sum with it"
	}
	return s
}

// ask joins a first line and the settings into one question: the terminal,
// the window and an agent's NEEDS_PERSON all show this text.
func (t terms) ask(head string, more ...string) string {
	lines := []string{head}
	for _, l := range append(t.lines(), more...) {
		lines = append(lines, "  "+l)
	}
	return strings.Join(lines, "\n")
}

func countOrders(n int) string {
	if n == 1 {
		return "1 order"
	}
	return strconv.Itoa(n) + " orders"
}

// startQuestion asks for a new grid, or for a resume of the run that is
// on the exchange.
func startQuestion(l *loaded, t terms, price float64) string {
	now := fmt.Sprintf("price now: about %g", price)
	if l.running() {
		return t.ask(fmt.Sprintf("%s: resume bot %q, whose run has %s on the exchange, and watch them again?",
			t.mode(), t.Bot, countOrders(len(liveOrders(&l.rt)))), now)
	}
	return t.ask(fmt.Sprintf("%s: start bot %q and place its grid?", t.mode(), t.Bot), now)
}

// stopQuestion asks for a stop, and with flatten for the close of the
// bot's position too.
func stopQuestion(l *loaded, t terms, flatten bool) string {
	head := fmt.Sprintf("%s: stop bot %q and cancel its %s?", t.mode(), t.Bot, countOrders(len(liveOrders(&l.rt))))
	if flatten {
		head = fmt.Sprintf("%s: stop bot %q, cancel its %s and close its position at the market price?", t.mode(), t.Bot, countOrders(len(liveOrders(&l.rt))))
	}
	if movedSinceStart(&l.rt, t) {
		return t.ask(head, "WARNING: "+errMoved.Error()+"; cuwan cancels with the key now stored, so check the exchange by hand")
	}
	return t.ask(head)
}

// errMoved means a run's bot or account is not the one it started with.
var errMoved = errors.New("this run started with other settings or another key than the bot and its exchange have now")

// movedSinceStart reports whether the run was started with other terms. A
// run of cuwan 1.0.0 has no record of them.
func movedSinceStart(rt *store.Runtime, t terms) bool {
	plan := rt.Meta["plan"]
	return plan != "" && plan != t.sum()
}

// changed is the error when what a person saw is no longer what would run.
func changed(name, done string) error {
	return fmt.Errorf("bot %s or its exchange changed after the question; %s; run the command again to see what it would do now", name, done)
}
