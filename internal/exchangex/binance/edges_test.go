package binance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
)

func TestOpenPicksTheHostOfTheMarket(t *testing.T) {
	for _, c := range []struct {
		market, opened string
		testnet        bool
		base           string
	}{
		{"", exchangex.MarketSpot, false, "https://api.binance.com"},
		{exchangex.MarketSpot, exchangex.MarketSpot, true, "https://testnet.binance.vision"},
		{exchangex.MarketUSDM, exchangex.MarketUSDM, false, "https://fapi.binance.com"},
		{exchangex.MarketUSDM, exchangex.MarketUSDM, true, "https://testnet.binancefuture.com"},
	} {
		x, err := Open(exchangex.Config{Market: c.market, Testnet: c.testnet})
		if err != nil {
			t.Fatal(err)
		}
		d := x.(*Driver)
		if d.market != c.opened || d.base != c.base || d.client.Timeout != 15*time.Second {
			t.Errorf("%q testnet=%v: market %q at %s, timeout %v", c.market, c.testnet, d.market, d.base, d.client.Timeout)
		}
	}
}

// answer is a driver whose venue gives every request this answer, apart from
// the time. asked holds the method, path and query of each request.
func answer(t *testing.T, market string, status int, body string) (d *Driver, asked *[]string) {
	t.Helper()
	asked = &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v3/time") || strings.HasSuffix(r.URL.Path, "/v1/time") {
			_, _ = fmt.Fprintf(w, `{"serverTime":%d}`, time.Now().UnixMilli())
			return
		}
		*asked = append(*asked, r.Method+" "+r.RequestURI)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return drv(srv, market, true), asked
}

// askedFor checks the one request a call made: its method and path, and the
// parameters that are not part of the signing.
func askedFor(t *testing.T, asked *[]string, methodAndPath string, want url.Values) {
	t.Helper()
	if len(*asked) != 1 {
		t.Fatalf("%d requests, want 1: %v", len(*asked), *asked)
	}
	path, query, _ := strings.Cut((*asked)[0], "?")
	got, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"timestamp", "recvWindow", "signature"} {
		got.Del(k)
	}
	if path != methodAndPath || !reflect.DeepEqual(got, want) {
		t.Errorf("asked %s %v, want %s %v", path, got, methodAndPath, want)
	}
}

// Each call goes to the path of its market.
func TestEachMarketHasItsOwnPaths(t *testing.T) {
	ctx, symbol := context.Background(), url.Values{"symbol": {"BTCUSDT"}}
	for market, api := range map[string]string{exchangex.MarketSpot: "/api/v3", exchangex.MarketUSDM: "/fapi/v1"} {
		d, asked := answer(t, market, 200, `{"price":"7"}`)
		if px, err := d.Ticker(ctx, "BTCUSDT"); err != nil || px.Price != 7 {
			t.Errorf("%s: %+v, %v", market, px, err)
		}
		askedFor(t, asked, "GET "+api+"/ticker/price", symbol)

		d, asked = answer(t, market, 200, `[]`)
		if _, err := d.OpenOrders(ctx, "BTCUSDT"); err != nil {
			t.Error(err)
		}
		askedFor(t, asked, "GET "+api+"/openOrders", symbol)

		d, asked = answer(t, market, 200, `[]`)
		if _, err := d.OpenOrders(ctx, ""); err != nil {
			t.Error(err)
		}
		askedFor(t, asked, "GET "+api+"/openOrders", url.Values{})

		for _, ids := range [][2]string{{"7", ""}, {"", "c"}, {"7", "c"}} {
			want := url.Values{"symbol": {"BTCUSDT"}}
			if ids[0] != "" {
				want.Set("orderId", ids[0])
			}
			if ids[1] != "" {
				want.Set("origClientOrderId", ids[1])
			}
			d, asked = answer(t, market, 200, `{}`)
			if err := d.CancelOrder(ctx, "BTCUSDT", ids[0], ids[1]); err != nil {
				t.Error(err)
			}
			askedFor(t, asked, "DELETE "+api+"/order", want)
		}

		d, asked = answer(t, market, 200, `{"orderId":7,"status":"NEW"}`)
		if o, err := d.PlaceOrder(ctx, exchangex.PlaceReq{Symbol: "BTCUSDT", Side: "sell", Price: 100.25, Qty: 0.123, ClientOID: "c"}); err != nil || o.ID != "7" {
			t.Errorf("%s: %+v, %v", market, o, err)
		}
		askedFor(t, asked, "POST "+api+"/order", url.Values{
			"symbol": {"BTCUSDT"}, "side": {"SELL"}, "type": {"LIMIT"}, "timeInForce": {"GTC"},
			"quantity": {"0.123"}, "price": {"100.25"}, "newClientOrderId": {"c"},
		})
	}
}

