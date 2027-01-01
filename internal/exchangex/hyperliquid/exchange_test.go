package hyperliquid

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"

	"github.com/sgnd/cuwan/internal/exchangex"
	"github.com/sgnd/cuwan/internal/live"
	"github.com/sgnd/cuwan/internal/store"
)

// testKey is a throwaway key for tests, not a real wallet.
var testKey = "0x" + strings.Repeat("11", 32)

const account = "0x000000000000000000000000000000000000abcd"

// venue is a fake Hyperliquid that records every /exchange request.
type venue struct {
	role   any
	reply  func(action map[string]any) any
	bodies []map[string]any
	raw    []string
	status map[string]string // oid -> the order's status, as /info orderStatus answers it
}

func newVenue(t *testing.T) (*venue, *Driver) {
	t.Helper()
	v := &venue{reply: func(map[string]any) any { return nil }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		_ = dec.Decode(&body)
		if r.URL.Path == "/info" {
			switch body["type"] {
			case "meta":
				_ = json.NewEncoder(w).Encode(map[string]any{"universe": []map[string]any{{"name": "BTC", "szDecimals": 5}, {"name": "ETH", "szDecimals": 4}}})
			case "userRole":
				_ = json.NewEncoder(w).Encode(v.role)
			case "orderStatus":
				oid := fmt.Sprint(body["oid"])
				st, ok := v.status[oid]
				if !ok {
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "unknownOid"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "order", "order": map[string]any{
					"order":  map[string]any{"coin": "BTC", "side": "B", "limitPx": "90", "sz": "0.01", "origSz": "0.01", "oid": body["oid"]},
					"status": st,
				}})
			}
			return
		}
		v.bodies = append(v.bodies, body)
		action := body["action"].(map[string]any)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "response": map[string]any{"type": action["type"], "data": v.reply(action)}})
	}))
	t.Cleanup(srv.Close)
	d := &Driver{
		cfg:     exchangex.Config{APIKey: account, APISecret: testKey, Testnet: true, Nonce: (&nonceBook{}).next},
		infoURL: srv.URL + "/info", exchURL: srv.URL + "/exchange", client: srv.Client(),
	}
	return v, d
}

func statuses(s ...any) func(map[string]any) any {
	return func(map[string]any) any { return map[string]any{"statuses": s} }
}

// The signature recovers to the signer's address, as the server checks.
func TestSignatureRecoversSigner(t *testing.T) {
	sg, _ := newSigner(testKey)
	action := omap{{"type", "cancel"}, {"cancels", []any{omap{{"a", 1}, {"o", int64(42)}}}}}
	sig, err := sg.signL1(action, 7, false)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := actionHash(action, 7)
	compact := make([]byte, 65)
	compact[0] = byte(sig.V)
	r, _ := new(big.Int).SetString(sig.R[2:], 16)
	s, _ := new(big.Int).SetString(sig.S[2:], 16)
	r.FillBytes(compact[1:33])
	s.FillBytes(compact[33:])
	pub, _, err := ecdsa.RecoverCompact(compact, agentDigest(h, false))
	if err != nil {
		t.Fatal(err)
	}
	if got := "0x" + hex.EncodeToString(keccak(pub.SerializeUncompressed()[1:])[12:]); got != sg.addr {
		t.Fatalf("recovered %s, signer %s", got, sg.addr)
	}
	// A testnet signature must not verify as mainnet.
	if pub2, _, _ := ecdsa.RecoverCompact(compact, agentDigest(h, true)); pub2 != nil && pub2.IsEqual(pub) {
		t.Fatal("testnet signature also valid on mainnet")
	}
}

