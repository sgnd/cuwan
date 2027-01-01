package hyperliquid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
)

func TestOpenPicksTheNetwork(t *testing.T) {
	for testnet, want := range map[bool][2]string{false: {mainnetInfo, mainnetExchange}, true: {testnetInfo, testnetExchange}} {
		x, err := Open(exchangex.Config{Testnet: testnet, Nonce: (&nonceBook{}).next})
		if err != nil {
			t.Fatal(err)
		}
		d := x.(*Driver)
		if d.infoURL != want[0] || d.exchURL != want[1] || d.client.Timeout != 15*time.Second {
			t.Errorf("testnet=%v: %s, %s, timeout %v", testnet, d.infoURL, d.exchURL, d.client.Timeout)
		}
	}
}

// A nonce follows the last one sent up to one day past the clock, that
// millisecond included. Past it, it follows the clock again.
func TestNonceLimitIsOneDayAhead(t *testing.T) {
	const day = uint64(24 * 60 * 60 * 1000)
	_, d := newVenue(t)
	sg, err := d.wallet()
	if err != nil {
		t.Fatal(err)
	}
	var clock uint64
	d.cfg.Nonce = func(_ string, now uint64) (uint64, error) { clock = now; return 0, errors.New("fake: not saved") }
	for name, c := range map[string]struct {
		last   uint64 // the last nonce sent, past the clock
		follow bool
	}{"at the limit": {day - 1, true}, "one past it": {day, false}} {
		for try := 0; ; try++ { // the driver must read the same millisecond as this test
			at := uint64(time.Now().UnixMilli())
			d.sent = at + c.last
			n, err := d.nonce(sg, true)
			if err != nil {
				t.Fatal(err)
			}
			if clock != at && try < 10000 {
				continue
			}
			want := at
			if c.follow {
				want = at + c.last + 1
			}
			if n != want {
				t.Errorf("%s: nonce %d, want %d", name, n, want)
			}
			break
		}
	}
}

func TestLongAnswersAreCut(t *testing.T) {
	at, over := strings.Repeat("a", 200), strings.Repeat("a", 201)
	if got := truncate([]byte(at)); got != at {
		t.Errorf("200 characters: %q", got)
	}
	if got := truncate([]byte(over)); got != at+"…" {
		t.Errorf("201 characters: %q", got)
	}
	for body, want := range map[string]string{at: at, over: at + "…"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(300) // any status from 300 up is an error
			_, _ = w.Write([]byte(body))
		}))
		d := &Driver{infoURL: srv.URL, client: srv.Client()}
		_, err := d.Ticker(context.Background(), "BTC")
		srv.Close()
		if err == nil || err.Error() != "hyperliquid: 300 Multiple Choices: "+want {
			t.Errorf("%d characters: %v", len(body), err)
		}
	}
}

func TestMarkPriceEdges(t *testing.T) {
	answer := func(prices ...string) []any {
		ctxs := []map[string]any{}
		for _, p := range prices {
			ctxs = append(ctxs, map[string]any{"markPx": p})
		}
		return []any{map[string]any{"universe": []map[string]any{{"name": "BTC"}, {"name": "ETH"}}}, ctxs}
	}
	for name, c := range map[string]struct {
		prices []string
		want   float64 // 0: an error
	}{
		"a price": {[]string{"1", "7"}, 7}, "zero": {[]string{"1", "0"}, 0}, "not a number": {[]string{"1", "NaN"}, 0},
		"no price for the coin": {[]string{"1"}, 0},
	} {
		d, _ := info(t, map[string]any{"metaAndAssetCtxs": answer(c.prices...)})
		if px, err := d.MarkPrice(context.Background(), "ETH"); px != c.want || (err == nil) != (c.want > 0) {
			t.Errorf("%s: %g, %v; want %g", name, px, err, c.want)
		}
	}
}

// failing is a driver whose venue answers every read with an error.
func failing(t *testing.T) *Driver {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	t.Cleanup(srv.Close)
	return &Driver{cfg: exchangex.Config{APIKey: "0xabc"}, infoURL: srv.URL, client: srv.Client()}
}

