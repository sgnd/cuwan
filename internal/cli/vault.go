package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/sgnd/cuwan/internal/out"
	"github.com/sgnd/cuwan/internal/store"
)

// secretSet reads the value from stdin only, so it never lands in argv or
// shell history.
func secretSet(args []string) int {
	f, err := parse(args, nil, nil)
	if err != nil {
		return out.Fail("secret.set", err, 2)
	}
	if len(f.pos) != 1 {
		return out.Fail("secret.set", errors.New("usage: printf '%s' VALUE | cuwan secret set NAME (the value is read from stdin, never from the command line)"), 2)
	}
	name := f.pos[0]
	if err := plainName("secret name", name); err != nil {
		return out.Fail("secret.set", err, 2)
	}
	if !out.JSON() && isTerminal() {
		fmt.Fprint(os.Stderr, "value (then Enter): ")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	val := strings.TrimRight(line, "\r\n")
	if val == "" {
		if err == nil {
			err = errors.New("empty")
		}
		return out.Fail("secret.set", fmt.Errorf("no value on stdin (%v)", err), 2)
	}
	return withEnv("secret.set", func(e *env) int {
		// A new key under a bot that is not stopped moves its orders and
		// position out of cuwan's reach, or brings them back: a person
		// says yes to that, seeing what changes.
		var bots []string
		var question, bound string
		if err := e.st.View(func(s *store.State) error {
			bots = botsOfKey(s, name)
			question, bound = keyQuestion(s, name, val)
			return nil
		}); err != nil {
			return out.Fail("secret.set", err, 1)
		}
		if question != "" {
			if err := confirm("cuwan secret set "+shellArg(name)+" (with the new value on stdin)", question, "Replace"); err != nil {
				return out.Fail("secret.set", err, 1)
			}
		}
		// Hold every bot whose exchange trades with this key, so the key
		// does not change between a start's check and the bot's orders.
		for _, b := range bots {
			lock, err := holdBot(e.dir, b)
			if err != nil {
				return out.Fail("secret.set", fmt.Errorf("secret %s is the key of bot %q: %w", name, b, err), 1)
			}
			defer lock.Unlock()
		}
		if err := e.st.Update(func(s *store.State) error {
			if q, b := keyQuestion(s, name, val); q != question || b != bound {
				return fmt.Errorf("the bots that trade with secret %s changed after the question; nothing was stored; run the command again to see what it would do now", name)
			}
			keepRunRecords(s, name)
			s.Secrets[name] = val
			return s.Append(map[string]any{"command": "secret.set", "name": name, "agent": out.Agent()})
		}); err != nil {
			return out.Fail("secret.set", err, 1)
		}
		out.Print(os.Stdout, "secret.set", map[string]string{"name": name, "value": out.Hidden()}, name+" = "+out.Hidden())
		return 0
	})
}

// botsOfKey lists, sorted, the bots whose exchange uses the secret name.
func botsOfKey(s *store.State, name string) []string {
	var bots []string
	for _, b := range s.Bots {
		if x, ok := s.Exchanges[b.Exchange]; ok && x.Secret == name {
			bots = append(bots, b.Name)
		}
	}
	sort.Strings(bots)
	return bots
}

// keepRunRecords writes, for each run of cuwan 1.0.0 that trades with the
// secret name, the sum of the terms it trades with, before its key
// changes. The run then does not resume on the new key, and `run stop
// --flatten` is refused, as for a run that recorded its sum at its start.
func keepRunRecords(s *store.State, name string) {
	for _, b := range botsOfKey(s, name) {
		rt, ok := s.Runtimes[b]
		if !ok || rt.Status == "stopped" || rt.Meta["plan"] != "" {
			continue
		}
		if rt.Meta == nil {
			rt.Meta = map[string]string{}
		}
		bot := s.Bots[b]
		rt.Meta["plan"] = termsOf(bot, s.Exchanges[bot.Exchange], s.Secrets[name]).sum()
		s.Runtimes[b] = rt
	}
}

func isTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func secretList(args []string) int {
	return withEnv("secret.list", func(e *env) int {
		names := []string{}
		if err := e.st.View(func(s *store.State) error {
			for n := range s.Secrets {
				names = append(names, n)
			}
			return nil
		}); err != nil {
			return out.Fail("secret.list", err, 1)
		}
		sort.Strings(names)
		out.Print(os.Stdout, "secret.list", names, strings.Join(names, "\n"))
		return 0
	})
}

// secretShow says whether a secret exists; the value is never printed.
func secretShow(args []string) int {
	f, err := parse(args, nil, nil)
	if err == nil {
		_, err = needOne(f, "cuwan secret show NAME")
	}
	if err != nil {
		return out.Fail("secret.show", err, 2)
	}
	return withEnv("secret.show", func(e *env) int {
		ok := false
		_ = e.st.View(func(s *store.State) error { _, ok = s.Secrets[f.pos[0]]; return nil })
		if !ok {
			return out.Fail("secret.show", fmt.Errorf("no secret %q", f.pos[0]), 1)
		}
		out.Print(os.Stdout, "secret.show", map[string]string{"name": f.pos[0], "value": out.Hidden()}, f.pos[0]+" = "+out.Hidden())
		return 0
	})
}

func secretRm(args []string) int {
	f, err := parse(args, nil, nil)
	if err == nil {
		_, err = needOne(f, "cuwan secret rm NAME")
	}
	if err != nil {
		return out.Fail("secret.rm", err, 2)
	}
	if err := confirm("cuwan secret rm "+shellArg(f.pos[0]), fmt.Sprintf("Remove secret %q?", f.pos[0]), "Remove"); err != nil {
		return out.Fail("secret.rm", err, 1)
	}
	return withEnv("secret.rm", func(e *env) int {
		err := e.st.Update(func(s *store.State) error {
			if _, ok := s.Secrets[f.pos[0]]; !ok {
				return fmt.Errorf("no secret %q", f.pos[0])
			}
			for _, x := range s.Exchanges {
				if x.Secret == f.pos[0] {
					return fmt.Errorf("exchange %s uses secret %s", x.Name, f.pos[0])
				}
			}
			delete(s.Secrets, f.pos[0])
			return s.Append(map[string]any{"command": "secret.rm", "name": f.pos[0], "agent": out.Agent()})
		})
		if err != nil {
			return out.Fail("secret.rm", err, 1)
		}
		out.Print(os.Stdout, "secret.rm", map[string]string{"name": f.pos[0]}, "removed "+f.pos[0])
		return 0
	})
}
