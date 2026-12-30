package cli

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
)

// threeQuestions runs args as a person on Linux and as a person on macOS,
// who both say no, and as an agent. It returns what each was shown: the
// question typed at the terminal, the window's text and the agent's
// NEEDS_PERSON message.
func threeQuestions(t *testing.T, args ...string) (tty, window, hint string) {
	t.Helper()
	return threeQuestionsIn(t, "", args...)
}

// threeQuestionsIn is threeQuestions with in on stdin each time.
func threeQuestionsIn(t *testing.T, in string, args ...string) (tty, window, hint string) {
	t.Helper()
	prevScripted, prevTTY, prevWindow := scripted, openTTY, askInWindow
	t.Cleanup(func() { scripted, openTTY, askInWindow = prevScripted, prevTTY, prevWindow })
	term := &fakeTTY{in: strings.NewReader("n\n")}
	scripted = func() bool { return false }
	openTTY = func() (io.ReadWriteCloser, error) { return term, nil }
	askInWindow = func(q, _ string) (bool, error) { window = q; return false, nil }
	onOS(t, "linux")
	if code, e := callIn(t, in, args...); code == 0 {
		t.Fatalf("%v: a no went ahead: %+v", args, e)
	}
	onOS(t, "darwin")
	if code, e := callIn(t, in, args...); code == 0 {
		t.Fatalf("%v: a no went ahead: %+v", args, e)
	}
	scripted = out.JSON // the agent: CUWAN_AGENT=1, set by setup
	_, e := callIn(t, in, args...)
	return strings.TrimSuffix(term.out.String(), " [y/N] "), window, e.Error
}

// sameEverywhere checks that the terminal, the window and the agent were
// shown one text, and that it holds every wanted part.
func sameEverywhere(t *testing.T, tty, window, hint string, want, wantNot []string) {
	t.Helper()
	if tty == "" || tty != window {
		t.Errorf("the terminal and the window differ:\n%s\n---\n%s", tty, window)
	}
	if !strings.Contains(hint, "NEEDS_PERSON") || !strings.Contains(hint, window) {
		t.Errorf("the agent's NEEDS_PERSON does not hold the question:\n%s\n---\n%s", hint, window)
	}
	for _, w := range want {
		if !strings.Contains(window, w) {
			t.Errorf("the question does not say %q:\n%s", w, window)
		}
	}
	for _, w := range wantNot {
		if strings.Contains(window, w) {
			t.Errorf("the question says %q:\n%s", w, window)
		}
	}
}

// The start question shows every setting that decides what the bot trades,
// says LIVE or TESTNET in words, and is the same at the terminal, in the
// window and in the agent's NEEDS_PERSON.
func TestStartQuestionShowsEverySetting(t *testing.T) {
	t.Run("live futures", func(t *testing.T) {
		setup(t, &fakeEx{perms: permsTrade})
		changeStore(t, func(s *store.State) {
			b := s.Bots["g"]
			b.TakeProfit, b.StopLoss, b.OnExit = 120, 80, live.OnExitTrail
			s.Bots["g"] = b
		})
		tty, window, hint := threeQuestions(t, "run", "start", "g")
		sameEverywhere(t, tty, window, hint, []string{
			"LIVE", "REAL MONEY", `"g"`, `"fx"`, `"BTCUSDT"`, "futures", "5x", "90 to 110", "5 levels",
			"0.01 per order", "most the grid can spend: 5 ", "take-profit: 120", "stop-loss: 80", "on exit: trail",
		}, []string{"TESTNET"})
	})
	t.Run("testnet spot", func(t *testing.T) {
		setup(t, &fakeEx{perms: permsTrade})
		changeStore(t, func(s *store.State) {
			s.Exchanges["sx"] = store.Exchange{Name: "sx", Venue: "binance", Market: "spot", Secret: "k", Testnet: true}
			s.Bots["s"] = store.Bot{Name: "s", Exchange: "sx", Symbol: "ETHUSDT", Lower: 1, Upper: 4, Levels: 4, QuoteAmount: 20}
		})
		tty, window, hint := threeQuestions(t, "run", "start", "s")
		sameEverywhere(t, tty, window, hint, []string{
			"TESTNET", `"s"`, `"sx"`, `"ETHUSDT"`, "spot", "1 to 4", "4 levels", "20 quote per order",
			"most the grid can spend: 80 ", "take-profit: none", "stop-loss: none", "on exit: pause",
		}, []string{"LIVE", "futures"})
	})
}

