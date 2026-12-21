//go:build unix

package live

import (
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ErrLocked means another process holds the bot's live lock.
var ErrLocked = errors.New("live: another process is running this bot")

// Lock is one bot's live lock. Only its holder may place or cancel orders
// for that bot. The OS drops it when the process dies.
type Lock struct{ f *os.File }

func lockPath(dir, bot string) string {
	return filepath.Join(dir, "run-"+url.PathEscape(bot)+".lock")
}

// TryLock takes the bot's lock in dir without waiting. It empties the lock
// file, so the process ID an earlier holder wrote there is gone.
func TryLock(dir, bot string) (*Lock, error) {
	f, err := os.OpenFile(lockPath(dir, bot), os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the cuwan folder plus an escaped bot name
	if err != nil {
		return nil, err
	}
	fd := int(f.Fd()) // #nosec G115 -- a file descriptor fits an int
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	l := &Lock{f: f}
	if err := f.Truncate(0); err != nil {
		l.Unlock()
		return nil, err
	}
	return l, nil
}

// Unlock releases the lock.
func (l *Lock) Unlock() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN) // #nosec G115 -- a file descriptor fits an int
	_ = l.f.Close()
	l.f = nil
}

// MarkLoop writes this process's ID into the bot's lock file. Only `run
// start` calls it, once it holds the lock and catches the signals that halt
// the bot: the ID tells `run stop` which process to signal, also while the
// start places the grid or resumes.
func MarkLoop(dir, bot string) error {
	return os.WriteFile(lockPath(dir, bot), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
}

// loopPID reports whether pid names one process other than init. 0 and
// negative IDs reach a process group or every process, and the kernel
// reads a process ID as 32 bits, so a larger number wraps to one of those.
func loopPID(pid int64) bool { return pid > 1 && pid <= math.MaxInt32 }

// LoopPID returns the process ID a live loop wrote into the bot's lock file.
// It is false when there is none, or when the file holds anything other
// than the ID of one process other than init.
func LoopPID(dir, bot string) (int, bool) {
	f, err := os.Open(lockPath(dir, bot)) // #nosec G304 -- the cuwan folder plus an escaped bot name
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 32))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 32)
	if err != nil || !loopPID(pid) {
		return 0, false
	}
	return int(pid), true
}

// kill sends a signal. Tests replace it, so no test signals a real process.
var kill = syscall.Kill

// SignalLoop asks the live loop with this process ID to end, as Ctrl-C at
// its terminal would: it cancels the bot's orders and lets go of the lock.
func SignalLoop(pid int) error {
	if !loopPID(int64(pid)) {
		return errors.New("live: not a loop's process ID")
	}
	return kill(pid, syscall.SIGTERM)
}
