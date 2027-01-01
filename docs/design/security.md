# Security design

See also [SECURITY.md](../../SECURITY.md) and [guard.md](guard.md).

## Threat model

Someone who can read `~/.cuwan` but has no store key must not recover an API
key or a wallet key. A changed, moved or dropped part of the store must fail
to open, never decrypt to something else. An AI agent driving Cuwan must not
be able to place a live order, remove data or switch off a guard without a
person's yes. On macOS this holds for Cuwan's own program, with the
keychain window as the last stop; on Linux an agent that runs as the same
user is not stopped (see [SECURITY.md](../../SECURITY.md)).

## Sealed store

- One file, `store.sealed`: an 8-byte generation, then the whole state
  sealed with AES-256-GCM (`internal/sealrow`, key from HKDF-SHA256). The
  generation is in the authenticated data and grows on every save, so a
  changed generation does not open.
- Audit entries are chained by SHA-256 and checked on every read.
- A lock file makes every read-change-write one step across processes.
  Writes go to a temporary file, are synced, then renamed into place.
- Home `0700`, store file `0600`.
- Not covered: someone who can write the folder may put back a whole older
  file; it opens at its older generation.

## Store key

- 32 random bytes from `crypto/rand`, made on first use and kept in the
  macOS keychain (`security -i` reads the command from stdin, so the key is
  never on a command line) or the Linux Secret Service (`secret-tool`).
- No passphrase mode and no key file. When the key store fails, Cuwan stops.
- macOS: the item trusts no app (`-T ""`), so every read of the key asks the
  person. Linux: the Secret Service gives the key to any process of the
  user once the keyring is unlocked; Cuwan cannot stop that. What this
  means for an AI agent is in [SECURITY.md](../../SECURITY.md).
- Windows has no backend yet, so there is no Windows build.

## Secrets

- Read from stdin only, never from argv. Output shows `[hidden]` and
  `[secret:NAME]`.
- Every driver error goes through `exchangex.CleanErr`: a failed request's
  URL keeps only scheme, host and path, and the key, the secret and any
  signed query are replaced. Tests use a closed server and an echo server
  with fake keys.

## Agents

- `run start`, `run stop`, `bot rm` and `secret rm` need a person's yes,
  asked every time (`confirm` in `internal/cli/cli.go`). No flag skips it.
  A plain `run stop` of a bot whose run holds no position (`holdsPosition`
  in `internal/cli/run.go`) asks no one: it cancels the bot's own orders by
  their recorded client order IDs. It looks at the position again after
  those cancels and does not mark the bot stopped when one filled.
- An agent that says it is one (`CUWAN_AGENT=1`) and a script (output that
  is not a terminal) get NEEDS_PERSON with the command and the question
  before any question (`scripted`, `out.JSON`). The audit log's `agent`
  field reads `CUWAN_AGENT` alone (`out.Agent`): a person's command run
  inside a tool that reads its output is not an agent's.
- A terminal cannot tell a person from an agent that drives one. On macOS
  the yes is given in a window (`osascript`, `internal/cli/window.go`), which
  such an agent cannot answer, unless the app it runs in has the
  Accessibility permission or it controls the screen; without a window
  (SSH) there is no yes, and a window that cannot be shown is reported
  apart from a person's no. On
  Linux the yes is typed at `/dev/tty`, never read from stdin; without a
  terminal there is no yes, and an agent that drives a terminal can type
  it. The table in [SECURITY.md](../../SECURITY.md) says what each system
  stops.
- The questions of `run start` and `run stop` show the bot's `terms` (every
  setting that decides what it trades, and a fingerprint of its exchange
  record and key) from one read of the store (`load`, `terms` and
  `startQuestion` in `internal/cli/question.go`). Under the bot's lock, before
  any order or cancel, a second read must give the same `terms.sum()`
  (`sameRun` in `internal/cli/run.go`). A run keeps that sum as
  `meta.plan`; a resume and `run stop --flatten` refuse a run whose sum is
  no longer the bot's (`canResume`, `flattenMoved`). `bot edit`, `bot rm`
  and `secret set` take the bot's lock (`holdBot`). A new key under a run
  that is not stopped needs a person's yes to a question that says what
  changes (`keyQuestion`), checked again under the locks; the run keeps
  the sum it started with (`keepRunRecords` writes one for a run of
  Cuwan 1.0.0). After the yes, `askToStart` reads the price again and asks
  again when it moved more than one grid level. Names given on the command
  line are checked by `plainName`; NEEDS_PERSON quotes them (`shellArg`).