// changeStore changes the store as another cuwan process would.
func changeStore(t *testing.T, change func(s *store.State)) {
	t.Helper()
	e, err := newEnv()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(func(s *store.State) error { change(s); return nil }); err != nil {
		t.Fatal(err)
	}
}

// yesAfter makes a person on macOS say yes, after change has run while the
// window was open.
func yesAfter(t *testing.T, change func(s *store.State)) {
	t.Helper()
	onOS(t, "darwin")
	prevScripted, prevWindow := scripted, askInWindow
	t.Cleanup(func() { scripted, askInWindow = prevScripted, prevWindow })
	scripted = func() bool { return false }
	askInWindow = func(string, string) (bool, error) { changeStore(t, change); return true, nil }
}

// changes are what can change between the question and the start: each
// setting that decides what the bot trades, and the account behind its
// exchange name.
var changes = map[string]func(s *store.State){
	"lower":       func(s *store.State) { b := s.Bots["g"]; b.Lower = 80; s.Bots["g"] = b },
	"upper":       func(s *store.State) { b := s.Bots["g"]; b.Upper = 120; s.Bots["g"] = b },
	"levels":      func(s *store.State) { b := s.Bots["g"]; b.Levels = 9; s.Bots["g"] = b },
	"order size":  func(s *store.State) { b := s.Bots["g"]; b.OrderSize = 1; s.Bots["g"] = b },
	"quote size":  func(s *store.State) { b := s.Bots["g"]; b.OrderSize, b.QuoteAmount = 0, 50; s.Bots["g"] = b },
	"leverage":    func(s *store.State) { b := s.Bots["g"]; b.Leverage = 20; s.Bots["g"] = b },
	"take-profit": func(s *store.State) { b := s.Bots["g"]; b.TakeProfit = 200; s.Bots["g"] = b },
	"stop-loss":   func(s *store.State) { b := s.Bots["g"]; b.StopLoss = 1; s.Bots["g"] = b },
	"on exit":     func(s *store.State) { b := s.Bots["g"]; b.OnExit = live.OnExitStop; s.Bots["g"] = b },
	"symbol":      func(s *store.State) { b := s.Bots["g"]; b.Symbol = "ETHUSDT"; s.Bots["g"] = b },
	"exchange": func(s *store.State) {
		s.Exchanges["fy"] = store.Exchange{Name: "fy", Venue: "binance", Market: "usdm", Secret: "k"}
		b := s.Bots["g"]
		b.Exchange = "fy"
		s.Bots["g"] = b
	},
	"key replaced": func(s *store.State) { s.Secrets["k"] = "OTHERKEY:OTHERSECRET" },
	"exchange re-added with another key": func(s *store.State) {
		s.Secrets["k2"] = "OTHERKEY:OTHERSECRET"
		delete(s.Exchanges, "fx")
		s.Exchanges["fx"] = store.Exchange{Name: "fx", Venue: "binance", Market: "usdm", Secret: "k2", CreatedAt: time.Now().UTC()}
	},
	"exchange re-added with the same key": func(s *store.State) {
		delete(s.Exchanges, "fx")
		s.Exchanges["fx"] = store.Exchange{Name: "fx", Venue: "binance", Market: "usdm", Secret: "k", CreatedAt: time.Now().UTC()}
	},
	"exchange now on its testnet": func(s *store.State) { x := s.Exchanges["fx"]; x.Testnet = true; s.Exchanges["fx"] = x },
	"bot removed":                 func(s *store.State) { delete(s.Bots, "g") },
}