// Only futures have a leverage to set.
func TestSetLeverageByMarket(t *testing.T) {
	d, asked := answer(t, exchangex.MarketSpot, 200, `{}`)
	if err := d.SetLeverage(context.Background(), "BTCUSDT", 5); err != nil || len(*asked) != 0 {
		t.Errorf("spot: %v, asked %v", err, *asked)
	}
	d, asked = answer(t, exchangex.MarketUSDM, 200, `{}`)
	if err := d.SetLeverage(context.Background(), "BTCUSDT", 5); err != nil {
		t.Error(err)
	}
	askedFor(t, asked, "POST /fapi/v1/leverage", url.Values{"symbol": {"BTCUSDT"}, "leverage": {"5"}})
}

func TestMarkPriceMustBeAboveZero(t *testing.T) {
	for price, ok := range map[string]bool{"0.01": true, "0": false, "-1": false} {
		d, _ := answer(t, exchangex.MarketUSDM, 200, `{"markPrice":"`+price+`"}`)
		if px, err := d.MarkPrice(context.Background(), "BTCUSDT"); (err == nil) != ok {
			t.Errorf("mark %s: %g, %v", price, px, err)
		}
	}
}

// An asset is listed when any of it is there, also when all of it is locked.
func TestBalancesOfBothMarkets(t *testing.T) {
	d, _ := answer(t, exchangex.MarketSpot, 200, `{"balances":[
		{"asset":"A","free":"0","locked":"0"},{"asset":"B","free":"2","locked":"0"},{"asset":"C","free":"0","locked":"3"}]}`)
	got, err := d.Balances(context.Background())
	if want := []exchangex.Balance{{Asset: "B", Free: 2}, {Asset: "C", Locked: 3}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("spot: %+v, %v; want %+v", got, err, want)
	}
	d, _ = answer(t, exchangex.MarketUSDM, 200, `[
		{"asset":"A","balance":"0","availableBalance":"0"},{"asset":"B","balance":"5","availableBalance":"2"}]`)
	got, err = d.Balances(context.Background())
	if want := []exchangex.Balance{{Asset: "B", Free: 2, Locked: 3}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("futures: %+v, %v; want %+v", got, err, want)
	}
}

// A position has a side and a size above zero; an empty one is left out.
func TestPositionsHaveASideAndASize(t *testing.T) {
	d, _ := answer(t, exchangex.MarketUSDM, 200, `[
		{"symbol":"A","positionAmt":"0","entryPrice":"0","leverage":"5","liquidationPrice":"0","unRealizedProfit":"0","positionSide":"BOTH"},
		{"symbol":"B","positionAmt":"2","entryPrice":"10","leverage":"5","liquidationPrice":"8","unRealizedProfit":"1","positionSide":"BOTH"},
		{"symbol":"C","positionAmt":"-3","entryPrice":"10","leverage":"5","liquidationPrice":"12","unRealizedProfit":"-1","positionSide":"BOTH"}]`)
	got, err := d.Positions(context.Background())
	want := []exchangex.Position{
		{Symbol: "B", Side: "buy", Size: 2, EntryPrice: 10, Leverage: 5, LiquidationPrice: 8, UnrealizedPNL: 1},
		{Symbol: "C", Side: "sell", Size: 3, EntryPrice: 10, Leverage: 5, LiquidationPrice: 12, UnrealizedPNL: -1},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v; want %+v", got, err, want)
	}
}

