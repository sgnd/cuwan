package binance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/cuwan/internal/exchangex"
)

// clockVenue is a fake Binance whose clock is this computer's plus skew. It
// answers /api/v3/time and /fapi/v1/time, and refuses a signed request
// whose timestamp is outside its window (5 s behind, 1 s ahead) with code
// -1021, as Binance does.
type clockVenue struct {
	mu     sync.Mutex
	skew   time.Duration // the venue's clock minus this computer's
	lie    bool          // /time answers this computer's clock, not the venue's
	stall  time.Duration // a new order waits this long before it answers
	times  int
	signed map[string]int // path -> signed requests seen
}

func (v *clockVenue) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		venueNow := time.Now().Add(v.skew)
		lie, stall := v.lie, v.stall
		v.mu.Unlock()
		if r.URL.Path == "/api/v3/time" || r.URL.Path == "/fapi/v1/time" {
			v.mu.Lock()
			v.times++
			v.mu.Unlock()
			answer := venueNow
			if lie {
				answer = time.Now()
			}
			_ = json.NewEncoder(w).Encode(map[string]int64{"serverTime": answer.UnixMilli()})
			return
		}
		v.mu.Lock()
		if v.signed == nil {
			v.signed = map[string]int{}
		}
		v.signed[r.URL.Path]++
		v.mu.Unlock()
		ts, err := strconv.ParseInt(r.URL.Query().Get("timestamp"), 10, 64)
		if d := time.UnixMilli(ts).Sub(venueNow); err != nil || d < -5*time.Second || d > time.Second {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":-1021,"msg":"Timestamp for this request is outside of the recvWindow."}`))
			return
		}
		if stall > 0 {
			select {
			case <-r.Context().Done():
			case <-time.After(stall):
			}
			return
		}
		switch r.URL.Path {
		case "/api/v3/account":
			_ = json.NewEncoder(w).Encode(map[string]any{"balances": []map[string]string{{"asset": "USDT", "free": "10", "locked": "0"}}})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (v *clockVenue) count(path string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.signed[path]
}

func clockDriver(srv *httptest.Server) *Driver {
	return &Driver{
		cfg:    exchangex.Config{APIKey: "k", APISecret: "s", Testnet: true},
		market: exchangex.MarketSpot, base: srv.URL, sapiBase: srv.URL, client: srv.Client(),
	}
}

// A computer whose clock is 10 s off the venue's still gets its requests
// in: the driver reads the venue's time when it starts and signs with it.
func TestSignedRequestWithAClockTenSecondsOff(t *testing.T) {
	for _, skew := range []time.Duration{10 * time.Second, -10 * time.Second} {
		v := &clockVenue{skew: skew}
		d := clockDriver(v.start(t))
		if _, err := d.Balances(context.Background()); err != nil {
			t.Fatalf("venue %v off: %v", skew, err)
		}
		if n := v.count("/api/v3/account"); n != 1 {
			t.Errorf("venue %v off: %d account requests, want 1", skew, n)
		}
		off, err := d.ClockOffset(context.Background())
		if err != nil || (off-skew).Abs() > time.Second {
			t.Errorf("venue %v off: offset %v, %v", skew, off, err)
		}
	}
}

// When the venue's clock moves after the driver started, a request it
// refuses with -1021 is sent once more, with the venue's time read again.
func TestTimestampRefusalReadsTheVenueTimeAndRetriesOnce(t *testing.T) {
	v := &clockVenue{}
	d := clockDriver(v.start(t))
	if _, err := d.Balances(context.Background()); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	v.skew = 10 * time.Second
	v.mu.Unlock()
	if _, err := d.Balances(context.Background()); err != nil {
		t.Fatalf("after the venue's clock moved: %v", err)
	}
	if n := v.count("/api/v3/account"); n != 3 {
		t.Errorf("%d account requests, want 3 (one, then one refused and its retry)", n)
	}
	if v.times != 2 {
		t.Errorf("the venue's time was read %d times, want 2", v.times)
	}
}

// A venue that keeps refusing gets the request twice, never more.
func TestTimestampRefusalIsRetriedOnlyOnce(t *testing.T) {
	v := &clockVenue{skew: 10 * time.Second, lie: true}
	d := clockDriver(v.start(t))
	if _, err := d.Balances(context.Background()); err == nil {
		t.Fatal("a request the venue keeps refusing passed")
	}
	if n := v.count("/api/v3/account"); n != 2 {
		t.Errorf("%d account requests, want 2", n)
	}
}

// A new order whose answer does not come (a timeout) is not sent again:
// its outcome is unknown, and the engine finds it by client order ID.
func TestOrderThatTimesOutIsNotSentAgain(t *testing.T) {
	v := &clockVenue{stall: 2 * time.Second}
	d := clockDriver(v.start(t))
	d.client.Timeout = 200 * time.Millisecond
	_, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTCUSDT", Side: "buy", Price: 1, Qty: 1, ClientOID: "c1"})
	if err == nil {
		t.Fatal("an order without an answer passed")
	}
	if n := v.count("/api/v3/order"); n != 1 {
		t.Errorf("the order was sent %d times, want 1", n)
	}
}

// A request the venue refuses for any other reason is not sent again.
func TestOtherRefusalIsNotSentAgain(t *testing.T) {
	var orders int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/time" {
			_ = json.NewEncoder(w).Encode(map[string]int64{"serverTime": time.Now().UnixMilli()})
			return
		}
		orders++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":-2010,"msg":"Account has insufficient balance for requested action."}`))
	}))
	t.Cleanup(srv.Close)
	d := clockDriver(srv)
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTCUSDT", Side: "buy", Price: 1, Qty: 1, ClientOID: "c1"}); err == nil {
		t.Fatal("a refused order passed")
	}
	if orders != 1 {
		t.Errorf("the order was sent %d times, want 1", orders)
	}
}

// Only an answer that leaves no doubt says that an order was not taken. A
// server error, a code the driver does not know, an answer that is not JSON
// and an order the venue already has stay unclear.
func TestPlaceOrderSaysWhenTheVenueRefused(t *testing.T) {
	for _, c := range []struct {
		status  int
		body    string
		refused bool
	}{
		{400, `{"code":-2010,"msg":"Account has insufficient balance for requested action."}`, true},
		{400, `{"code":-2010,"msg":"Duplicate order sent."}`, false},
		{400, `{"code":-1013,"msg":"Filter failure: NOTIONAL"}`, true},
		{429, `{"code":-1003,"msg":"Too many requests."}`, true},
		{401, `{"code":-2015,"msg":"Invalid API-key, IP, or permissions for action."}`, true},
		{400, `{"code":-1007,"msg":"Timeout waiting for response from backend server."}`, false},
		{400, `{"code":-9999,"msg":"new"}`, false},
		{503, `{"code":-1013,"msg":"Filter failure: NOTIONAL"}`, false},
		{403, `<html>`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/time" {
				_ = json.NewEncoder(w).Encode(map[string]int64{"serverTime": time.Now().UnixMilli()})
				return
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := clockDriver(srv).PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTCUSDT", Side: "buy", Price: 1, Qty: 1, ClientOID: "c1"})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), c.body) {
			t.Errorf("%d %s: error %v does not hold the answer", c.status, c.body, err)
		}
		if errors.Is(err, exchangex.ErrRefused) != c.refused {
			t.Errorf("%d %s: refused %v, want %v", c.status, c.body, !c.refused, c.refused)
		}
	}
}