// noOrderSent checks that the venue got no order, cancel or leverage call.
func noOrderSent(t *testing.T, fx *fakeEx, what string) {
	t.Helper()
	for _, c := range fx.calls {
		if c == "place" || c == "cancel" || c == "leverage" {
			t.Errorf("%s: the venue was called: %v", what, fx.calls)
			return
		}
	}
}

// A change between the person's yes and the start makes the start fail
// before it sends anything: the bot that would trade is not the one the
// person saw.
func TestStartFailsWhenSomethingChangesAfterTheQuestion(t *testing.T) {
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade}
			setup(t, fx)
			yesAfter(t, change)
			code, e := call(t, "run", "start", "g")
			if code == 0 || !strings.Contains(e.Error, "changed after the question") {
				t.Errorf("%d %+v", code, e)
			}
			noOrderSent(t, fx, name)
			if rt := savedRuntime(t); rt.Status != "" {
				t.Errorf("a runtime was saved: %+v", rt)
			}
		})
	}
}

// Without a change, the same path starts the bot: the check above is not
// a start that always fails.
func TestStartGoesAheadWhenNothingChanged(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	setup(t, fx)
	yesAfter(t, func(*store.State) {})
	if code, e := call(t, "run", "start", "g"); code != 0 || countCalls(fx.calls, "place") != 5 {
		t.Fatalf("%d %+v %v", code, e, fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "running" || rt.Meta["plan"] == "" {
		t.Fatalf("runtime %+v", rt)
	}
}

// While a `run start`, a live loop or a `run stop` holds the bot's lock,
// the bot cannot be changed or removed, and the key of its exchange cannot
// be replaced: the start checks what it will trade once, under that lock.
func TestNothingChangesUnderAHeldBot(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	home := setup(t, fx)
	asPerson(t, "y")
	lock, err := live.TryLock(home, "g")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	for _, a := range [][]string{
		{"bot", "edit", "g", "--lower", "80"},
		{"bot", "edit", "g", "--exchange", "fy"},
		{"bot", "rm", "g"},
	} {
		changeStore(t, func(s *store.State) {
			s.Exchanges["fy"] = store.Exchange{Name: "fy", Venue: "binance", Market: "usdm", Secret: "k"}
		})
		if code, e := call(t, a...); code == 0 || !strings.Contains(e.Error, "stop it") {
			t.Errorf("%v under a held bot: %d %+v", a, code, e)
		}
	}
	if code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k"); code == 0 || !strings.Contains(e.Error, `"g"`) {
		t.Errorf("secret set under a held bot: %d %+v", code, e)
	}
	e, _ := newEnv()
	_ = e.st.View(func(s *store.State) error {
		if b := s.Bots["g"]; b.Lower != 90 || b.Exchange != "fx" {
			t.Errorf("bot changed: %+v", b)
		}
		if s.Secrets["k"] != "FAKEKEY:FAKESECRET" {
			t.Error("the key was replaced")
		}
		return nil
	})
}

// The key under a bot that is not stopped is replaced only after a
// person's yes, to a question that says what changes. An agent gets
// NEEDS_PERSON, a person's no changes nothing, and putting back the key
// the run started with needs no question.
func TestSecretSetKeepsTheKeyOfARun(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	startedRun(t, fx)
	scripted = out.JSON // the agent
	code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k")
	if code == 0 || !strings.Contains(e.Error, "NEEDS_PERSON") || !strings.Contains(e.Error, `"g"`) {
		t.Errorf("an agent replaced the key under a running bot: %d %+v", code, e)
	}
	asPerson(t, "n")
	if code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k"); code == 0 {
		t.Errorf("a no replaced the key: %+v", e)
	}
	keyIs(t, "FAKEKEY:FAKESECRET")
	changeStore(t, func(s *store.State) { s.Secrets["k"] = "OTHERKEY:OTHERSECRET" }) // as an earlier cuwan could
	scripted = out.JSON
	if code, e := callIn(t, "FAKEKEY:FAKESECRET\n", "secret", "set", "k"); code != 0 {
		t.Errorf("putting back the run's key was refused: %d %+v", code, e)
	}
	if code, e := callIn(t, "spare\n", "secret", "set", "unused"); code != 0 {
		t.Errorf("a secret no bot uses: %d %+v", code, e)
	}
}