func TestPlaceOrderWire(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses(map[string]any{"resting": map[string]any{"oid": 77}})
	o, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "ETH", Side: "sell", Price: 1670.1, Qty: 0.0147, ClientOID: "cwX", ReduceOnly: true, IOC: true})
	if err != nil || o.ID != "77" || o.Status != "open" {
		t.Fatalf("%+v %v", o, err)
	}
	b := v.bodies[0]
	w := b["action"].(map[string]any)["orders"].([]any)[0].(map[string]any)
	if w["a"] != json.Number("1") || w["b"] != false || w["p"] != "1670.1" || w["s"] != "0.0147" || w["r"] != true || w["c"] != Cloid("cwX") {
		t.Fatalf("wire %v", w)
	}
	if tif := w["t"].(map[string]any)["limit"].(map[string]any)["tif"]; tif != "Ioc" {
		t.Fatalf("tif %v", tif)
	}
	if b["vaultAddress"] != nil || b["signature"] == nil {
		t.Fatalf("body %v", b)
	}
}

func TestPlaceOrderFilledAndRejected(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses(map[string]any{"filled": map[string]any{"oid": 5, "totalSz": "0.5"}})
	o, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5})
	if err != nil || o.Status != "filled" || o.Filled != 0.5 {
		t.Fatalf("%+v %v", o, err)
	}
	v.reply = statuses(map[string]any{"error": "Order must have minimum value of $10."})
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5}); !errors.Is(err, exchangex.ErrRefused) || !strings.Contains(err.Error(), "minimum value") {
		t.Fatalf("err %v", err)
	}
	v.reply = statuses(map[string]any{"error": "Duplicate cloid."})
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5}); err == nil || errors.Is(err, exchangex.ErrRefused) {
		t.Fatalf("an order the venue may have already: err %v", err)
	}
}

func TestCancelPathsAndNotFound(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("success")
	if err := d.CancelOrder(context.Background(), "BTC", "9", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.CancelOrder(context.Background(), "BTC", "", "cwY"); err != nil {
		t.Fatal(err)
	}
	if v.bodies[0]["action"].(map[string]any)["type"] != "cancel" || v.bodies[1]["action"].(map[string]any)["type"] != "cancelByCloid" {
		t.Fatalf("types %v %v", v.bodies[0]["action"], v.bodies[1]["action"])
	}
	v.reply = statuses(map[string]any{"error": "Order was never placed, already canceled, or filled."})
	if err := d.CancelOrder(context.Background(), "BTC", "9", ""); !errors.Is(err, exchangex.ErrOrderNotFound) {
		t.Fatalf("err %v", err)
	}
}

func TestNoncesIncrease(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("success")
	for i := 0; i < 3; i++ {
		_ = d.CancelOrder(context.Background(), "BTC", "1", "")
	}
	var last int64
	for _, b := range v.bodies {
		n, _ := b["nonce"].(json.Number).Int64()
		if n <= last {
			t.Fatalf("nonce %d after %d", n, last)
		}
		last = n
	}
}

func TestSetLeverage(t *testing.T) {
	v, d := newVenue(t)
	if err := d.SetLeverage(context.Background(), "ETH", 20); err != nil {
		t.Fatal(err)
	}
	a := v.bodies[0]["action"].(map[string]any)
	if a["type"] != "updateLeverage" || a["asset"] != json.Number("1") || a["leverage"] != json.Number("20") || a["isCross"] != true {
		t.Fatalf("%v", a)
	}
}

// Live use needs proof the key is an API wallet of the configured account.
func TestPermissionsProveAPIWallet(t *testing.T) {
	sg, _ := newSigner(testKey)
	v, d := newVenue(t)

	v.role = map[string]any{"role": "agent", "data": map[string]any{"user": strings.ToUpper(account[:2]) + account[2:]}}
	p, err := d.Permissions(context.Background())
	if err != nil || p.CanWithdraw || !p.CanTrade {
		t.Fatalf("api wallet: %+v %v", p, err)
	}
	v.role = map[string]any{"role": "agent", "data": map[string]any{"user": "0x0000000000000000000000000000000000000001"}}
	if _, err := d.Permissions(context.Background()); err == nil {
		t.Fatal("api wallet of another account accepted")
	}
	v.role = map[string]any{"role": "user"}
	if _, err := d.Permissions(context.Background()); err == nil {
		t.Fatal("main wallet key accepted as api wallet")
	}
	v.role = map[string]any{"role": "missing"}
	if _, err := d.Permissions(context.Background()); err == nil {
		t.Fatal("unknown key accepted")
	}
	d.cfg.APIKey = sg.addr // the secret is the account's own key
	if p, err := d.Permissions(context.Background()); err != nil || !p.CanWithdraw {
		t.Fatalf("account key: %+v %v", p, err)
	}
}

func TestBadSecretRefused(t *testing.T) {
	_, d := newVenue(t)
	d.cfg.APISecret = "not-a-key"
	if _, err := d.Permissions(context.Background()); err == nil {
		t.Fatal("bad secret accepted")
	}
}

// Review #12, 3: a partial fill is not "filled".
func TestPartialFillStaysOpen(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses(map[string]any{"filled": map[string]any{"oid": 5, "totalSz": "0.2"}})
	o, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5, IOC: true})
	if err != nil || o.Status != "open" || o.Filled != 0.2 {
		t.Fatalf("%+v %v", o, err)
	}
}

