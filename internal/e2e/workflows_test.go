//go:build linux

package e2e

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

var agent = []string{"CUWAN_AGENT=1"}

// want fails the test when r did not exit with code, or when a JSON answer
// does not say ok as expected.
func want(t *testing.T, r result, code int, ok bool) envelope {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit %d, want %d; stdout %q stderr %q", r.code, code, r.stdout, r.stderr)
	}
	e := r.env(t)
	if e.OK != ok {
		t.Fatalf("ok=%v, want %v: %q", e.OK, ok, r.stdout)
	}
	return e
}

// TestWorkflows runs the built binary through each workflow in order, on
// one temp home: secrets, exchanges, bots, a dry run, the reads, the
// person check, and the commands that need no store.
func TestWorkflows(t *testing.T) {
	w := newWorld(t)

	// An empty store answers its lists empty, without making a key.
	e := want(t, w.run("", nil, "secret", "list"), 0, true)
	if string(e.Data) != "[]" {
		t.Fatalf("empty secret list: %s", e.Data)
	}
	if _, err := os.Stat(w.keyFile); err == nil {
		t.Fatal("a list made the store key")
	}

	// secret set and list
	e = want(t, w.run(apiKey+":"+apiSecret+"\n", nil, "secret", "set", "tnkey"), 0, true)
	if !strings.Contains(string(e.Data), `"[hidden]"`) {
		t.Fatalf("secret set data: %s", e.Data)
	}
	if b, err := os.ReadFile(w.keyFile); err != nil || len(strings.TrimSpace(string(b))) != 64 {
		t.Fatalf("the store key did not go to the key store: %q %v", b, err)
	}
	want(t, w.run("", nil, "secret", "set", "empty"), 2, false)
	w.golden("secret-list.json", w.run("", nil, "secret", "list").stdout)

	// exchange add --testnet and list
	e = want(t, w.run("", nil, "exchange", "add", "nolive", "--venue", "binance", "--secret", "tnkey"), 2, false)
	if !strings.Contains(e.Error, "--testnet") {
		t.Fatalf("an exchange without --live or --testnet: %q", e.Error)
	}
	want(t, w.run("", nil, "exchange", "add", "tn", "--venue", "binance", "--market", "usdm", "--secret", "tnkey", "--testnet"), 0, true)
	want(t, w.run("", nil, "exchange", "add", "tn", "--venue", "binance", "--market", "usdm", "--secret", "tnkey", "--testnet"), 1, false)
	w.golden("exchange-list.json", w.run("", nil, "exchange", "list").stdout)
	w.golden("exchange-list.txt", w.runTTY("", "exchange", "list").stdout)

	// bot add, show, edit, list
	want(t, w.run("", nil, "bot", "add", "grid1", "--exchange", "tn", "--symbol", "BTCUSDT",
		"--lower", "90", "--upper", "110", "--levels", "3", "--order-size", "0.01", "--leverage", "5"), 0, true)
	want(t, w.run("", nil, "bot", "add", "bad", "--exchange", "tn", "--symbol", "BTCUSDT",
		"--lower", "110", "--upper", "90", "--levels", "3", "--order-size", "0.01", "--leverage", "5"), 2, false)
	e = want(t, w.run("", nil, "bot", "show", "grid1"), 0, true)
	if !strings.Contains(string(e.Data), `"levels":3`) {
		t.Fatalf("bot show before the edit: %s", e.Data)
	}
	want(t, w.run("", nil, "bot", "edit", "grid1", "--levels", "5"), 0, true)
	w.golden("bot-show.json", w.run("", nil, "bot", "show", "grid1").stdout)
	w.golden("bot-show.txt", w.runTTY("", "bot", "show", "grid1").stdout)
	w.golden("bot-list.txt", w.runTTY("", "bot", "list").stdout)
	want(t, w.run("", nil, "bot", "show", "nobot"), 1, false)

	// run start --dry-run: the plan around the stub's price, nothing sent
	w.golden("run-start-dry-run.json", w.run("", nil, "run", "start", "grid1", "--dry-run").stdout)
	w.golden("run-start-dry-run.txt", w.runTTY("", "run", "start", "grid1", "--dry-run").stdout)

	// orders, positions and balance on the stub
	for _, c := range []string{"orders", "positions", "balance"} {
		w.golden(c+".json", w.run("", nil, c, "tn").stdout)
		w.golden(c+".txt", w.runTTY("", c, "tn").stdout)
	}
	want(t, w.run("", nil, "balance", "nox"), 1, false)

	// The person check: an agent gets NEEDS_PERSON for a live start, a stop
	// that closes the position and a removal, and nothing changes.
	for _, c := range []struct{ args, command string }{
		{"run start grid1", "cuwan run start grid1"},
		{"run stop grid1 --flatten", "cuwan run stop grid1 --flatten"},
		{"bot rm grid1", "cuwan bot rm grid1"},
	} {
		e = want(t, w.run("", agent, strings.Fields(c.args)...), 1, false)
		if !strings.HasPrefix(e.Error, "NEEDS_PERSON: a person runs this: "+c.command+"\n") {
			t.Fatalf("%s as an agent: %q", c.args, e.Error)
		}
	}
	w.golden("bot-rm-agent.json", w.run("", agent, "bot", "rm", "grid1").stdout)
	// A plain stop asks no one. grid1 has not run, so it has no orders to
	// cancel: the stop says so and sends the stub nothing.
	stopped := w.run("", agent, "run", "stop", "grid1")
	want(t, stopped, 0, true)
	w.golden("run-stop-agent.json", stopped.stdout)
	for _, r := range w.stub.requests() {
		if !strings.HasPrefix(r, "GET ") {
			t.Fatalf("the stub got a request that is not a read: %s", r)
		}
	}
	e = want(t, w.run("", nil, "bot", "list"), 0, true)
	if !strings.Contains(string(e.Data), `"grid1"`) {
		t.Fatalf("the bot is gone after a refused removal: %s", e.Data)
	}

	// doctor: the store opens with the key, the stub's clock is read
	e = want(t, w.run("", agent, "doctor"), 0, true)
	var doc struct {
		Home     string                    `json:"home"`
		Store    string                    `json:"store"`
		KeyStore string                    `json:"key_store"`
		Clocks   map[string]map[string]any `json:"clocks"`
	}
	if err := json.Unmarshal(e.Data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Home != w.cuwan || doc.Store != "opens" || doc.KeyStore != "ok" {
		t.Fatalf("doctor: %s", e.Data)
	}
	if c := doc.Clocks["tn"]; c == nil || c["error"] != nil {
		t.Fatalf("doctor did not read the stub's clock: %s", e.Data)
	}

	// A person removes the bot, typing the yes at the terminal.
	r := w.runTTY("n\n", "bot", "rm", "grid1")
	if r.code != 1 || !strings.Contains(r.stderr, "not confirmed") {
		t.Fatalf("a no at the terminal: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	r = w.runTTY("y\n", "bot", "rm", "grid1")
	if r.code != 0 || !strings.Contains(r.stdout, `Remove bot "grid1"? [y/N]`) || !strings.Contains(r.stdout, "removed grid1") {
		t.Fatalf("a yes at the terminal: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	e = want(t, w.run("", nil, "bot", "list"), 0, true)
	if string(e.Data) != "[]" {
		t.Fatalf("bot list after rm: %s", e.Data)
	}
}

// TestCommandsWithoutStore runs the commands that need no store or
// exchange: version, help, a group alone, schema and guide install.
func TestCommandsWithoutStore(t *testing.T) {
	w := newWorld(t)

	w.golden("version.json", w.run("", nil, "version").stdout)
	w.golden("version.txt", w.runTTY("", "version").stdout)
	w.golden("schema.json", w.run("", nil, "schema").stdout)
	w.golden("schema.txt", w.runTTY("", "schema").stdout)

	for _, args := range [][]string{{"--help"}, {"help"}, {}} {
		r := w.runTTY("", args...)
		if r.code != 0 || !strings.Contains(r.stdout, "\nCommands:\n") || !strings.Contains(r.stdout, "cuwan run start") {
			t.Fatalf("cuwan %v: exit %d %q", args, r.code, r.stdout)
		}
	}
	w.golden("bot-help.json", w.run("", nil, "bot", "add", "--help").stdout)

	// A group alone names its verbs.
	w.golden("group-alone.json", w.run("", nil, "bot").stdout)
	r := w.run("", nil, "bot")
	if r.code != 2 {
		t.Fatalf("a group alone: exit %d", r.code)
	}
	want(t, w.run("", nil, "bot", "fly"), 2, false)
	want(t, w.run("", nil, "nosuch"), 2, false)

	// guide install --dry-run writes nothing; the home-wide install needs a person.
	e := want(t, w.run("", agent, "guide", "install", "--dry-run"), 0, true)
	if !strings.Contains(string(e.Data), `"dry_run":true`) || !strings.Contains(string(e.Data), w.home+"/.claude/skills/cuwan/SKILL.md") {
		t.Fatalf("guide install --dry-run: %s", e.Data)
	}
	if _, err := os.Stat(w.home + "/.claude"); err == nil {
		t.Fatal("guide install --dry-run wrote into the home folder")
	}
	e = want(t, w.run("", agent, "guide", "install"), 1, false)
	if !strings.HasPrefix(e.Error, "NEEDS_PERSON") {
		t.Fatalf("guide install as an agent: %q", e.Error)
	}

	// doctor on a new home makes nothing.
	e = want(t, w.run("", agent, "doctor"), 0, true)
	if !strings.Contains(string(e.Data), "missing") {
		t.Fatalf("doctor on a new home: %s", e.Data)
	}
	if _, err := os.Stat(w.cuwan); err == nil {
		t.Fatal("doctor made the store")
	}
	if len(w.stub.requests()) != 0 {
		t.Fatalf("a command without an exchange reached the stub: %v", w.stub.requests())
	}
}