// keyIs checks the stored value of secret k.
func keyIs(t *testing.T, want string) {
	t.Helper()
	e, _ := newEnv()
	_ = e.st.View(func(s *store.State) error {
		if s.Secrets["k"] != want {
			t.Errorf("secret k changed")
		}
		return nil
	})
}

// The README's way to clear a bot whose key was turned off at the
// exchange: its cancels fail, so the bot stays as it is; a person stores a
// new key of the same account under the same name, then `run stop` clears
// the bot. The run keeps what it started with, so it does not resume and
// `--flatten` is refused.
func TestKeyTurnedOffAtTheExchange(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	prevOpen := openDriver
	t.Cleanup(func() { openDriver = prevOpen })
	openDriver = func(c exchangex.Config) (exchangex.Exchange, error) { fx.dead = c.APIKey == "FAKEKEY"; return fx, nil }
	if code, e := call(t, "run", "stop", "g"); code == 0 {
		t.Fatalf("a stop with a key that is turned off: %+v", e)
	}
	if rt := savedRuntime(t); rt.Status != "running" {
		t.Fatalf("status %q", rt.Status)
	}
	tty, window, hint := threeQuestionsIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k")
	sameEverywhere(t, tty, window, hint, []string{
		"LIVE", "replace the key", `"k"`, `"g"`, `"fx"`, `"BTCUSDT"`, "does not resume", "--flatten",
	}, nil)
	asPerson(t, "y")
	if code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k"); code != 0 {
		t.Fatalf("a person's new key was refused: %+v", e)
	}
	keyIs(t, "NEWKEY:NEWSECRET")
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "started with other settings or another key") {
		t.Errorf("resume with the new key: %d %+v", code, e)
	}
	if code, e := call(t, "run", "stop", "g", "--flatten"); code == 0 || fx.closes != 0 {
		t.Errorf("flatten with the new key: %d %+v", code, e)
	}
	fx.calls = nil
	if code, e := call(t, "run", "stop", "g"); code != 0 {
		t.Fatalf("stop with the new key: %+v", e)
	}
	if n := countCalls(fx.calls, "cancel"); n != 5 {
		t.Errorf("cancels %d, want the 5 grid orders: %v", n, fx.calls)
	}
	if rt := savedRuntime(t); rt.Status != "stopped" {
		t.Errorf("status %q", rt.Status)
	}
	if code, e := call(t, "bot", "rm", "g"); code != 0 {
		t.Errorf("bot rm after the stop: %+v", e)
	}
}

// The question of `secret set` is bound like the others: a change to the
// bot while it is open stores nothing.
func TestSecretSetFailsWhenTheBotChangesAfterTheQuestion(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	startedRun(t, fx)
	yesAfter(t, changes["symbol"])
	if code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k"); code == 0 || !strings.Contains(e.Error, "changed after the question") {
		t.Errorf("%d %+v", code, e)
	}
	keyIs(t, "FAKEKEY:FAKESECRET")
}

// A run of cuwan 1.0.0 has no record of what it started with: setting its
// key to the value stored already needs no question, and a new key, once a
// person said yes, leaves the run a record of the old key, so it does not
// resume on the new one.
func TestSecretSetOnARunOfAnEarlierCuwan(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	startedRun(t, fx)
	changeStore(t, func(s *store.State) { rt := s.Runtimes["g"]; delete(rt.Meta, "plan"); s.Runtimes["g"] = rt })
	scripted = out.JSON
	if code, e := callIn(t, "FAKEKEY:FAKESECRET\n", "secret", "set", "k"); code != 0 {
		t.Errorf("the same key again: %d %+v", code, e)
	}
	asPerson(t, "y")
	if code, e := callIn(t, "NEWKEY:NEWSECRET\n", "secret", "set", "k"); code != 0 {
		t.Fatalf("a person's new key: %+v", e)
	}
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "started with other settings or another key") {
		t.Errorf("resume on the new key: %d %+v", code, e)
	}
}