func TestAccountReads(t *testing.T) {
	ctx := context.Background()
	position := func(coin, size string, liq any) map[string]any {
		return map[string]any{"position": map[string]any{"coin": coin, "szi": size, "entryPx": "10", "leverage": map[string]any{"value": 5}, "liquidationPx": liq, "unrealizedPnl": "1"}}
	}
	d, seen := info(t, map[string]any{
		"clearinghouseState": map[string]any{
			"marginSummary": map[string]any{"accountValue": "5"}, "withdrawable": "2",
			"assetPositions": []any{position("A", "0", nil), position("B", "2", "8"), position("C", "-3", nil)},
		},
		"openOrders": []any{
			map[string]any{"coin": "B", "side": "B", "limitPx": "9", "sz": "1", "oid": 7, "cloid": "0x1"},
			map[string]any{"coin": "C", "side": "A", "limitPx": "11", "sz": "2", "oid": 8, "cloid": "0x2"},
		},
	})
	if got, err := d.Balances(ctx); err != nil || !reflect.DeepEqual(got, []exchangex.Balance{{Asset: "USDC", Free: 2, Locked: 3}}) {
		t.Errorf("balances %+v, %v", got, err)
	}
	held := []exchangex.Position{
		{Symbol: "B", Side: "buy", Size: 2, EntryPrice: 10, Leverage: 5, LiquidationPrice: 8, UnrealizedPNL: 1},
		{Symbol: "C", Side: "sell", Size: 3, EntryPrice: 10, Leverage: 5, UnrealizedPNL: 1},
	}
	if got, err := d.Positions(ctx); err != nil || !reflect.DeepEqual(got, held) {
		t.Errorf("positions %+v, %v; want %+v", got, err, held)
	}
	b := exchangex.Order{ID: "7", ClientOID: "0x1", Symbol: "B", Side: "buy", Price: 9, Qty: 1, Status: "open"}
	c := exchangex.Order{ID: "8", ClientOID: "0x2", Symbol: "C", Side: "sell", Price: 11, Qty: 2, Status: "open"}
	for symbol, want := range map[string][]exchangex.Order{"": {b, c}, "B": {b}, "C": {c}} {
		if got, err := d.OpenOrders(ctx, symbol); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("open orders of %q: %+v, %v; want %+v", symbol, got, err, want)
		}
	}
	for _, body := range *seen {
		if body["user"] != "0xabc" {
			t.Errorf("asked %v", body)
		}
	}

	// Without an address there is nothing to ask, and a failed read is no
	// empty account.
	asked := len(*seen)
	d.cfg.APIKey = ""
	if _, err := d.Balances(ctx); err == nil {
		t.Error("balances without an address passed")
	}
	if got, err := d.Positions(ctx); got != nil || err != nil {
		t.Errorf("positions without an address: %+v, %v", got, err)
	}
	if got, err := d.OpenOrders(ctx, ""); got != nil || err != nil {
		t.Errorf("open orders without an address: %+v, %v", got, err)
	}
	if len(*seen) != asked {
		t.Error("asked the venue without an address")
	}
	d = failing(t)
	if _, err := d.Balances(ctx); err == nil {
		t.Error("a failed read of the balances passed")
	}
	if _, err := d.Positions(ctx); err == nil {
		t.Error("a failed read of the positions passed")
	}
	if _, err := d.OpenOrders(ctx, ""); err == nil {
		t.Error("a failed read of the open orders passed")
	}
}

// An order that filled to within the rounding of a size is filled.
func TestPlaceOrderFilledWithinRounding(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses(map[string]any{"filled": map[string]any{"oid": 5, "totalSz": "0.5"}})
	size, step := 0.5, 1e-12
	for qty, want := range map[float64]string{size + step: "filled", 0.6: "open"} {
		o, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: qty})
		if err != nil || o.Status != want {
			t.Errorf("0.5 of %.13f: %+v, %v; want %s", qty, o, err, want)
		}
	}
}

func TestLeverageIsAWholeNumberFromOne(t *testing.T) {
	for lev, ok := range map[float64]bool{1: true, 5: true, 0: false, 0.5: false, 1.5: false} {
		v, d := newVenue(t)
		if err := d.SetLeverage(context.Background(), "BTC", lev); (err == nil) != ok || len(v.bodies) != map[bool]int{true: 1}[ok] {
			t.Errorf("%g: %v, %d requests", lev, err, len(v.bodies))
		}
	}
}
