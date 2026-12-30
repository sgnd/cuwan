// Package cli wires cuwan's commands.
//   - a person gives the yes for a live run, a stop with --flatten, a stop
//     of a bot that holds a position, or a removal: in a window on macOS,
//     typed at the terminal on Linux; a plain stop of a bot that holds no
//     position asks no one
//   - an AI agent or a script is never prompted; a missing yes is an error
package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/sgnd/cuwan/internal/exchangex"
	_ "github.com/sgnd/cuwan/internal/exchangex/binance"     // registers the Binance driver
	_ "github.com/sgnd/cuwan/internal/exchangex/hyperliquid" // registers the Hyperliquid driver
	"github.com/sgnd/cuwan/internal/keychain"
	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
	"github.com/sgnd/cuwan/skills"
)

// Version is set at build time with -ldflags -X.
var Version = "dev"

// Seams that tests replace.
var (
	masterKey  = keychain.Key
	openDriver = exchangex.Open
	scripted   = out.JSON // an agent or a script: never asked, a missing yes is an error
	goos       = runtime.GOOS
	openTTY    = func() (io.ReadWriteCloser, error) {
		return os.OpenFile("/dev/tty", os.O_RDWR, 0)
	}
)

// handler runs one command with the arguments after its name.
type handler func(args []string) int

// table maps "noun" or "noun verb" to its handler. Its keys are the
// command list: schema prints it, and tests compare it with SKILL.md and
// AGENTS.md.
var table map[string]handler

func init() {
	table = map[string]handler{
		"version": cmdVersion, "doctor": cmdDoctor, "guide": cmdGuide, "guide install": cmdGuideInstall, "schema": cmdSchema,
		"secret set": secretSet, "secret list": secretList, "secret show": secretShow, "secret rm": secretRm,
		"exchange add": exchangeAdd, "exchange list": exchangeList, "exchange test": exchangeTest,
		"bot add": botAdd, "bot list": botList, "bot show": botShow, "bot edit": botEdit, "bot rm": botRm,
		"run start": runStart, "run status": runStatus, "run stop": runStop,
		"orders": cmdOrders, "positions": cmdPositions, "balance": cmdBalance, "audit": cmdAudit,
	}
}

// usage is the usage line of every command in table; `--help` or `-h`
// after a command prints it instead of running the command.
var usage = map[string]string{
	"version":       "cuwan version",
	"doctor":        "cuwan doctor",
	"guide":         "cuwan guide",
	"guide install": guideInstallUsage,
	"schema":        "cuwan schema",
	"secret set":    "printf '%s' VALUE | cuwan secret set NAME (the value is read from stdin, never from the command line)",
	"secret list":   "cuwan secret list",
	"secret show":   "cuwan secret show NAME",
	"secret rm":     "cuwan secret rm NAME",
	"exchange add":  "cuwan exchange add NAME --venue binance|hyperliquid --secret SECRET (--live | --testnet) [--market spot|usdm|perp]",
	"exchange list": "cuwan exchange list",
	"exchange test": "cuwan exchange test NAME",
	"bot add":       botUsage,
	"bot list":      "cuwan bot list",
	"bot show":      "cuwan bot show NAME",
	"bot edit":      strings.Replace(botUsage, "bot add", "bot edit", 1),
	"bot rm":        "cuwan bot rm NAME",
	"run start":     "cuwan run start NAME [--dry-run]",
	"run status":    "cuwan run status NAME",
	"run stop":      "cuwan run stop NAME [--flatten]",
	"orders":        "cuwan orders EXCHANGE [--symbol SYM]",
	"positions":     "cuwan positions EXCHANGE [--symbol SYM]",
	"balance":       "cuwan balance EXCHANGE [--symbol SYM]",
	"audit":         "cuwan audit [--limit N]",
}