- Every end a live run sees cancels the bot's orders first, where the
  exchange answers within 30 seconds, so none waits on the book unwatched
  (`start` and `runLoop` in `internal/cli/run.go`). SIGINT, SIGTERM and
  SIGHUP halt the bot that way from the moment `run start` holds the bot's
  lock; `run stop` sends SIGTERM to the process ID that `run start` writes
  into the bot's lock file right after it catches those signals
  (`internal/live/lock.go`), so it reaches a start that still places the
  grid or resumes. A resume that fails and an audit entry that cannot be
  written once orders are on the exchange halt the bot too. A halt sends
  every cancel also when the Cuwan folder cannot be written: `CancelAll`
  (`internal/live/engine.go`) goes on after a save that fails, and on
  Hyperliquid a cancel goes out with a nonce that could not be saved, which
  the venue refuses when it has seen that nonce before, or when the nonce
  is outside its time window (more than 2 days behind the venue's clock or
  more than 1 day ahead of it). A later nonce
  of the same process is always above it, also when the count is saved
  again (`nonce` in `internal/exchangex/hyperliquid/hyperliquid.go`),
  unless the one before was more than a day past the clock, outside the
  venue's window. The
  alert then says that the halt was not stored. `run stop` does the same
  (`stopNotSaved` in `internal/cli/run.go`): after a save that fails it
  still cancels every order of the bot, a pending one too, and names the
  orders it cancelled and those it did not. With `--flatten` it does not
  close the position, because `place` saves a close order before it sends
  it. This needs a store that opens: `run stop` runs in a new process, and
  on a folder or file system that cannot be opened for writing,
  `store.Open` or the store lock fails first, and `run stop` sends nothing,
  not even the signal to the loop. The person then cancels on the
  exchange's site or app; the loop itself sends no order it cannot save
  first (`place`) and halts after `maxStepErrors` failed steps in a row.
  Two bot names that differ only in
  case would share one lock file on a disk that ignores case, the default
  on macOS: `bot add` refuses such a name, and `run start` refuses either
  bot of a pair an earlier Cuwan stored. Only an end the process does not
  see or does not catch (`kill -9`, SIGQUIT, a crash) leaves orders on the
  book. What each end leaves on the exchange is in
  [SECURITY.md](../../SECURITY.md#what-ends-a-live-loop).
- Names in the question (bot, exchange, secret) are quoted, so a name
  cannot add lines of its own to the question.
- A live run refuses a key that can withdraw or transfer, and refuses when
  the permission check fails.
- `guide install` writes into the home folder only for a person; an agent
  may use `--project` or `--dry-run`.

## Post-quantum

Cuwan stores secrets (exchange keys and the store key) and moves them only
to the venue it trades on. Where each part stands:

| Part | Today | Post-quantum status |
|---|---|---|
| Store encryption | AES-256-GCM, key from HKDF-SHA256 | 256-bit symmetric key: holds |
| Store key | 32 random bytes from `crypto/rand`, in the system key store | 256-bit generated secret: holds |
| Venue transport | HTTPS from Go's `crypto/tls`, which offers X25519MLKEM768 by default | hybrid post-quantum key exchange when the venue's server supports it; Cuwan cannot force it |
| Venue order signing | Binance: HMAC-SHA256 with the API secret. Hyperliquid: secp256k1 ECDSA | HMAC-SHA256 holds. secp256k1 has no post-quantum option; it waits on the venue |
| Error text and logs | every driver error is cleaned of keys, secrets and signed queries | keeps secrets out of output a person or agent copies |

Cuwan never asks a person to choose a key or a pairing secret. A secret
Cuwan makes is 256 bits from `crypto/rand`.