func TestOddResponsesFail(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("waitingForFill")
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5}); err == nil {
		t.Fatal("bare string status accepted as an order")
	}
	v.reply = func(map[string]any) any { return nil }
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 1, Qty: 0.5}); err == nil {
		t.Fatal("missing data accepted")
	}
}

func TestBadInputsRefused(t *testing.T) {
	for _, x := range []float64{math.NaN(), math.Inf(1)} {
		if _, err := floatToWire(x); err == nil {
			t.Errorf("%v accepted", x)
		}
	}
	for _, c := range [][2]float64{{0, 1}, {1, 0}, {-1, 1}, {1, -1}} {
		if _, err := orderWire(0, true, c[0], c[1], false, "Gtc", ""); err == nil {
			t.Errorf("price %v size %v accepted", c[0], c[1])
		}
	}
	_, d := newVenue(t)
	if err := d.SetLeverage(context.Background(), "BTC", 2.5); err == nil {
		t.Error("fractional leverage accepted")
	}
	// Zero, and the group order n itself, are not valid keys.
	for _, k := range []string{"0x" + strings.Repeat("00", 32), "0xfffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141"} {
		if _, err := newSigner(k); err == nil {
			t.Errorf("key %s accepted", k)
		}
	}
}

// nonceBook is a stand-in for the saved nonces: it keeps the highest per key
// and notes the order of the calls.
type nonceBook struct {
	mu   sync.Mutex
	last map[string]uint64
	keys []string
	log  func(n uint64)
	fail error
}

func (b *nonceBook) next(key string, now uint64) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail != nil {
		return 0, b.fail
	}
	if b.last == nil {
		b.last = map[string]uint64{}
	}
	n := max(now, b.last[key]+1)
	b.last[key] = n
	b.keys = append(b.keys, key)
	if b.log != nil {
		b.log(n)
	}
	return n, nil
}

func sentNonces(v *venue) []uint64 {
	var out []uint64
	for _, b := range v.bodies {
		n, _ := b["nonce"].(json.Number).Int64()
		out = append(out, uint64(n))
	}
	return out
}

// The nonce is saved before the request goes out, never after.
func TestNonceSavedBeforeUse(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("success")
	var sentWhenSaved []int
	book := &nonceBook{}
	book.log = func(uint64) { sentWhenSaved = append(sentWhenSaved, len(v.bodies)) }
	d.cfg.Nonce = book.next
	for i := 0; i < 3; i++ {
		if err := d.CancelOrder(context.Background(), "BTC", "1", ""); err != nil {
			t.Fatal(err)
		}
	}
	for i, got := range sentWhenSaved {
		if got != i {
			t.Fatalf("save %d ran with %d requests already sent, want %d", i, got, i)
		}
	}
	sent := sentNonces(v)
	sg, _ := newSigner(testKey)
	if got, want := sent[len(sent)-1], book.last["hyperliquid-testnet-"+sg.addr]; got != want {
		t.Fatalf("last request used %d, saved %d", got, want)
	}
}