func TestOpenOrdersReadsEveryField(t *testing.T) {
	d, _ := answer(t, exchangex.MarketSpot, 200, `[{"orderId":7,"clientOrderId":"c","symbol":"BTCUSDT","side":"SELL","price":"100","origQty":"2","executedQty":"0.5","status":"PARTIALLY_FILLED"}]`)
	got, err := d.OpenOrders(context.Background(), "BTCUSDT")
	want := []exchangex.Order{{ID: "7", ClientOID: "c", Symbol: "BTCUSDT", Side: "sell", Price: 100, Qty: 2, Filled: 0.5, Status: "open"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v; want %+v", got, err, want)
	}
	d, _ = answer(t, exchangex.MarketSpot, 500, `{}`)
	if _, err := d.OpenOrders(context.Background(), "BTCUSDT"); err == nil {
		t.Error("a failed read is no empty book")
	}
}

// A symbol whose price tick or size step is zero has no usable rules.
func TestRulesNeedATickAndAStep(t *testing.T) {
	for _, c := range []struct {
		tick, step string
		ok         bool
	}{{"0.01", "0.001", true}, {"0", "0.001", false}, {"0.01", "0", false}} {
		d, _ := answer(t, exchangex.MarketSpot, 200, `{"symbols":[{"symbol":"BTCUSDT","baseAsset":"BTC","filters":[
			{"filterType":"PRICE_FILTER","tickSize":"`+c.tick+`"},{"filterType":"LOT_SIZE","stepSize":"`+c.step+`","minQty":"0.001"}]}]}`)
		if r, err := d.Rules(context.Background(), "BTCUSDT"); (err == nil) != c.ok {
			t.Errorf("tick %s, step %s: %+v, %v", c.tick, c.step, r, err)
		}
	}
}

// Any status from 300 up is an error, on a public and on a signed request.
func TestAStatusOf300IsAnError(t *testing.T) {
	d, asked := answer(t, exchangex.MarketSpot, 300, `{"price":"7","balances":[]}`)
	if _, err := d.Ticker(context.Background(), "BTCUSDT"); err == nil {
		t.Error("public: passed")
	}
	if _, err := d.Balances(context.Background()); err == nil {
		t.Error("signed: passed")
	}
	if len(*asked) != 2 {
		t.Errorf("asked %v", *asked)
	}
}

// A server error leaves open what happened, whatever code stands in it: it
// is no refusal, and the request is not sent again.
func TestServerErrorIsNoRefusalAndIsNotSentAgain(t *testing.T) {
	for _, code := range []int{-1013, codeTimestamp} {
		d, asked := answer(t, exchangex.MarketSpot, 500, fmt.Sprintf(`{"code":%d,"msg":"x"}`, code))
		_, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTCUSDT", Side: "buy", Price: 1, Qty: 1, ClientOID: "c"})
		if err == nil || errors.Is(err, exchangex.ErrRefused) || len(*asked) != 1 {
			t.Errorf("code %d: error %v, sent %d times", code, err, len(*asked))
		}
	}
}

func TestRefusalCodes(t *testing.T) {
	for _, code := range []int{-1003, -1013, -1015, -1021, -1111, -2010, -2014, -2015, -2018, -2019, -2022, -4164} {
		if !refusal(code, "") {
			t.Errorf("%d is a refusal", code)
		}
		if refusal(-code, "") {
			t.Errorf("%d is no code of the venue", -code)
		}
	}
	for _, code := range []int{0, -1000, -1001, -1006, -1007, codeNoSuchOrder, codeUnknownOrder, -4116} {
		if refusal(code, "") {
			t.Errorf("%d leaves open whether the order exists", code)
		}
	}
}

func TestMissingOrderCodes(t *testing.T) {
	d, _ := answer(t, exchangex.MarketSpot, 400, `{"code":-2013,"msg":"Order does not exist."}`)
	if _, err := d.OrderStatus(context.Background(), "BTCUSDT", "7", ""); !errors.Is(err, exchangex.ErrOrderNotFound) {
		t.Errorf("status: %v", err)
	}
	d, _ = answer(t, exchangex.MarketSpot, 400, `{"code":-2011,"msg":"Unknown order sent."}`)
	if err := d.CancelOrder(context.Background(), "BTCUSDT", "7", ""); !errors.Is(err, exchangex.ErrOrderNotFound) {
		t.Errorf("cancel: %v", err)
	}
}

// The venue's time is taken as read during the round trip, never after it,
// and an answer without a time is an error. A public request without
// parameters has no question mark.
func TestClockOffset(t *testing.T) {
	const venue = 1_800_000_000_000
	var uri string
	body := fmt.Sprintf(`{"serverTime":%d}`, int64(venue))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uri = r.RequestURI
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	d := drv(srv, exchangex.MarketSpot, true)
	before := time.Now()
	off, err := d.ClockOffset(context.Background())
	after := time.Now()
	if err != nil || off > time.UnixMilli(venue).Sub(before) || off < time.UnixMilli(venue).Sub(after) {
		t.Errorf("offset %v, %v; want one for a time between the request and its answer", off, err)
	}
	if uri != "/api/v3/time" {
		t.Errorf("asked %q", uri)
	}
	body = `{"serverTime":0}`
	if off, err := d.ClockOffset(context.Background()); err == nil {
		t.Errorf("no time: offset %v", off)
	}
}

func TestTruncate(t *testing.T) {
	at, over := strings.Repeat("a", 200), strings.Repeat("a", 201)
	if got := truncate([]byte(at)); got != at {
		t.Errorf("200 characters: %q", got)
	}
	if got := truncate([]byte(over)); got != at+"…" {
		t.Errorf("201 characters: %q", got)
	}
}
