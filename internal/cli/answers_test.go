package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sgnd/cuwan/internal/store"
)

// noKey makes every read of the store key fail, as on a computer whose
// key store cannot be used, and counts the reads.
func noKey(t *testing.T) *int {
	t.Helper()
	n := 0
	prev := masterKey
	masterKey = func(bool) ([]byte, error) { n++; return nil, errors.New("no key store here") }
	t.Cleanup(func() { masterKey = prev })
	return &n
}

// freshHome is an empty cuwan folder, as right after install.
func freshHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CUWAN_HOME", home)
	t.Setenv("CUWAN_AGENT", "1")
	return home
}

func TestEmptyStoreReadsNeedNoKey(t *testing.T) {
	home := freshHome(t)
	reads := noKey(t)
	for _, c := range [][]string{{"exchange", "list"}, {"bot", "list"}, {"secret", "list"}, {"audit"}} {
		code, e := call(t, c...)
		list, isList := e.Data.([]any)
		if code != 0 || !e.OK || !isList || len(list) != 0 {
			t.Errorf("%v: code %d, envelope %+v; want ok with an empty list", c, code, e)
		}
	}
	if *reads != 0 {
		t.Errorf("the store key was read %d times; an empty store needs none", *reads)
	}
	if store.Exists(home) {
		t.Error("a read made the store")
	}
}

// A store folder that cannot be searched is not an empty store: the reads
// fail instead of answering an empty list, and no key is read or made.
func TestUnsearchableStoreFolderFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can search any folder")
	}
	parent := t.TempDir()
	home := filepath.Join(parent, "cuwan")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUWAN_HOME", home)
	t.Setenv("CUWAN_AGENT", "1")
	reads := noKey(t)
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	for _, c := range [][]string{{"exchange", "list"}, {"bot", "list"}, {"secret", "list"}, {"audit"}} {
		if code, e := call(t, c...); code != 1 || e.OK {
			t.Errorf("%v: code %d, envelope %+v; want a failure", c, code, e)
		}
	}
	if *reads != 0 {
		t.Errorf("the store key was read %d times", *reads)
	}
}

func TestBothLiveAndTestnetSaysChooseOne(t *testing.T) {
	setup(t, &fakeEx{})
	code, e := call(t, "exchange", "add", "ex1", "--venue", "binance", "--secret", "k", "--testnet", "--live")
	if code != 2 || !strings.Contains(e.Error, "choose one of --live") {
		t.Fatalf("%d %q", code, e.Error)
	}
}

func TestDoctorOnAFreshInstallSaysWhatWaits(t *testing.T) {
	freshHome(t)
	noKey(t)
	code, e := call(t, "doctor")
	ks, _ := data(e)["key_store"].(string)
	if code != 0 || !strings.Contains(ks, "not checked yet") || !strings.Contains(ks, "first write") {
		t.Fatalf("%d key_store %q", code, ks)
	}
}

func TestDryRunLinesSayWould(t *testing.T) {
	for action, want := range map[string]string{"created": "would create  p", "updated": "would update  p", "unchanged": "unchanged  p"} {
		if got := installLine(skillFile{Path: "p", Action: action}, true); got != want {
			t.Errorf("%s dry: %q, want %q", action, got, want)
		}
	}
	if got := installLine(skillFile{Path: "p", Action: "created"}, false); got != "created  p" {
		t.Errorf("not dry: %q", got)
	}
}

func TestBotEditWithoutNameShowsEditUsage(t *testing.T) {
	setup(t, &fakeEx{})
	code, e := call(t, "bot", "edit")
	if code != 2 || !strings.Contains(e.Error, "cuwan bot edit") || strings.Contains(e.Error, "bot add") {
		t.Fatalf("%d %q", code, e.Error)
	}
}

func TestVersionRefusesUnknownArguments(t *testing.T) {
	setup(t, &fakeEx{})
	for _, c := range [][]string{{"version", "extra"}, {"version", "--json"}, {"version", "-o", "json"}} {
		if code, e := call(t, c...); code != 2 || e.OK {
			t.Errorf("%v: %d %+v", c, code, e)
		}
	}
	if code, e := call(t, "version"); code != 0 || !e.OK {
		t.Errorf("version: %d %+v", code, e)
	}
}

func TestQuotedTwoWordsIsAnUnknownCommand(t *testing.T) {
	setup(t, &fakeEx{})
	for _, a := range []string{"exchange list", "exchange\tlist", "version "} {
		if code, e := call(t, a); code != 2 || !strings.Contains(e.Error, "unknown command") {
			t.Errorf("%q: %d %q", a, code, e.Error)
		}
	}
}

func TestHelpGivesEveryCommandAFewWords(t *testing.T) {
	s := summaries()
	for _, c := range Commands() {
		w := s[c]
		if w == "" || len(w) > 70 {
			t.Errorf("%s: summary %q; want a few words", c, w)
		}
	}
	if !strings.Contains(s["audit"], "log of every change") {
		t.Errorf("audit: %q does not say what it is", s["audit"])
	}
	h := helpText()
	for _, want := range []string{"  cuwan audit", s["audit"], "not a terminal", "no key store"} {
		if !strings.Contains(h, want) {
			t.Errorf("help does not say %q", want)
		}
	}
}