// If the nonce cannot be saved, no order and no leverage change is signed
// or sent.
func TestNonceSaveFailureSendsNothing(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses(map[string]any{"resting": map[string]any{"oid": 77}})
	d.cfg.Nonce = (&nonceBook{fail: errors.New("disk full")}).next
	_, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 90, Qty: 0.5})
	if err == nil || !strings.Contains(err.Error(), "disk full") || len(v.bodies) != 0 {
		t.Fatalf("order: err %v, %d requests sent", err, len(v.bodies))
	}
	err = d.SetLeverage(context.Background(), "BTC", 5)
	if err == nil || !strings.Contains(err.Error(), "disk full") || len(v.bodies) != 0 {
		t.Fatalf("leverage: err %v, %d requests sent", err, len(v.bodies))
	}
}

// A cancel goes out even when its nonce cannot be saved, so a halt can
// still cancel a bot's orders when the cuwan folder cannot be written. Each
// such cancel gets a nonce above every one this driver sent.
func TestCancelGoesOutWhenItsNonceCannotBeSaved(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("success")
	book := &nonceBook{}
	saved := 0
	d.cfg.Nonce = func(key string, now uint64) (uint64, error) {
		if saved++; saved > 1 {
			return 0, errors.New("disk full")
		}
		return book.next(key, now+60_000) // a saved nonce a minute ahead of the clock
	}
	for i := 0; i < 3; i++ {
		if err := d.CancelOrder(context.Background(), "BTC", "1", ""); err != nil {
			t.Fatalf("cancel %d: %v", i, err)
		}
	}
	sent := sentNonces(v)
	if len(sent) != 3 {
		t.Fatalf("%d cancels sent, want 3", len(sent))
	}
	for i := 1; i < len(sent); i++ {
		if sent[i] <= sent[i-1] {
			t.Fatalf("nonce %d after %d: %v", sent[i], sent[i-1], sent)
		}
	}
}

// After a cancel went out with a nonce that could not be saved, the saved
// count is behind it. The next request, saved again, still gets a nonce
// above every one this driver sent, so it never repeats the unsaved one.
func TestNonceAfterAnUnsavedOneIsAboveIt(t *testing.T) {
	v, d := newVenue(t)
	v.reply = func(action map[string]any) any {
		if action["type"] == "order" {
			return map[string]any{"statuses": []any{map[string]any{"resting": map[string]any{"oid": 77}}}}
		}
		return map[string]any{"statuses": []any{"success"}}
	}
	book := &nonceBook{}
	calls := 0
	d.cfg.Nonce = func(key string, now uint64) (uint64, error) {
		switch calls++; calls {
		case 1:
			return book.next(key, now+60_000) // saved a minute ahead of the clock
		case 2:
			return 0, errors.New("disk full")
		}
		return book.next(key, now)
	}
	if err := d.CancelOrder(context.Background(), "BTC", "1", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.CancelOrder(context.Background(), "BTC", "2", ""); err != nil {
		t.Fatalf("cancel with an unsaved nonce: %v", err)
	}
	if _, err := d.PlaceOrder(context.Background(), exchangex.PlaceReq{Symbol: "BTC", Side: "buy", Price: 90, Qty: 0.5}); err != nil {
		t.Fatal(err)
	}
	sent := sentNonces(v)
	if len(sent) != 3 {
		t.Fatalf("%d requests sent, want 3", len(sent))
	}
	for i := 1; i < len(sent); i++ {
		for _, before := range sent[:i] {
			if sent[i] <= before {
				t.Fatalf("request %d used nonce %d, not above %d sent before it: %v", i+1, sent[i], before, sent)
			}
		}
	}
	sg, _ := newSigner(testKey)
	if saved := book.last["hyperliquid-testnet-"+sg.addr]; saved != sent[2] {
		t.Fatalf("the last request used %d, the saved count is %d", sent[2], saved)
	}
}

// Requests of one driver from several goroutines never share a nonce, also
// when the saved count hands back a nonce this driver already sent (here it
// hands back what it is asked for, so the driver must raise it). Run it
// with -race: the highest nonce sent is shared state.
func TestNonceFromSeveralGoroutinesIsUnique(t *testing.T) {
	_, d := newVenue(t)
	d.cfg.Nonce = func(_ string, now uint64) (uint64, error) { return now, nil }
	sg, err := d.wallet()
	if err != nil {
		t.Fatal(err)
	}
	const workers, each = 8, 200
	got := make([][]uint64, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range each {
				n, err := d.nonce(sg, false)
				if err != nil {
					t.Error(err)
					return
				}
				got[w] = append(got[w], n)
			}
		}()
	}
	wg.Wait()
	seen := map[uint64]bool{}
	for w, ns := range got {
		for i, n := range ns {
			if seen[n] {
				t.Fatalf("nonce %d handed out twice", n)
			}
			seen[n] = true
			if i > 0 && n <= ns[i-1] {
				t.Fatalf("goroutine %d got %d after %d", w, n, ns[i-1])
			}
		}
	}
	if len(seen) != workers*each {
		t.Fatalf("%d nonces, want %d", len(seen), workers*each)
	}
}

