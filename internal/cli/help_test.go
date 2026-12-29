package cli

import (
	"strings"
	"testing"
)

// groups returns the nouns that only work with a verb ("bot", "run", ...).
func groups() map[string][]string {
	g := map[string][]string{}
	for k := range table {
		if noun, verb, ok := strings.Cut(k, " "); ok {
			if _, alone := table[noun]; !alone {
				g[noun] = append(g[noun], verb)
			}
		}
	}
	return g
}

// A group typed alone, or with a verb it does not have, names the group's
// verbs and exits 2. It used to panic on `cuwan bot`.
func TestGroupWithoutAKnownVerbListsItsVerbs(t *testing.T) {
	setup(t, &fakeEx{})
	g := groups()
	if len(g) == 0 {
		t.Fatal("no groups in table")
	}
	for noun, verbs := range g {
		for _, args := range [][]string{{noun}, {noun, "nope"}} {
			code, e := call(t, args...)
			if code != 2 || e.OK {
				t.Errorf("%v: code %d, %+v", args, code, e)
			}
			hints := strings.Join(e.Hints, " ")
			for _, v := range verbs {
				if !strings.Contains(hints, "cuwan "+noun+" "+v) {
					t.Errorf("%v: hints %q do not name verb %q", args, hints, v)
				}
			}
		}
	}
}

// Every command has a usage line.
func TestEveryCommandHasAUsageLine(t *testing.T) {
	for k := range table {
		if !strings.Contains(usage[k], "cuwan "+k+" ") && !strings.HasSuffix(usage[k], "cuwan "+k) {
			t.Errorf("%q: usage %q", k, usage[k])
		}
	}
	for k := range usage {
		if _, ok := table[k]; !ok {
			t.Errorf("usage for %q, which is not a command", k)
		}
	}
}

// `--help` or `-h` anywhere after a command prints its usage and exits 0;
// the command itself never runs, so a help request cannot start a bot or
// remove a secret.
func TestHelpFlagNeverRunsTheCommand(t *testing.T) {
	setup(t, &fakeEx{})
	keys := Commands()
	prev := table
	t.Cleanup(func() { table = prev })
	ran := ""
	spy := map[string]handler{}
	for _, k := range keys {
		k := k
		spy[k] = func([]string) int { ran = k; return 0 }
	}
	table = spy
	for _, k := range keys {
		for _, flag := range []string{"--help", "-h"} {
			for _, tail := range [][]string{{flag}, {"x", flag}} {
				args := append(strings.Fields(k), tail...)
				ran = ""
				code, e := call(t, args...)
				if ran != "" {
					t.Errorf("%v ran %q", args, ran)
				}
				u, _ := data(e)["usage"].(string)
				if code != 0 || !e.OK || u != usage[k] {
					t.Errorf("%v: code %d, %+v", args, code, e)
				}
			}
		}
	}
}

// A group with --help lists its verbs and exits 0.
func TestGroupHelpListsItsVerbs(t *testing.T) {
	setup(t, &fakeEx{})
	for noun, verbs := range groups() {
		code, e := call(t, noun, "--help")
		if code != 0 || !e.OK {
			t.Errorf("%s --help: code %d, %+v", noun, code, e)
		}
		got, _ := data(e)["usage"].(string)
		for _, v := range verbs {
			if !strings.Contains(got, usage[noun+" "+v]) {
				t.Errorf("%s --help: %q lacks %q", noun, got, v)
			}
		}
	}
}

// A panic in the live loop still cancels the bot's orders and halts it:
// no order is left on the book unwatched. The loop then exits non-zero.
func TestPanicInTheLoopCancelsOrdersAndHalts(t *testing.T) {
	fx := &fakeEx{perms: permsTrade}
	_, _, done := liveLoop(t, fx)
	fx.panicNow.Store(true)
	code := ended(t, done)
	if code == 0 {
		t.Error("exit code 0 after a panic")
	}
	if n := countCalls(fx.calls, "cancel"); n != 5 {
		t.Errorf("cancels %d, want the 5 grid orders: %v", n, fx.calls)
	}
	rt := savedRuntime(t)
	if rt.Status != "halted" || !strings.Contains(rt.Meta["halt_reason"], "panic") {
		t.Errorf("status %q, reason %q", rt.Status, rt.Meta["halt_reason"])
	}
}