// A run that appears between the question and the start (the question
// offered a new grid), and a bot that stops fitting its exchange, fail the
// start under the lock, before anything is sent.
func TestStartFailsWhenTheRunOrTheFitChangesAfterTheQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		before, change func(s *store.State)
	}{
		"a run appears": {nil, func(s *store.State) {
			s.Runtimes["g"] = store.Runtime{Bot: "g", Status: "running", Meta: map[string]string{"run_id": "other"}}
		}},
		"leverage over the cap": {
			func(s *store.State) { b := s.Bots["g"]; b.Leverage = 20; s.Bots["g"] = b },
			func(s *store.State) { b := s.Bots["g"]; b.Leverage = 25; s.Bots["g"] = b },
		},
		"a bot whose name differs only in case": {nil, func(s *store.State) { b := s.Bots["g"]; b.Name = "G"; s.Bots["G"] = b }},
	} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade}
			setup(t, fx)
			if c.before != nil {
				changeStore(t, c.before)
			}
			yesAfter(t, c.change)
			code, e := call(t, "run", "start", "g")
			if code == 0 || !strings.Contains(e.Error, "changed after the question") {
				t.Errorf("%d %+v", code, e)
			}
			noOrderSent(t, fx, name)
		})
	}
}

// A run that halts between the resume question and the resume is not
// resumed, and nothing of it is cancelled by the start.
func TestResumeRefusedWhenTheRunHaltsAfterTheQuestion(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	yesAfter(t, func(s *store.State) { rt := s.Runtimes["g"]; rt.Status = "halted"; s.Runtimes["g"] = rt })
	if code, e := call(t, "run", "start", "g"); code == 0 || !strings.Contains(e.Error, "only a running bot resumes") {
		t.Errorf("%d %+v", code, e)
	}
	noOrderSent(t, fx, "resume")
	if rt := savedRuntime(t); rt.Status != "halted" || len(rt.Orders) != 5 {
		t.Errorf("runtime %+v", rt)
	}
}

// Names and values come from whoever adds a bot or an exchange, which may
// be an agent. Control characters, line breaks and bidi marks are refused,
// so no name can change how a question or a command reads. A store that
// already holds such a name still opens.
func TestNamesWithControlCharactersAreRefused(t *testing.T) {
	setup(t, &fakeEx{perms: permsTrade})
	for _, odd := range []string{"a\nb", "a\rb", "a\x07b", "a\x7fb", "a\u0085b", "a\u202eb", "a\u200fb", "a\u2066b", "a\u061cb", "a\xffb"} {
		for _, a := range [][]string{
			{"bot", "add", odd, "--exchange", "fx", "--symbol", "S", "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1", "--leverage", "3"},
			{"bot", "add", "b", "--exchange", "fx", "--symbol", odd, "--lower", "1", "--upper", "5", "--levels", "4", "--order-size", "1", "--leverage", "3"},
			{"bot", "edit", "g", "--symbol", odd},
			{"exchange", "add", odd, "--venue", "binance", "--secret", "k", "--live"},
		} {
			if code, e := call(t, a...); code != 2 {
				t.Errorf("%q accepted: %d %+v", a, code, e)
			}
		}
	}
	changeStore(t, func(s *store.State) { b := s.Bots["g"]; b.Name = "g\u202ex"; s.Bots[b.Name] = b })
	if code, e := call(t, "bot", "list"); code != 0 || len(e.Data.([]any)) != 2 {
		t.Errorf("a store with an odd name: %d %+v", code, e)
	}
}

