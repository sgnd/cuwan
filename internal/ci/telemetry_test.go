package ci

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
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

var urlRef = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'\x60<>]+`)

// hostsIn returns the host of every URL in s, read the way Go's net/url
// reads it, so "https://api.binance.com@other.host/" yields other.host.
func hostsIn(s string) []string {
	var out []string
	for _, ref := range urlRef.FindAllString(s, -1) {
		u, err := url.Parse(ref)
		if err != nil || u.Hostname() == "" {
			out = append(out, "unparsable:"+ref)
			continue
		}
		out = append(out, strings.ToLower(u.Hostname()))
	}
	return out
}

// codeHosts returns every host named in a URL inside a string literal of the
// non-test Go code under cmd, internal and skills (skills is built into the
// binary). Comments are not read: go/scanner hands back literals only.
func codeHosts(t *testing.T) map[string][]string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..")
	hosts := map[string][]string{}
	for _, dir := range []string{"cmd", "internal", "skills"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			fset := token.NewFileSet()
			var sc scanner.Scanner
			sc.Init(fset.AddFile(path, -1, len(src)), src, nil, 0)
			for {
				_, tok, lit := sc.Scan()
				if tok == token.EOF {
					break
				}
				if tok != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit)
				if err != nil {
					v = lit
				}
				for _, h := range hostsIn(v) {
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

// The CLI talks only to the exchanges a person adds: no URL written in its Go
// code names another host (docs/plan.md, "No telemetry").
func TestTheCLINamesOnlyExchangeHosts(t *testing.T) {
	hosts := codeHosts(t)
	for h := range exchangeHosts {
		if len(hosts[h]) == 0 {
			t.Errorf("the scan did not find %s, which the code uses; the scan is broken", h)
		}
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

// The scan catches what it must: a cuwan or Efolusi host in a string, also
// behind a user-info part that names an exchange.
func TestTheHostScanCatchesAnOwnHost(t *testing.T) {
	for _, v := range []string{
		"https://api.cuwan.efolusi.com/v1/ping",
		"wss://relay.efolusi.com",
		"https://api.binance.com@api.efolusi.com/",
	} {
		hs := hostsIn(v)
		if len(hs) != 1 || exchangeHosts[hs[0]] {
			t.Errorf("the scan missed the host in %s: %v", v, hs)
		}
	}
}
