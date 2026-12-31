# Changelog

All notable changes are listed here, newest first. Each version starts with
its highlights; the sections below them give the details. Versions follow
[Semantic Versioning](https://semver.org), and the format follows
[Keep a Changelog](https://keepachangelog.com).

## v1.1.0 - 2026-12-31

If you run a bot live, update. After a stop or an automatic close on an
earlier version, check your position and balance on the exchange.

### Highlights

- Stops and closes hold up when the exchange answers late: Cuwan counts a
  fill right before a cancel, and does not send a close again while the
  end of the last one is unknown.
- When a stop or a close cannot tell how an order ended, it says so and
  exits non-zero. Then check your position and balance on the exchange.
- A script or a schedule can stop a bot that holds no position, with no
  question. A bot that holds a position still asks a person, and the
  question says the preventive close stops.

### Added

- Tests and checks, not part of the program: an end-to-end test of the
  built binary against a stub exchange with output goldens, size and
  start-time limits, a release check that installs the release, rolls
  back to the one before and forward again, and a secret scan of each
  pull request's commits.

### Changed

- `cuwan run stop NAME` without `--flatten` no longer asks a person when
  the bot holds no position. It cancels the bot's own orders and marks it
  stopped, also for an agent (`CUWAN_AGENT=1`) and for output that is not
  a terminal, so a script or a schedule can stop such a bot. When the run
  started with other settings or another key, the answer carries the
  warning the question used to show.
- A plain stop of a bot that holds a position still asks. Before it
  decides, it reads each open order of the bot on the exchange, so a fill
  the run has not recorded yet counts; an order whose fill is not known
  yet, or a read that fails, asks too. Its question now says that the position stays open on the exchange and Cuwan no longer runs the preventive close.
  `run stop --flatten`, a live `run start`, `bot rm`, `secret rm` and
  `secret set` of a key in use still ask.
- If an order fills while a plain stop that asked no one runs, it does not
  mark the bot stopped. It answers NEEDS_PERSON, or the error when a
  cancel or a save failed too. The position stays unwatched until a person runs
  `run stop --flatten` or closes it on the exchange.

### Fixed

- An exchange may show an order's state late. Cuwan now sends all cancels
  first and then reads each order up to 5 times until its end shows, so a
  fill right before a cancel is counted. An order that still shows open,
  or a state Cuwan does not know, is not called cancelled: a stop or a
  close fails, names it and says to check your position and balance. The
  same holds for an order sent in the last 2 minutes that the exchange does
  not find. A bot on `--on-exit pause` or `trail` writes it to the audit
  log and tries again, and halts after six failed steps in a row.
- A close (`run stop --flatten`, the preventive close, take-profit,
  stop-loss and `--on-exit stop`) is not sent again while the exchange has
  not shown how the last one ended. Before, a late answer could make Cuwan
  send the same close again, on spot also from your own holding of the
  coin. After a close on an earlier version, check your balance. A close
  that the exchange still does not find 2 minutes after it was sent counts
  as never placed, and the next `run stop --flatten` sends it again: check
  your position and balance before you run it.
- On futures, an order that does not cancel, or still shows open after its
  cancel, no longer keeps the protective close from being sent for the size
  Cuwan knows of.

### Rollback

Rollback: `curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | CUWAN_VERSION=v1.0.3 sh` (after `brew uninstall cuwan` for a Homebrew install, as the tap holds the latest release only). The store format did not change, so v1.0.3 opens it. Before you go back, check your position and balance on the exchange: v1.0.3 can send a close again when it does not know how the last one ended.

## v1.0.3 - 2026-12-30

### Highlights

- The lists of an empty store work without a key store, so a fresh install
  or a CI box answers `exchange list`, `bot list`, `secret list` and
  `audit` with an empty list.
- `cuwan` gives each command a few words, and errors name the next step.

### Fixed

- `exchange list`, `bot list`, `secret list` and `audit` on an empty
  Cuwan folder answer an empty list without making or reading the store
  key.
- A key store that refuses to save the key gives the next step to take
  instead of the key store tool's own text.
- `exchange add` with both `--live` and `--testnet` says "choose one of".
- `cuwan doctor` on a fresh install says the key store is not checked yet
  and when it will be.
- `cuwan guide install --dry-run` at a terminal says "would create" and
  "would update".
- `cuwan bot edit` without a name prints the usage of `bot edit`.
- `cuwan version` refuses unknown arguments and flags, as other commands
  do, and exits 2.
- A quoted two-word argument such as `cuwan "exchange list"` is an unknown
  command.
- A Cuwan folder that cannot be read makes the lists fail instead of
  answering an empty list, and no new store key is made for it.

### Changed

- `cuwan` (the command list) shows a few words per command, taken from the
  agent skill; the skill explains `audit`.
- The help, the guide and the README say that output that is not a
  terminal gets every answer, errors too, as JSON on stdout, on purpose
  for agents and scripts, and what a computer without a key store gets.
- The README adds the exchange with `--testnet` first and `--live` as a
  later step. The skill's example bot uses `--levels 10`, as the README
  does; a test now compares them.

### Rollback

Rollback: `curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | CUWAN_VERSION=v1.0.2 sh` (after `brew uninstall cuwan` for a Homebrew install, as the tap holds the latest release only). The store format did not change, so v1.0.2 opens it.

## v1.0.2 - 2026-12-30

### Highlights

- A crash inside a running bot cancels its open orders before Cuwan exits.
- `--help` and `-h` give help on every command and never run it.
- A group typed alone lists its verbs instead of crashing.

### Fixed

- Output that is not a terminal (a pipe, a file, `/dev/null`) now always
  gets JSON. A command that needs a person answers NEEDS_PERSON there.
- A group typed alone (`cuwan bot`, `cuwan run`, `cuwan secret`,
  `cuwan exchange`) no longer crashes: it lists the group's verbs and exits
  2. A verb the group lacks now lists them too.
- `--help` or `-h` after any command prints its usage and exits 0; the
  command does not run. `cuwan <group> --help` lists the group's verbs.
- A crash inside a running bot's loop now cancels the bot's open orders and
  marks it halted before Cuwan exits non-zero.

### Rollback

Rollback: `curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | CUWAN_VERSION=v1.0.1 sh` (after `brew uninstall cuwan` for a Homebrew install, as the tap holds the latest release only). The store format did not change, so v1.0.1 opens it.

## v1.0.1 - 2026-12-23

### Highlights

- The start question shows every setting of the bot, and Cuwan checks that
  nothing changed before it starts.
- Cuwan installs with Homebrew on macOS and Linux.
- `exchange add` refuses a live Hyperliquid exchange, as `run start` does.

### Added

- Distribution: `brew install sgnd/tap/cuwan` on macOS and Linux. The
  release workflow writes the formula from the signed `checksums.txt` of
  every release that is the highest version, checks it, and pushes it to
  sgnd/homebrew-tap. The Cuwan program itself is the same on every
  channel.

### Changed

- The question of `run start` names LIVE or TESTNET, the exchange, the
  symbol, spot or futures with its leverage, the range and levels, the
  order size, the most the grid can spend, take-profit, stop-loss and the
  range exit. A resume and `run stop` show the same, and NEEDS_PERSON
  holds the whole question for the person.
- `secret set` of a key that a bot trades with while it is not stopped
  asks a person and says what changes.
- `bot edit` and `bot rm` are refused while a start holds the bot. When
  the price moved more than one grid level after the yes, the start asks
  again with the new price. A resume, and `run stop --flatten`, are refused
  when the bot's settings changed since its run started.
- Names of bots, exchanges and secrets, and symbols, may not hold control
  characters, line breaks or bidi marks.
- The README, SECURITY.md, CONTRIBUTING.md and the design notes match what
  Cuwan does. A test checks that the code of the CLI names no host but the
  exchanges'.

### Fixed

- `exchange add --venue hyperliquid --live` is refused, as `run start`
  refuses it: Hyperliquid runs on its testnet only.

### Security

- The start question now shows every setting of the bot and checks that
  nothing changed before it starts.

### Rollback

Rollback: `curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | CUWAN_VERSION=v1.0.0 sh` (after `brew uninstall cuwan` for a Homebrew install, as the tap holds the latest release only). The store stays as v1.0.1 left it, and v1.0.0 opens it.

## v1.0.0 - 2026-12-21

The first release of Cuwan. v0.0.1 was never released: no tag was made,
and its points that still hold are part of this release (under Added and
Security). Changed and Fixed compare with the code as it stood at v0.0.1.

### Highlights

- Grid bots on Binance spot and USD-M futures, run from your own computer
  on macOS and Linux (amd64 and arm64). Hyperliquid perpetuals run on its
  testnet only.
- Live runs and stops need a person's yes: in a window on macOS, at the
  terminal on Linux. A command run with `CUWAN_AGENT=1` or without a
  terminal gets `NEEDS_PERSON` and the command to hand to you. On Linux an
  agent that drives a terminal can still answer the question, so set
  `CUWAN_AGENT=1` for it.
- Keys stay in one sealed file on your computer. A key that can withdraw
  is refused, leverage is capped at 20x, and a position is closed before it
  nears liquidation.
- Releases are signed, and `install.sh` installs only a release whose
  signature and checksum match.
- A 44-minute run on the Binance spot testnet placed a grid, filled one
  order and placed its counter order, and the halt at its end cancelled
  every order of the bot.
- Cuwan is a tool and gives no trading advice. A grid bot can lose money;
  the guards limit some losses and do not prevent them.

### Added

- `cuwan secret`, `exchange`, `bot`, `run`, `orders`, `positions`, `balance`
  and `audit`: text for a person, JSON for an AI agent
  (`CUWAN_AGENT=1`), and `cuwan guide` and `cuwan schema` for agents.
- One sealed store file under `~/.cuwan`, bound to a generation that grows
  on every save, with a chained audit log. Its 256-bit key is generated and
  kept in the macOS keychain or the Linux Secret Service, never in a file.
  Secrets are read from stdin and print as `[hidden]`.
- `cuwan run start NAME` runs the live loop in the foreground: it confirms fills
  with the venue, places one counter order per filled grid order, and saves
  every order before it is sent so a timed-out send is found again by its
  client order ID. `--dry-run` shows every order and sends nothing.
- `cuwan run start` resumes a running live bot after a restart:
  it keeps the run ID, finds every order again by its client order ID, and
  places no second grid. A halted bot still needs `cuwan run stop`.
- Range exits on `bot add` and `bot edit`: `--on-exit pause` (the default)
  cancels the grid while the price is out of range and places it again when
  the price is back; `--on-exit stop` flattens and stops; `--on-exit trail`
  moves the range by whole grid steps to the price. `--take-profit PRICE`
  and `--stop-loss PRICE` flatten and stop. The preventive close runs first
  on every step, so no exit setting can skip it.
- `cuwan guide install`: adds the skill to `~/.claude/skills` and
  `~/.agents/skills` (`--project` for the current folder, `--dry-run` to
  look first, a changed copy kept as `.bak`). An agent may run `--project`
  and `--dry-run`; the home-wide install answers `NEEDS_PERSON`.
- `cuwan run stop NAME [--flatten]`: cancels the bot's orders, and with
  `--flatten` closes the bot's own position with reduce-only IOC orders.
- Binance spot and USD-M: order status, symbol rules from `exchangeInfo`
  (tick, step, minimum size and value), and IOC orders.
- Hyperliquid perps: signed orders, cancels and leverage, order status, and
  symbol rules (5 significant figures, $10 minimum).
- `make testnet`: opt-in round trips on the Binance and Hyperliquid testnets.

### Changed

- `run start`, `run stop`, `bot rm` and `secret rm` ask a person every
  time: in a window on macOS, at the terminal on Linux. Their `--yes` flag
  is removed.
- Ctrl-C (SIGINT), a closed terminal (SIGHUP), SIGTERM and `run stop` now
  cancel a live bot's orders, where the exchange answers within 30 seconds,
  and mark the bot halted; its position stays open. This holds from the
  moment `run start` holds the bot's lock, also while it places the grid or
  resumes. Run `cuwan run stop NAME` (with `--flatten` to close the
  position) before you start it again. A halted bot is not resumed by
  `run start`. After `kill -9`, SIGQUIT or a crash the orders stay on the
  exchange and `run start` resumes the run. SECURITY.md lists every way a
  loop ends.
- Cancelling a bot's orders goes on after one cancel fails; the error, and
  a halt's alert, name every order that was not cancelled.

### Fixed

- Binance: a request the venue refused because the computer's clock was
  more than its 5-second window off (code -1021) failed. Cuwan now reads
  the venue's time on its first signed request, signs with it, and sends a request
  refused for its time once more after reading the time again; nothing
  else is sent twice. `cuwan doctor` shows each exchange's clock offset.
- `cuwan orders` printed nothing when there were no open orders; it now
  says "no open orders" (with the symbol when one was given). JSON stays
  an empty list.
- The audit log marked a person's command as an agent's when Cuwan's
  output was not a terminal, for example inside a tool that hands Cuwan a
  secret. Only `CUWAN_AGENT` marks a command as an agent's now; output
  that is not a terminal still gets JSON and no question.
- `run stop --flatten` on a spot bot that sold more than it bought refused
  the whole stop and left the bot halted. It now cancels the bot's orders,
  marks it stopped and says how much the bot sold; it never buys back by
  itself. Every other stop that flattens such a bot (take-profit,
  stop-loss, a range exit) does the same and says so.
- `run stop` reaches a bot while `run start` still places its grid or
  resumes it. A resume that fails, or an audit entry that cannot be
  written once orders are on the exchange, now halts the bot as a signal
  does. A halt sends every cancel also when the Cuwan folder cannot be
  written, and its alert says when the halt could not be stored. A bot
  name that differs from another bot's only in case is refused, as the two
  would share one lock on macOS.
- `run stop` with a Cuwan folder whose saves fail (a full disk, say)
  cancels every order of the bot, also when one of them is still pending,
  and names the orders it cancelled and those it did not. It says that the stop is not
  recorded and to check the exchange; `--flatten` then leaves the position
  open. Before, it could stop before it cancelled anything, or cancel every
  order and still say the bot was left as is.
- Hyperliquid: after a cancel whose nonce could not be saved, the next
  request of the same process gets a nonce above it.
- Hyperliquid: the request nonce is saved in the sealed store, per signer
  address and network, before the request is sent. A restart, a second
  Cuwan process on the same Cuwan folder or a clock that stepped back no
  longer reuses a nonce; a crash between the save and the request only skips
  one. Two folders or two computers with one wallet do not share the count,
  and an older cuwan run beside this one drops the saved nonces: do not run
  both. A saved nonce more than a day ahead (Hyperliquid's limit) is ignored.

### Security

- Live runs refuse a key that can withdraw. Binance keys are checked with
  `/sapi/v1/account/apiRestrictions`; a Hyperliquid key must be an API wallet
  of the configured account. A failed check refuses the run.
- Leverage is capped at 20x. The preventive close reads the mark price and
  fires before the liquidation price (the venue's own, or a bound that
  assumes the largest maintenance margin); see `docs/design/guard.md`. It
  cannot be turned off. Spot bots stop and sell back 5% below the range.
- A bot needs an explicit size (`--order-size` or `--quote-amount`).
- One lock per bot: one loop runs a bot at a time, and `cuwan run stop`
  ends that loop and takes its lock before it cancels what is left.
- Live runs on Hyperliquid are refused unless the exchange is set to its
  testnet.
- Live client order IDs include a random ID per run.
- Exchange errors never hold an API key, secret, private key or signed
  query: drivers clean every HTTP error at the source.
- `golang.org/x/crypto` is v0.61.0.
- A security fix for AI agent runs.
- Releases are signed. The release workflow signs `checksums.txt` with the
  project's Ed25519 key (`checksums.txt.sig`), from a GitHub environment
  only `v*` tags may use, and stores build provenance for every archive.
  `install.sh` installs only a release whose signature matches the key in
  it and whose archive matches `checksums.txt`; SECURITY.md shows how to
  check a release by hand.
- `install.sh` looks up the newest release's tag once, takes every file
  from that tag and installs only when the signed `checksums.txt` names
  it. It says so when neither `sha256sum` nor `shasum` is there, and says
  that there is no release yet when GitHub answers 404 for the newest one.

### Not in this release

- Paper trading, backtests and profit reports: planned, in the roadmap
  (`docs/plan.md`).
- Hyperliquid live trading, until its testnet run is recorded.
- Windows builds, until Cuwan has a Windows key store.

## v0.0.1 - 2026-11-22

Never released: no tag was made. Its points that still hold are part of
v1.0.0 above.