// The command in NEEDS_PERSON quotes a name the shell would read another
// way, so the person runs the command for that bot and no other.
func TestNeedsPersonQuotesTheName(t *testing.T) {
	setup(t, &fakeEx{perms: permsTrade})
	for name, want := range map[string]string{
		"g x$(y)": "cuwan run start 'g x$(y)'",
		"it's":    `cuwan run start 'it'\''s'`,
		"g\nx":    `cuwan run start "g\nx"`,
	} {
		changeStore(t, func(s *store.State) { b := s.Bots["g"]; b.Name = name; s.Bots[name] = b })
		_, e := call(t, "run", "start", name)
		if !strings.Contains(e.Error, "NEEDS_PERSON: a person runs this: "+want+"\n") {
			t.Errorf("%q: %s", name, e.Error)
		}
		changeStore(t, func(s *store.State) { delete(s.Bots, name) })
	}
}

// The grid is split at the price the person saw. When the price moves more
// than one grid level before the orders go out, the person is asked again
// with the new price; within one level the start goes ahead at the new one.
func TestPriceMovedAfterTheYes(t *testing.T) {
	t.Run("more than one level", func(t *testing.T) {
		fx := &fakeEx{perms: permsTrade, ticks: []float64{100, 120}}
		setup(t, fx)
		onOS(t, "darwin")
		var asked []string
		prevScripted, prevWindow := scripted, askInWindow
		t.Cleanup(func() { scripted, askInWindow = prevScripted, prevWindow })
		scripted = func() bool { return false }
		askInWindow = func(q, _ string) (bool, error) { asked = append(asked, q); return len(asked) == 1, nil }
		if code, e := call(t, "run", "start", "g"); code == 0 {
			t.Errorf("started after a no: %+v", e)
		}
		if len(asked) != 2 || !strings.Contains(asked[1], "price now: about 120") {
			t.Errorf("questions %q", asked)
		}
		noOrderSent(t, fx, "moved")
	})
	t.Run("within one level", func(t *testing.T) {
		fx := &fakeEx{perms: permsTrade, ticks: []float64{100, 103}}
		setup(t, fx)
		asPerson(t, "y")
		if code, e := call(t, "run", "start", "g"); code != 0 {
			t.Fatalf("%+v", e)
		}
		for _, r := range fx.orders {
			if r.Price == 100 && r.Side != "buy" {
				t.Errorf("the order at 100 is a %s: the grid was split at the price before the yes", r.Side)
			}
		}
	})
}

// A trail run trades a range that moved with the price. Its resume and stop
// questions show that range, not only the bot's own. The bot holds a
// position, so the plain stop asks.
func TestTrailRunQuestionsShowTheRunRange(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, fillBuys: true}
	setup(t, fx)
	changeStore(t, func(s *store.State) { b := s.Bots["g"]; b.OnExit = live.OnExitTrail; s.Bots["g"] = b })
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	changeStore(t, func(s *store.State) { rt := s.Runtimes["g"]; rt.Meta["trail_shift"] = "5"; s.Runtimes["g"] = rt })
	for _, a := range [][]string{{"run", "start", "g"}, {"run", "stop", "g"}} {
		tty, window, hint := threeQuestions(t, a...)
		sameEverywhere(t, tty, window, hint, []string{"95 to 115"}, nil)
	}
}

// startedRun starts bot g as a person, with the loop left out: the bot is
// left running with its 5 grid orders, as a loop that died leaves it.
func startedRun(t *testing.T, fx *fakeEx) {
	t.Helper()
	setup(t, fx)
	asPerson(t, "y")
	if code, e := call(t, "run", "start", "g"); code != 0 {
		t.Fatalf("start: %+v", e)
	}
	fx.calls = nil
}

