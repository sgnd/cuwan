// Package out formats CLI results as text for humans or JSON for agents.
package out

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Envelope is the stable agent JSON shape.
type Envelope struct {
	OK      bool           `json:"ok"`
	Command string         `json:"command,omitempty"`
	Data    any            `json:"data,omitempty"`
	Error   string         `json:"error,omitempty"`
	Hints   []string       `json:"hints,omitempty"`
	Meta    map[string]any `json:"meta,omitempty"`
}

// Agent reports whether the process says it is an AI agent (CUWAN_AGENT).
// The audit log records this; output that is not a terminal does not count,
// since a person's command can run inside a tool that reads its output.
func Agent() bool {
	v := os.Getenv("CUWAN_AGENT")
	return v == "1" || strings.EqualFold(v, "true")
}

// JSON reports whether output is a JSON envelope and nothing is asked on
// the terminal: for an agent, and whenever stdout is not a terminal (a
// script, a pipe, a tool that reads the output).
func JSON() bool {
	if Agent() {
		return true
	}
	return !isTerminal(os.Stdout)
}

// isTerminal reports whether f is a terminal. A character device such as
// /dev/null is not one: only a device that answers a terminal request is.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	return err == nil
}

// Print writes a success envelope (JSON) or plain text lines.
func Print(w io.Writer, command string, data any, text string) {
	if JSON() {
		_ = json.NewEncoder(w).Encode(Envelope{OK: true, Command: command, Data: data})
		return
	}
	if text != "" {
		fmt.Fprintln(w, text)
	}
}

// Fail writes an error envelope or stderr message. Returns exit code.
func Fail(command string, err error, code int, hints ...string) int {
	if JSON() {
		_ = json.NewEncoder(os.Stdout).Encode(Envelope{
			OK: false, Command: command, Error: err.Error(), Hints: hints,
		})
		return code
	}
	fmt.Fprintf(os.Stderr, "cuwan: %v\n", err)
	for _, h := range hints {
		fmt.Fprintf(os.Stderr, "hint: %s\n", h)
	}
	return code
}

// Hidden masks a secret value for display.
func Hidden() string { return "[hidden]" }

// SecretRef formats a secret reference for display.
func SecretRef(name string) string { return "[secret:" + name + "]" }
