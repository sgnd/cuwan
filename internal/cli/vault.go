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
		// Hold every bot whose exchange trades with this key, so the key
		// does not change between a start's check and the bot's orders.
		var bots []string
		if err := e.st.View(func(s *store.State) error { bots = botsOfKey(s, name); return nil }); err != nil {
			return out.Fail("secret.set", err, 1)
		}
		for _, b := range bots {
			lock, err := holdBot(e.dir, b)
			if err != nil {
				return out.Fail("secret.set", fmt.Errorf("secret %s is the key of bot %q: %w", name, b, err), 1)
			}
			defer lock.Unlock()
		}
		if err := e.st.Update(func(s *store.State) error {
			if err := keepRunKeys(s, name, val); err != nil {
				return err
			}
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

// keepRunKeys refuses a new value for the secret name while a bot that
// trades with it is not stopped: its orders and position are on the
// account of the key its run started with, and a stop or a resume must
// reach that account. The key the run started with may be put back.
func keepRunKeys(s *store.State, name, val string) error {
	for _, b := range botsOfKey(s, name) {
		rt, ok := s.Runtimes[b]
		if !ok || rt.Status == "stopped" {
			continue
		}
		bot, x := s.Bots[b], s.Exchanges[s.Bots[b].Exchange]
		want := rt.Meta["plan"]
		if want == "" { // a run of cuwan 1.0.0: it trades with the key stored now
			want = termsOf(bot, x, s.Secrets[name]).sum()
		}
		if termsOf(bot, x, val).sum() != want {
			return fmt.Errorf("secret %s is the key of bot %q, which is %s; stop it first with `cuwan run stop %s`; only the key its run started with can be put back", name, b, rt.Status, b)
		}
	}
	return nil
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
	if err := confirm("cuwan secret rm "+f.pos[0], fmt.Sprintf("Remove secret %q?", f.pos[0]), "Remove"); err != nil {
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
