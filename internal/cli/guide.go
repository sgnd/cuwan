package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
)

const guideText = `Cuwan agent playbook

1. Set CUWAN_AGENT=1: JSON out, no prompts, a missing yes is an error. When output
   is not a terminal, every answer, errors too, is one JSON envelope on stdout:
   read stdout and check ok. Errors go to stderr only at a terminal.
2. cuwan schema lists every command; cuwan doctor checks the folder, the key store
   and each exchange's clock (the key store once the store exists, after the first write).
   With no key store (a Linux server or CI box without a Secret Service) the lists of
   an empty store answer empty and the first write fails, keeping nothing.
3. Secrets come from stdin only: printf '%s' "$KEY:$SECRET" | cuwan secret set NAME.
   Output shows [hidden] and [secret:NAME], never a value.
4. Venues: binance (spot, usdm) live; hyperliquid (perp) on --testnet only.
   cuwan exchange add NAME --venue binance --market usdm --secret NAME --testnet
   Start on --testnet; add a second exchange with --live (real money) later.
5. Bots need a size: --order-size (base asset) or --quote-amount (quote asset).
   cuwan bot add NAME --exchange EX --symbol SYM --lower N --upper N --levels N --order-size N
   Range exits: --on-exit stop|pause|trail (pause is the default), --take-profit, --stop-loss.
6. Leverage is capped at 20x. The preventive close before liquidation is always on.
7. cuwan run start NAME --dry-run is always allowed, and so is cuwan run stop NAME of a
   bot that holds no position: it cancels the bot's orders and marks it stopped. A live
   start, run stop --flatten, run stop of a bot that holds a position (the position
   stays open and Cuwan no longer runs the preventive close) and rm need a person's
   yes: in a window on macOS, typed at the terminal on Linux. An agent gets
   NEEDS_PERSON with the command and the question to show the person. Never answer
   that question yourself.
   Never end a live loop with a signal or kill. SIGINT, SIGTERM or SIGHUP cancels the
   bot's orders and halts it; cuwan run stop then marks it stopped. kill -9 leaves the orders.
   A futures exchange needs --leverage, a whole number from 1 to 20.
8. cuwan guide install --project (or --dry-run) adds the skill for agents; the home-wide
   install is for a person.`

func cmdGuide(args []string) int {
	if len(args) > 0 {
		return out.Fail("guide", fmt.Errorf("unknown verb %q", args[0]), 2, "cuwan guide install")
	}
	out.Print(os.Stdout, "guide", map[string]string{"text": guideText}, guideText)
	return 0
}

func cmdVersion(args []string) int {
	if f, err := parse(args, nil, nil); err != nil || len(f.pos) > 0 {
		return out.Fail("version", errors.New("usage: "+usage["version"]), 2)
	}
	out.Print(os.Stdout, "version", map[string]string{"version": Version, "go": runtime.Version()}, "cuwan "+Version)
	return 0
}

func cmdSchema(args []string) int {
	s := map[string]any{
		"envelope": map[string]string{"ok": "bool", "command": "string", "data": "object|array", "error": "string", "hints": "string[]"},
		"commands": Commands(),
		"guards":   map[string]any{"max_leverage": live.MaxLeverage, "preventive_close": "always on", "switch": false},
		"secrets":  []string{"[hidden]", "[secret:NAME]"},
	}
	out.Print(os.Stdout, "schema", s, strings.Join(Commands(), "\n"))
	return 0
}

// cmdDoctor checks the folder, that the store opens with the key, and how
// far each exchange's clock is from this computer's.
func cmdDoctor(args []string) int {
	dir, err := home()
	if err != nil {
		return out.Fail("doctor", err, 1)
	}
	d := map[string]any{"home": dir, "store": "missing (made on the first write)", "key_store": "not checked yet: the store key is made on the first write; run cuwan doctor again after it"}
	var clockLines []string
	if store.Exists(dir) {
		e, err := newEnv()
		var names []string
		if err == nil {
			err = e.st.View(func(s *store.State) error {
				for name := range s.Exchanges {
					names = append(names, name)
				}
				return nil
			})
		}
		if err != nil {
			return out.Fail("doctor", fmt.Errorf("the store does not open: %w", err), 1)
		}
		d["store"], d["key_store"] = "opens", "ok"
		sort.Strings(names)
		clocks := map[string]any{}
		for _, name := range names {
			if c, ok := clockOf(e, name); ok {
				clocks[name] = c
				clockLines = append(clockLines, fmt.Sprintf("clock of %s: %s", name, c["text"]))
			}
		}
		if len(clocks) > 0 {
			d["clocks"] = clocks
		}
	}
	text := fmt.Sprintf("home: %s\nstore: %s\nkey store: %s", d["home"], d["store"], d["key_store"])
	for _, l := range clockLines {
		text += "\n" + l
	}
	out.Print(os.Stdout, "doctor", d, text)
	return 0
}

// clockOf reads how far exchange name's clock is from this computer's,
// when its driver signs with the venue's time. A clock that cannot be read
// is named with its error; doctor still succeeds.
func clockOf(e *env, name string) (map[string]any, bool) {
	_, drv, err := e.driver(name)
	var off time.Duration
	if err == nil {
		c, ok := drv.(exchangex.Clock)
		if !ok {
			return nil, false
		}
		off, err = c.ClockOffset(context.Background())
	}
	if err != nil {
		return map[string]any{"error": err.Error(), "text": "not read (" + err.Error() + ")"}, true
	}
	off = off.Round(time.Millisecond)
	text := off.String() + " ahead of this computer"
	if off < 0 {
		text = (-off).String() + " behind this computer"
	}
	return map[string]any{"offset_ms": off.Milliseconds(), "text": "the venue is " + text + "; cuwan signs with the venue's time"}, true
}
