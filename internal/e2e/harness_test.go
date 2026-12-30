//go:build linux

package e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The key the stub exchange accepts; the secret part must never show in
// any output.
const (
	apiKey    = "e2ekey"
	apiSecret = "e2esecret"
)

// stubHosts are the only hosts the proxy lets through, all to the stub.
var stubHosts = map[string]bool{
	"testnet.binancefuture.com:443": true,
	"testnet.binance.vision:443":    true,
}

// world is one temp cuwan home, its key file, and the stub exchange.
type world struct {
	t       *testing.T
	bin     string
	home    string // HOME and the parent of CUWAN_HOME
	cuwan   string // CUWAN_HOME
	keyFile string // what the stand-in secret-tool keeps
	env     []string
	stub    *stub
	outputs []string // every stdout and stderr, checked for the secret at the end
}

func newWorld(t *testing.T) *world {
	t.Helper()
	bin := os.Getenv("CUWAN_E2E_BIN")
	if bin == "" && os.Getenv("CUWAN_E2E") == "1" {
		t.Fatal("CUWAN_E2E=1 (the CI end-to-end job) but CUWAN_E2E_BIN is not set")
	}
	if bin == "" {
		t.Skip("CUWAN_E2E_BIN is not set; CI builds the binary and sets it")
	}
	if !filepath.IsAbs(bin) {
		t.Fatalf("CUWAN_E2E_BIN must be an absolute path, got %q", bin)
	}
	dir := t.TempDir()
	w := &world{t: t, bin: bin, home: filepath.Join(dir, "home"), keyFile: filepath.Join(dir, "store-key")}
	w.cuwan = filepath.Join(w.home, ".cuwan-e2e")
	tools := filepath.Join(dir, "bin")
	noCerts := filepath.Join(dir, "no-certs") // empty: only the test CA is trusted
	for _, d := range []string{w.home, tools, noCerts} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A stand-in for secret-tool: cuwan runs it by name from PATH.
	script := "#!/bin/sh\ncase \"$1\" in\nlookup) [ -f \"$CUWAN_E2E_KEYFILE\" ] || exit 1; cat \"$CUWAN_E2E_KEYFILE\";;\nstore) cat > \"$CUWAN_E2E_KEYFILE\";;\n*) exit 2;;\nesac\n"
	if err := os.WriteFile(filepath.Join(tools, "secret-tool"), []byte(script), 0o700); err != nil { // #nosec G306 -- a test script in a temp folder
		t.Fatal(err)
	}
	w.stub = startStub(t)
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, w.stub.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	w.env = []string{
		"PATH=" + tools + ":/usr/bin:/bin",
		"HOME=" + w.home,
		"CUWAN_HOME=" + w.cuwan,
		"CUWAN_E2E_KEYFILE=" + w.keyFile,
		"SSL_CERT_FILE=" + caFile,
		"SSL_CERT_DIR=" + noCerts, // a connection that skips the proxy fails TLS, never reaches a real host
		"HTTPS_PROXY=" + w.stub.proxyURL,
		"HTTP_PROXY=" + w.stub.proxyURL,
		"NO_PROXY=",
		"LANG=C",
	}
	t.Cleanup(func() {
		for _, o := range w.outputs {
			if strings.Contains(o, apiSecret) {
				t.Errorf("an output shows the secret: %q", o)
			}
		}
		if bad := w.stub.refused(); len(bad) > 0 {
			t.Errorf("the binary asked for something outside the stub: %v", bad)
		}
	})
	return w
}

// result is one run of the binary.
type result struct {
	code   int
	stdout string
	stderr string
}