// Commands lists every command, sorted, as "noun verb".
func Commands() []string {
	out := make([]string, 0, len(table))
	for k := range table {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Execute runs cuwan with os.Args[1:] and returns the exit code.
func Execute() int { return run(os.Args[1:]) }

func run(args []string) int {
	if len(args) == 0 || args[0] == "help" || isHelp(args[0]) {
		printHelp()
		return 0
	}
	if args[0] == "-v" || args[0] == "--version" {
		args[0] = "version"
	}
	if strings.ContainsAny(args[0], " \t\n") { // one quoted argument is not two words
		return out.Fail(args[0], fmt.Errorf("unknown command %q", args[0]), 2, "run `cuwan` for the command list")
	}
	key, rest := args[0], args[1:]
	if len(args) > 1 {
		if _, ok := table[args[0]+" "+args[1]]; ok {
			key, rest = args[0]+" "+args[1], args[2:]
		}
	}
	h, ok := table[key]
	verbs := groupVerbs(args[0])
	if wantsHelp(rest) {
		switch {
		case ok:
			out.Print(os.Stdout, key, map[string]string{"usage": usage[key]}, "usage: "+usage[key])
			return 0
		case len(verbs) > 0:
			u := strings.Join(verbs, "\n")
			out.Print(os.Stdout, args[0], map[string]string{"usage": u}, "usage:\n"+u)
			return 0
		}
	}
	if ok {
		return h(rest)
	}
	if len(verbs) > 0 {
		err := fmt.Errorf("missing verb after %q", args[0])
		if len(args) > 1 {
			err = fmt.Errorf("unknown verb %q", args[1])
		}
		return out.Fail(args[0], err, 2, verbs...)
	}
	return out.Fail(args[0], fmt.Errorf("unknown command %q", args[0]), 2, "run `cuwan` for the command list")
}

func isHelp(a string) bool { return a == "-h" || a == "--help" }

// wantsHelp reports whether -h or --help is among args.
func wantsHelp(args []string) bool {
	for _, a := range args {
		if isHelp(a) {
			return true
		}
	}
	return false
}

// groupVerbs returns the usage line of every "noun verb" command of noun,
// sorted; none when noun has no verbs.
func groupVerbs(noun string) []string {
	var verbs []string
	for _, c := range Commands() {
		if strings.HasPrefix(c, noun+" ") {
			verbs = append(verbs, usage[c])
		}
	}
	return verbs
}

func printHelp() { fmt.Print(helpText()) }

// helpText is what `cuwan` prints: each command with the first words of
// its line in the skill, which ships inside the binary.
func helpText() string {
	var b strings.Builder
	b.WriteString(`cuwan: grid bots on your own machine, for people and AI agents

State lives in ~/.cuwan (CUWAN_HOME), sealed with a key in the system key
store. With no key store (a Linux server or CI box without a Secret
Service), the lists of an empty store answer empty, and the first write
fails, keeping nothing. AI agents set CUWAN_AGENT=1 for JSON and no
prompts. When output is not a terminal (a pipe, a script, an agent), every
answer, errors too, is one JSON envelope on stdout; at a terminal errors go
to stderr. A live start, a stop and a removal ask a person every time: in a
window on macOS, at the terminal on Linux. A plain stop of a bot that holds
no position asks no one: it only cancels orders.

Commands:
`)
	s := summaries()
	for _, c := range Commands() {
		fmt.Fprintf(&b, "  cuwan %-15s %s\n", c, s[c])
	}
	b.WriteString(`
Venues: Binance (spot, USD-M) live; Hyperliquid perps on testnet only.
Guards: 20x leverage cap and a preventive close before liquidation, always on.
`)
	return b.String()
}

// summaries maps each command to the first clause of its line in the
// skill's "## Commands" section: up to the first "; " or " (".
func summaries() map[string]string {
	m := map[string]string{}
	_, sec, _ := strings.Cut(skills.Cuwan, "\n## Commands\n")
	sec, _, _ = strings.Cut(sec, "\n## ")
	for _, line := range strings.Split(sec, "\n") {
		rest, ok := strings.CutPrefix(line, "- `cuwan ")
		if !ok {
			continue
		}
		name, text, ok := strings.Cut(rest, "`: ")
		if !ok {
			continue
		}
		for _, stop := range []string{"; ", " (", ", also "} {
			text, _, _ = strings.Cut(text, stop)
		}
		m[name] = text
	}
	return m
}

// env is an opened store in the cuwan folder.
type env struct {
	dir string
	st  *store.Store
}

func home() (string, error) {
	if h := os.Getenv("CUWAN_HOME"); h != "" {
		return h, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".cuwan"), nil
}

// newEnv opens the store, making its key on first use.
func newEnv() (*env, error) {
	dir, err := home()
	if err != nil {
		return nil, err
	}
	missing, err := store.Missing(dir)
	if err != nil {
		return nil, err
	}
	key, err := masterKey(missing)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(dir, key)
	if err != nil {
		return nil, err
	}
	return &env{dir: dir, st: st}, nil
}

// audit appends one entry; a failed write fails the command.
func (e *env) audit(command string, fields map[string]any) error {
	rec := map[string]any{"command": command, "agent": out.Agent()}
	for k, v := range fields {
		rec[k] = v
	}
	return e.st.Update(func(s *store.State) error { return appendAudit(s, rec) })
}

// appendAudit adds one entry to the audit log. Tests replace it to make a
// write fail at a chosen command.
var appendAudit = func(s *store.State, rec map[string]any) error { return s.Append(rec) }

// withState runs a read on the state. An empty cuwan folder answers with
// an empty state, without reading or making the store key, so the lists
// work where no key store does.
func withState(cmd string, fn func(s *store.State) int) int {
	dir, err := home()
	if err != nil {
		return out.Fail(cmd, err, 1)
	}
	missing, err := store.Missing(dir)
	if err != nil {
		return out.Fail(cmd, err, 1)
	}
	if missing {
		return fn(&store.State{})
	}
	return withEnv(cmd, func(e *env) int {
		var st *store.State
		if err := e.st.View(func(s *store.State) error { st = s; return nil }); err != nil {
			return out.Fail(cmd, err, 1)
		}
		return fn(st) // outside the lock: printing may wait on the reader
	})
}

// withEnv opens the store or fails the command.
func withEnv(cmd string, fn func(e *env) int) int {
	e, err := newEnv()
	if err != nil {
		return out.Fail(cmd, err, 1)
	}
	return fn(e)
}

// flags parses --name value and --name pairs. Every flag must be known.
type flags struct {
	pos  []string
	vals map[string]string
	set  map[string]bool
}

func parse(args []string, valued, bools []string) (*flags, error) {
	f := &flags{vals: map[string]string{}, set: map[string]bool{}}
	isVal := map[string]bool{}
	for _, v := range valued {
		isVal[v] = true
	}
	isBool := map[string]bool{}
	for _, b := range bools {
		isBool[b] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			f.pos = append(f.pos, a)
			continue
		}
		name, val, hasEq := strings.Cut(a[2:], "=")
		switch {
		case isBool[name] && !hasEq:
			f.set[name] = true
		case isVal[name] && hasEq:
			f.vals[name], f.set[name] = val, true
		case isVal[name] && i+1 < len(args):
			i++
			f.vals[name], f.set[name] = args[i], true
		case isVal[name]:
			return nil, fmt.Errorf("--%s needs a value", name)
		default:
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
	}
	return f, nil
}

func (f *flags) num(name string) (float64, error) {
	v, err := strconv.ParseFloat(f.vals[name], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("--%s must be a finite number", name)
	}
	return v, nil
}

// needOne returns the single positional argument or a usage error.
func needOne(f *flags, usage string) (string, error) {
	if len(f.pos) != 1 {
		return "", errors.New("usage: " + usage)
	}
	return f.pos[0], nil
}

// confirm gets a person's yes for a live run, a stop or a removal. A plain
// stop of a bot that holds no position asks no one. yes
// labels the button that allows. There is no flag that skips the question.
//
// A terminal cannot tell a person from an AI agent that drives one, so on
// macOS the person answers in a window of their own. An agent in a terminal
// cannot answer it, unless the app it runs in has the Accessibility
// permission; an agent that controls the screen can click it. On Linux the person types the yes at the
// terminal device, never on stdin; an agent that drives a terminal can
// type it too (see SECURITY.md). An agent that says it is one (CUWAN_AGENT)
// and a script (output that is not a terminal) get NEEDS_PERSON before any
// question, with the command for the person to run and the question.
//
// The question is the same text everywhere: at the terminal, in the window,
// and in the NEEDS_PERSON an agent hands to the person.
func confirm(command, question, yes string) error {
	if scripted() {
		return fmt.Errorf("NEEDS_PERSON: a person runs this: %s\ncuwan will ask them:\n%s", command, question)
	}
	if goos == "darwin" {
		allowed, err := askInWindow(question, yes)
		if errors.Is(err, errNoScreen) {
			return fmt.Errorf("NEEDS_PERSON: a person runs this at the Mac's own screen, where cuwan asks in a window: %s\ncuwan will ask them:\n%s", command, question)
		}
		if err != nil {
			return fmt.Errorf("the window that asks a person could not be shown (%v); nothing was done", err)
		}
		if !allowed {
			return errors.New("not confirmed; nothing was done")
		}
		return nil
	}
	tty, err := openTTY()
	if err != nil {
		return fmt.Errorf("this needs a person at a terminal (%v); nothing was done", err)
	}
	defer func() { _ = tty.Close() }()
	_, _ = fmt.Fprintf(tty, "%s [y/N] ", question)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	if line == "y" || line == "yes" {
		return nil
	}
	return errors.New("not confirmed; nothing was done")
}
