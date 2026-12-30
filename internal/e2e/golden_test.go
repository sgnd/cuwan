//go:build linux

package e2e

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// update rewrites the golden files from the binary's output:
//
//	CUWAN_E2E_BIN=$PWD/bin/cuwan go test ./internal/e2e -update
var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden from the binary's output")

// stamp is a time cuwan writes into a record, such as created_at.
var stamp = regexp.MustCompile(`"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})"`)

// golden compares got, with its changing parts replaced, with the file
// testdata/golden/name. With -update it writes the file instead.
func (w *world) golden(name, got string) {
	w.t.Helper()
	got = strings.ReplaceAll(got, w.cuwan, "$CUWAN_HOME")
	got = strings.ReplaceAll(got, w.home, "$HOME")
	got = stamp.ReplaceAllString(got, `"TIME"`)
	got = strings.ReplaceAll(got, `"go":"`+runtime.Version()+`"`, `"go":"GOVERSION"`) // CI builds and tests with one toolchain
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatalf("%v; run with -update to write it", err)
	}
	if got != string(want) {
		w.t.Errorf("output of %s changed\n--- want\n%s--- got\n%s(run with -update when the change is meant)", name, want, got)
	}
}