// envelope is the JSON every scripted answer is.
type envelope struct {
	OK      bool            `json:"ok"`
	Command string          `json:"command"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Hints   []string        `json:"hints"`
}

func (r result) env(t *testing.T) envelope {
	t.Helper()
	var e envelope
	if err := json.Unmarshal([]byte(r.stdout), &e); err != nil {
		t.Fatalf("stdout is not one JSON envelope (%v): %q stderr %q", err, r.stdout, r.stderr)
	}
	return e
}

// run runs the binary with stdout a pipe, so it answers in JSON. extra
// adds environment entries such as CUWAN_AGENT=1.
func (w *world) run(stdin string, extra []string, args ...string) result {
	w.t.Helper()
	cmd := exec.Command(w.bin, args...) // #nosec G204 -- the binary under test
	cmd.Env = append(append([]string{}, w.env...), extra...)
	cmd.Dir = w.home
	cmd.Stdin = strings.NewReader(stdin)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	r := result{stdout: so.String(), stderr: se.String()}
	r.code = exitCode(w.t, err)
	w.outputs = append(w.outputs, r.stdout, r.stderr)
	return r
}

// runTTY runs the binary with a pseudo-terminal as its stdin, stdout and
// controlling terminal, so it answers in text and asks at the terminal as
// it does a person. input is typed at the terminal.
func (w *world) runTTY(input string, args ...string) result {
	w.t.Helper()
	master, slave := openPTY(w.t)
	defer func() { _ = master.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.bin, args...) // #nosec G204 -- the binary under test; killed after a minute
	cmd.Env = append([]string{}, w.env...)
	cmd.Dir = w.home
	var se bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, &se
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	_ = slave.Close()
	var so bytes.Buffer
	read := make(chan struct{})
	go func() {
		_, _ = io.Copy(&so, master) // ends with EIO when the child is gone
		close(read)
	}()
	if input != "" {
		if _, err := master.WriteString(input); err != nil {
			w.t.Fatal(err)
		}
	}
	err := cmd.Wait()
	if ctx.Err() != nil {
		w.t.Fatalf("cuwan %v did not end within a minute; killed", args)
	}
	select {
	case <-read:
	case <-time.After(10 * time.Second):
		w.t.Fatal("the terminal output did not end")
	}
	r := result{stdout: strings.ReplaceAll(so.String(), "\r\n", "\n"), stderr: se.String()}
	r.code = exitCode(w.t, err)
	w.outputs = append(w.outputs, r.stdout, r.stderr)
	return r
}

func exitCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	t.Fatalf("the binary did not run: %v", err)
	return -1
}

// openPTY opens a pseudo-terminal pair with no new dependency.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetUint32(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

// stub is a Binance testnet stand-in behind a CONNECT proxy.
type stub struct {
	caPEM    []byte
	proxyURL string

	mu      sync.Mutex
	seen    []string // "METHOD path" of every request the stub answered
	outside []string // what the proxy or the stub refused
}

func (s *stub) note(list *[]string, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*list = append(*list, v)
}

func (s *stub) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.seen...)
}

func (s *stub) refused() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.outside...)
}

func startStub(t *testing.T) *stub {
	t.Helper()
	s := &stub{}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cuwan e2e CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	s.caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for h := range stubHosts {
		names = append(names, strings.TrimSuffix(h, ":443"))
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	venue := httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	venue.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}}
	venue.StartTLS()
	t.Cleanup(venue.Close)
	addr := venue.Listener.Addr().String()

	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || !stubHosts[r.Host] {
			s.note(&s.outside, r.Method+" "+r.Host)
			http.Error(rw, "the e2e proxy reaches the stub only", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", addr)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := rw.(http.Hijacker)
		if !ok {
			_ = up.Close()
			http.Error(rw, "no hijack", http.StatusInternalServerError)
			return
		}
		down, _, err := hj.Hijack()
		if err != nil {
			_ = up.Close()
			return
		}
		_, _ = down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, down); _ = up.Close() }()
		go func() { _, _ = io.Copy(down, up); _ = down.Close() }()
	}))
	t.Cleanup(proxy.Close)
	s.proxyURL = proxy.URL
	return s
}

// serve answers the USD-M testnet reads cuwan makes. A signed request must
// carry the key and a valid signature. Anything else is refused and
// recorded, so a test that sends an order fails.
func (s *stub) serve(rw http.ResponseWriter, r *http.Request) {
	s.note(&s.seen, r.Method+" "+r.URL.Path)
	public := map[string]string{
		"/fapi/v1/time":         fmt.Sprintf(`{"serverTime":%d}`, time.Now().UnixMilli()),
		"/fapi/v1/ticker/price": `{"symbol":"BTCUSDT","price":"100"}`,
	}
	signed := map[string]string{
		"/fapi/v2/balance":      `[{"asset":"USDT","balance":"1000","availableBalance":"900"},{"asset":"BNB","balance":"0","availableBalance":"0"}]`,
		"/fapi/v2/positionRisk": `[{"symbol":"BTCUSDT","positionAmt":"0.01","entryPrice":"95","leverage":"5","liquidationPrice":"50","unRealizedProfit":"0.05","positionSide":"BOTH"},{"symbol":"ETHUSDT","positionAmt":"0","positionSide":"BOTH"}]`,
		"/fapi/v1/openOrders":   `[{"orderId":7,"clientOrderId":"e2e-1","symbol":"BTCUSDT","side":"BUY","price":"90","origQty":"0.01","executedQty":"0","status":"NEW","reduceOnly":false}]`,
	}
	rw.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet || r.Host != "testnet.binancefuture.com" {
		s.note(&s.outside, r.Method+" "+r.Host+r.URL.Path)
		http.Error(rw, `{"code":-1,"msg":"not in the e2e stub"}`, http.StatusBadRequest)
		return
	}
	if body, ok := public[r.URL.Path]; ok {
		_, _ = io.WriteString(rw, body)
		return
	}
	body, ok := signed[r.URL.Path]
	if !ok {
		s.note(&s.outside, r.Method+" "+r.URL.Path)
		http.Error(rw, `{"code":-1,"msg":"not in the e2e stub"}`, http.StatusNotFound)
		return
	}
	payload, sig, found := strings.Cut(r.URL.RawQuery, "&signature=")
	mac := hmac.New(sha256.New, []byte(apiSecret))
	mac.Write([]byte(payload))
	if !found || r.Header.Get("X-MBX-APIKEY") != apiKey || !hmac.Equal([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		s.note(&s.outside, "bad signature "+r.URL.Path)
		rw.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(rw, `{"code":-1022,"msg":"Signature for this request is not valid."}`)
		return
	}
	_, _ = io.WriteString(rw, body)
}
