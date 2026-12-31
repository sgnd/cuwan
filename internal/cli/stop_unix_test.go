//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The folder can fill up between the save of the last cancel and the save of
// the halt. The stop then says that it could not record the halt, and
// announces none: the run still shows as running, with nothing watching it.
//
// A file size limit makes that one save fail. It holds for the whole process,
// so the test runs itself again in a process of its own: here it could also
// stop the log that `go test` keeps of the files a test opens.
func TestPlainStopSaysWhenItCannotSaveTheHalt(t *testing.T) {
	const own = "CUWAN_TEST_FILE_LIMIT"
	if os.Getenv(own) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=30s") // #nosec G204 G702 -- this test binary
		cmd.Env = append(os.Environ(), own+"=1")
		said, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(said), "--- PASS: "+t.Name()) {
			t.Fatalf("%v\n%s", err, said)
		}
		return
	}
	fx := &fakeEx{perms: permsTrade, book: true}
	startedRun(t, fx)
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	lift := func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(lift)
	cancels, reads := 0, 0
	fx.onCancel = func(cid string) {
		if fx.done == "" { // the first order fills right before its cancel
			fx.done, fx.held = cid, fx.orders[cid].Qty
		}
		cancels++
	}
	fx.onStatus = func(_, _, _ string) {
		if cancels < 5 {
			return
		}
		if reads++; reads != 5 {
			return
		}
		// The last order's end adds a few bytes to the store; the reason of
		// the halt adds more than 60. Only the save of the halt meets the limit.
		info, err := os.Stat(filepath.Join(os.Getenv("CUWAN_HOME"), "store.sealed"))
		if err != nil {
			t.Error(err)
			return
		}
		limit := before
		limit.Cur = uint64(info.Size()) + 40
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
			t.Error(err)
		}
	}
	code, e, asked := asAgent(t, "run", "stop", "g")
	lift()
	if code == 0 || asked {
		t.Errorf("%d asked=%v %+v", code, asked, e)
	}
	for _, want := range []string{"could not record this stop", "may still show the bot running", "check the bot's open orders and position on the exchange"} {
		if !strings.Contains(e.Error, want) {
			t.Errorf("the answer does not say %q: %s", want, e.Error)
		}
	}
	rt := savedRuntime(t)
	if rt.Status != "running" || rt.Orders[4].Status != "canceled" {
		t.Errorf("status %q, last order %q; want the save of the last cancel and not the halt", rt.Status, rt.Orders[4].Status)
	}
	if got := haltReasons(t); len(got) != 0 {
		t.Errorf("the audit log names a halt that was not saved: %q", got)
	}
}
