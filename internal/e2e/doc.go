// Package e2e runs the built cuwan binary through its workflows. The tests
// run on Linux only, when CUWAN_E2E_BIN names the binary; CI builds it and
// sets it. The binary talks to a stub exchange inside the test, reached
// through a local proxy and a test CA, and keeps its key in a stand-in
// secret-tool: no real exchange, no network, no live run.
package e2e