// The question of `run stop --flatten` shows the account and the bot it
// closes on, the same everywhere; a change after it stops the stop before
// anything is cancelled or closed.
func TestFlattenQuestionIsBound(t *testing.T) {
	t.Run("question", func(t *testing.T) {
		startedRun(t, &fakeEx{perms: permsTrade})
		tty, window, hint := threeQuestions(t, "run", "stop", "g", "--flatten")
		sameEverywhere(t, tty, window, hint, []string{
			"LIVE", `"g"`, `"fx"`, `"BTCUSDT"`, "futures", "5x", "close its position", "5 orders",
		}, nil)
	})
	for _, name := range []string{"key replaced", "symbol", "exchange re-added with the same key"} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade, fillBuys: true}
			startedRun(t, fx)
			yesAfter(t, changes[name])
			code, e := call(t, "run", "stop", "g", "--flatten")
			if code == 0 || !strings.Contains(e.Error, "changed after the question") {
				t.Errorf("%d %+v", code, e)
			}
			noOrderSent(t, fx, name)
			if fx.closes != 0 {
				t.Errorf("closed %d times", fx.closes)
			}
			if rt := savedRuntime(t); rt.Status != "running" {
				t.Errorf("status %q", rt.Status)
			}
		})
	}
}

// A run whose account changed after its start (an earlier cuwan replaced
// the key): a flatten is refused, since it would close on another account,
// and the question of a plain stop says so.
func TestStopOfARunWhoseKeyChanged(t *testing.T) {
	fx := &fakeEx{perms: permsTrade, fillBuys: true}
	startedRun(t, fx)
	changeStore(t, changes["key replaced"])
	yesAfter(t, func(*store.State) {})
	if code, e := call(t, "run", "stop", "g", "--flatten"); code == 0 || !strings.Contains(e.Error, "started with other settings or another key") {
		t.Errorf("flatten: %d %+v", code, e)
	}
	noOrderSent(t, fx, "flatten")
	tty, window, hint := threeQuestions(t, "run", "stop", "g")
	sameEverywhere(t, tty, window, hint, []string{"started with other settings or another key", "Cuwan no longer runs the preventive close"}, nil)
}

// A start that resumes a run says so in its question, with the run's order
// count; a change after the question stops it before anything is sent, and
// a run whose settings or key changed since its start does not resume.
func TestResumeQuestionIsBound(t *testing.T) {
	t.Run("question", func(t *testing.T) {
		startedRun(t, &fakeEx{perms: permsTrade})
		tty, window, hint := threeQuestions(t, "run", "start", "g")
		sameEverywhere(t, tty, window, hint, []string{"LIVE", "resume", "5 orders", `"BTCUSDT"`, "5x"}, nil)
	})
	for _, name := range []string{"key replaced", "lower", "exchange re-added with another key"} {
		t.Run(name, func(t *testing.T) {
			fx := &fakeEx{perms: permsTrade}
			startedRun(t, fx)
			yesAfter(t, changes[name])
			code, e := call(t, "run", "start", "g")
			if code == 0 || !strings.Contains(e.Error, "changed after the question") {
				t.Errorf("%d %+v", code, e)
			}
			noOrderSent(t, fx, name)
			if rt := savedRuntime(t); rt.Status != "running" {
				t.Errorf("status %q", rt.Status)
			}
		})
	}
	t.Run("changed since the start", func(t *testing.T) {
		fx := &fakeEx{perms: permsTrade}
		startedRun(t, fx)
		changeStore(t, changes["key replaced"])
		yesAfter(t, func(*store.State) {})
		code, e := call(t, "run", "start", "g")
		if code == 0 || !strings.Contains(e.Error, "started with other settings or another key") {
			t.Errorf("%d %+v", code, e)
		}
		noOrderSent(t, fx, "resume")
	})
	t.Run("run of an earlier cuwan", func(t *testing.T) {
		fx := &fakeEx{perms: permsTrade}
		startedRun(t, fx)
		changeStore(t, func(s *store.State) { rt := s.Runtimes["g"]; delete(rt.Meta, "plan"); s.Runtimes["g"] = rt })
		yesAfter(t, func(*store.State) {})
		if code, e := call(t, "run", "start", "g"); code != 0 {
			t.Fatalf("%d %+v", code, e)
		}
		if rt := savedRuntime(t); rt.Meta["plan"] == "" {
			t.Errorf("the resumed run has no record of what it trades: %+v", rt.Meta)
		}
	})
}