// A nonce taken while the clock was more than a day fast is outside the
// venue's window once the clock is right again. The driver does not keep
// later nonces above it: they follow the clock again, saved or not.
func TestNonceFollowsTheClockAfterAFarAheadOne(t *testing.T) {
	_, d := newVenue(t)
	sg, err := d.wallet()
	if err != nil {
		t.Fatal(err)
	}
	const day = 24 * 3600 * 1000
	fast, full := true, false
	d.cfg.Nonce = func(_ string, now uint64) (uint64, error) {
		switch {
		case fast:
			return now + 2*day, nil // taken with a clock two days fast
		case full:
			return 0, errors.New("disk full")
		}
		return now, nil // the store's answer: a saved nonce that far ahead gives way to the clock
	}
	if _, err := d.nonce(sg, false); err != nil {
		t.Fatal(err)
	}
	fast = false
	for _, cancel := range []bool{false, true} {
		full = cancel // a cancel goes out also when its nonce cannot be saved
		before := uint64(time.Now().UnixMilli())
		n, err := d.nonce(sg, cancel)
		if err != nil {
			t.Fatal(err)
		}
		if n > before+day {
			t.Fatalf("cancel %v: nonce %d is more than a day past the clock %d", cancel, n, before)
		}
	}
}

// The store and the driver each keep the limit of how far past the clock a
// nonce may be. They are one rule of the venue: a store with a higher limit
// hands out nonces the driver takes for a wrong clock, and one with a lower
// limit goes back to nonces the driver has passed.
func TestTheStoreKeepsTheDriversNonceLimit(t *testing.T) {
	st, err := store.Open(t.TempDir(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	const now = uint64(1_800_000_000_000)
	for _, c := range []struct {
		key         string
		saved, want uint64
	}{
		{"the next nonce is at the limit", now + nonceAhead - 1, now + nonceAhead},
		{"the next nonce is past the limit", now + nonceAhead, now},
	} {
		if n, err := st.NextNonce(c.key, c.saved); err != nil || n != c.saved {
			t.Fatalf("%s: saved %d (%v), want %d", c.key, n, err, c.saved)
		}
		if n, err := st.NextNonce(c.key, now); err != nil || n != c.want {
			t.Errorf("%s: the store gives %d (%v), want %d", c.key, n, err, c.want)
		}
	}
}

// A halt on Hyperliquid with a cuwan folder that cannot be written after
// its first save: live.CancelAll, through this driver, still cancels every
// order of the bot, and says the cancels were not recorded.
func TestCancelAllWithAFolderThatCannotBeWritten(t *testing.T) {
	v, d := newVenue(t)
	v.reply = statuses("success")
	rt := &store.Runtime{Bot: "g", Status: "running"}
	v.status = map[string]string{}
	for i := 1; i <= 5; i++ {
		oid := fmt.Sprint(i)
		rt.Orders = append(rt.Orders, store.Order{ClientOID: "cw" + oid, ExchangeID: oid, Side: "buy", Price: 90, Qty: 0.01, Status: "open"})
		v.status[oid] = "open"
	}
	v.reply = func(action map[string]any) any {
		for _, c := range action["cancels"].([]any) {
			v.status[c.(map[string]any)["o"].(json.Number).String()] = "canceled"
		}
		return map[string]any{"statuses": []any{"success"}}
	}
	readOnly := errors.New("the cuwan folder is read-only")
	writes := 0
	write := func() error { // one store: nonces and the runtime fail alike
		if writes++; writes > 1 {
			return readOnly
		}
		return nil
	}
	book := &nonceBook{}
	d.cfg.Nonce = func(key string, now uint64) (uint64, error) {
		if err := write(); err != nil {
			return 0, err
		}
		return book.next(key, now)
	}
	err := live.CancelAll(context.Background(), &store.Bot{Name: "g", Symbol: "BTC"}, d, rt, write)
	if err == nil || !errors.Is(err, readOnly) {
		t.Fatalf("error %v, want the save failure", err)
	}
	if len(v.bodies) != 5 {
		t.Fatalf("%d cancels sent, want 5", len(v.bodies))
	}
	for _, o := range rt.Orders {
		if o.Status != "canceled" || v.status[o.ExchangeID] != "canceled" {
			t.Errorf("%s: runtime %s, venue %s", o.ClientOID, o.Status, v.status[o.ExchangeID])
		}
	}
}

// Two drivers of one signer that share the saved nonces never repeat one,
// even when the second one's clock is behind.
func TestTwoDriversNeverReuseANonce(t *testing.T) {
	v, d1 := newVenue(t)
	v.reply = statuses("success")
	book := &nonceBook{}
	d1.cfg.Nonce = book.next
	d2 := &Driver{cfg: d1.cfg, infoURL: d1.infoURL, exchURL: d1.exchURL, client: d1.client}
	for i := 0; i < 4; i++ {
		_ = d1.CancelOrder(context.Background(), "BTC", "1", "")
		_ = d2.CancelOrder(context.Background(), "BTC", "1", "")
	}
	seen := map[uint64]bool{}
	for _, n := range sentNonces(v) {
		if seen[n] {
			t.Fatalf("nonce %d sent twice: %v", n, sentNonces(v))
		}
		seen[n] = true
	}
	if len(seen) != 8 {
		t.Fatalf("%d requests, want 8", len(seen))
	}
}

// One count per signer address and network.
func TestNonceKeyNamesSignerAndNetwork(t *testing.T) {
	sg, _ := newSigner(testKey)
	for _, testnet := range []bool{true, false} {
		v, d := newVenue(t)
		v.reply = statuses("success")
		d.cfg.Testnet = testnet
		book := &nonceBook{}
		d.cfg.Nonce = book.next
		_ = d.CancelOrder(context.Background(), "BTC", "1", "")
		net := "mainnet"
		if testnet {
			net = "testnet"
		}
		if want := "hyperliquid-" + net + "-" + sg.addr; len(book.keys) != 1 || book.keys[0] != want {
			t.Fatalf("key %v, want %s", book.keys, want)
		}
	}
}

// A driver built for real use must have somewhere to save nonces.
func TestOpenNeedsANonceStore(t *testing.T) {
	_, err := Open(exchangex.Config{APIKey: account, APISecret: testKey, Testnet: true})
	if err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("err %v", err)
	}
	if _, err := Open(exchangex.Config{APIKey: account, APISecret: testKey, Testnet: true, Nonce: (&nonceBook{}).next}); err != nil {
		t.Fatal(err)
	}
}
