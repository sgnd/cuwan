package ci

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// exchangeHosts are the only hosts the CLI's code may name: the exchanges a
// person adds, live and testnet. Anything else, an Efolusi or cuwan host
// included, fails the test, so the promise "no telemetry" is checked on
// every change.
var exchangeHosts = map[string]bool{
	"api.binance.com":             true,
	"fapi.binance.com":            true,
	"testnet.binance.vision":      true,
	"testnet.binancefuture.com":   true,
	"api.hyperliquid.xyz":         true,
	"api.hyperliquid-testnet.xyz": true,
}

var urlHost = regexp.MustCompile(`(?i)\b(?:https?|wss?)://([a-z0-9.\-]+)`)

// codeHosts returns every host named in a URL in the non-test Go code under
// cmd and internal, with comment lines left out.
func codeHosts(t *testing.T) map[string][]string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..")
	hosts := map[string][]string{}
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				for _, m := range urlHost.FindAllStringSubmatch(line, -1) {
					h := strings.ToLower(m[1])
					hosts[h] = append(hosts[h], rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return hosts
}

// The CLI talks only to the exchanges a person adds: its code names no other
// host (docs/plan.md, "No telemetry").
func TestTheCLINamesOnlyExchangeHosts(t *testing.T) {
	hosts := codeHosts(t)
	if len(hosts) == 0 {
		t.Fatal("found no host at all; the scan is broken")
	}
	var bad []string
	for h, files := range hosts {
		if !exchangeHosts[h] {
			bad = append(bad, h+" in "+strings.Join(files, ", "))
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("the CLI names a host that is not an exchange:\n%s", strings.Join(bad, "\n"))
	}
}

// The scan catches what it must: a cuwan or Efolusi host in a string.
func TestTheHostScanCatchesAnOwnHost(t *testing.T) {
	for _, line := range []string{
		`u := "https://api.cuwan.efolusi.com/v1/ping"`,
		`dial("wss://relay.efolusi.com")`,
	} {
		m := urlHost.FindStringSubmatch(line)
		if m == nil || exchangeHosts[strings.ToLower(m[1])] {
			t.Errorf("the scan missed the host in %s", line)
		}
	}
}
