# Cuwan

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)
[![CI](https://github.com/sgnd/cuwan/actions/workflows/ci.yml/badge.svg)](https://github.com/sgnd/cuwan/actions/workflows/ci.yml)

**One local command line for your grid trading bots on crypto exchanges. For you and your AI agent.**

A grid bot places buy and sell orders at fixed price levels and refills
each side as the price moves. Hosted services run these bots for you and
hold your exchange keys. Cuwan runs them on your own machine instead, and
you and an AI agent (Claude Code, Codex, Cursor, your own bot) can both
drive it:

- **Your keys stay in one encrypted file** under `~/.cuwan`, sealed with a
  key kept in the macOS keychain or the Linux Secret Service. Cuwan prints
  `[secret:NAME]` and `[hidden]`, never a value. What each key store
  protects is in [SECURITY.md](SECURITY.md).
- **Look before you trade.** `cuwan run start NAME --dry-run` sends
  nothing. At a terminal it prints one line: how many orders the grid has
  and the price it is split around. Its JSON (`CUWAN_AGENT=1`, or a pipe)
  lists each grid level before the exchange's rounding and minimums.
- **A live start needs a person's yes,** given in a window on macOS and at
  the terminal on Linux (limits in [SECURITY.md](SECURITY.md)). Cuwan
  refuses a key that can withdraw and caps leverage at 20x. While
  `run start` runs, Cuwan checks every 5 seconds and closes the bot's own
  position before the liquidation price; the close cannot be turned off.
  A fast move can pass it.
- **Readable text for you, JSON for an agent** (`CUWAN_AGENT=1`, or
  output that is not a terminal).
- **One file to install**, no cloud runtime. Cuwan is not a thin client
  to [efolusi.com](https://efolusi.com).

It is built like [Komando](https://github.com/sgnd/komando): one static
binary for macOS and Linux, a sealed local store, and secrets referred to
as `secret:NAME`. Windows: Coming soon. The whole CLI is a few thousand
lines of Go, small enough to read in an afternoon.

Site: [cuwan.efolusi.com](https://cuwan.efolusi.com). Docs:
[docs/](docs/README.md). Releases and their notes:
[GitHub releases](https://github.com/sgnd/cuwan/releases) and
[CHANGELOG.md](CHANGELOG.md).

## Status

Cuwan is stable from v1.0.0: its commands, flags, JSON output and store
format change only in a new major version.

Cuwan is a tool. It gives no trading advice and never holds your funds. A
grid bot can lose money. The guards limit some losses and do not prevent
them; a close that fails halts the bot and tells you.

| Part | State |
|---|---|
| Binance spot and USD-M futures | Live and testnet |
| Hyperliquid perps | Testnet. Mainnet: Coming soon |
| macOS and Linux, amd64 and arm64 | An archive in every release, with signed checksums |
| Windows | Coming soon (it needs a Windows key store; Cuwan never falls back to a key file) |
| Web app and iPhone and iPad app (free for bots on your own computer); hosted bots (paid) | Coming soon |

## Install

One line installs the newest release on macOS and Linux (amd64 and
arm64):

```bash
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/sgnd/cuwan/main/install.sh | sh
```

With Homebrew, on macOS or Linux:

```bash
brew install sgnd/tap/cuwan
```

The formula installs the same release archive and checks it against the
SHA-256 from the release's signed `checksums.txt`; update with
`brew upgrade cuwan`.

[`install.sh`](install.sh) checks the release's signature and the
archive's checksum before it installs anything, and refuses on any
mismatch; it needs OpenSSL 3 or perl, and `sha256sum` or `shasum`, for
that. It looks up the newest release's tag once and takes every file from
that tag. It installs to
`/usr/local/bin` when you can write there, otherwise to `~/.local/bin`, and
never runs `sudo`. Set `CUWAN_INSTALL_DIR` for another folder and
`CUWAN_VERSION=v1.0.0` for one version. To check a download by hand, see
[SECURITY.md](SECURITY.md#check-a-release).

To build from source instead:

```bash
git clone https://github.com/sgnd/cuwan.git
cd cuwan && make build
./bin/cuwan version
```

### Uninstall

1. Stop each bot while Cuwan can still reach its orders: `cuwan bot list`,
   then `cuwan run stop NAME` (`--flatten` also closes the bot's own
   position). Orders and positions left on the exchange stay there.
2. Remove the program: `brew uninstall cuwan` when Homebrew installed it.
   Otherwise delete the file `install.sh` wrote, `/usr/local/bin/cuwan` or
   `~/.local/bin/cuwan` (`command -v cuwan` shows which), or the one in
   your `CUWAN_INSTALL_DIR`.
3. To delete your data too, remove the Cuwan folder and the store key.
   This deletes your bots, your sealed exchange keys and the audit log for
   good, and without the store key no copy of the folder can be opened.
   Every Cuwan folder of your user shares that one key, so keep it while
   you still use another folder (another `CUWAN_HOME`):

   ```bash
   rm -r ~/.cuwan                                      # or your CUWAN_HOME
   security delete-generic-password -s cuwan -a store  # macOS
   secret-tool clear service cuwan account store       # Linux
   ```
4. If you ran `cuwan guide install`, delete `~/.claude/skills/cuwan` and
   `~/.agents/skills/cuwan`. Copies made with `--project` are in the same
   two folders inside that project.

Then delete the API keys you gave Cuwan on the exchange's own site.

## First commands

```bash
cuwan doctor                              # check the store, the key store and each exchange's clock (after the first write)
printf '%s' "$API_KEY:$API_SECRET" | cuwan secret set binance-main
cuwan exchange add binance --venue binance --market usdm --secret binance-main --testnet
cuwan exchange test binance               # the key must not be able to withdraw
cuwan bot add btc-grid --exchange binance --symbol BTCUSDT \
  --lower 90000 --upper 110000 --levels 10 --order-size 0.001 --leverage 3
cuwan run start btc-grid --dry-run        # how many orders and around which price, nothing sent
cuwan run start btc-grid                  # asks you, then runs in the foreground
cuwan orders binance --symbol BTCUSDT     # the open orders, or "no open orders on BTCUSDT"
cuwan bot add --help                      # any command with --help or -h prints its usage and runs nothing
```

Start on the exchange's testnet, with a testnet key, as above. When the
bot does what you expect there, add a second exchange with a live key and
`--live` (real money), and a bot on it:

```bash
printf '%s' "$LIVE_KEY:$LIVE_SECRET" | cuwan secret set binance-live
cuwan exchange add binance-live --venue binance --market usdm --secret binance-live --live
cuwan exchange test binance-live
```

Cuwan keeps its store key in the macOS keychain or the Linux Secret
Service, never in a file. On a Linux server or CI box without a Secret
Service, `exchange list`, `bot list`, `secret list` and `audit` answer an
empty list, and the first write fails with the next step to take, keeping
nothing.

When the output is not a terminal (a pipe, a script, an AI agent), every
answer, errors too, is one JSON envelope on standard output, so a script
reads one place and checks `ok`. At a terminal, errors go to standard
error.

On Binance, Cuwan signs each request with the venue's time, read on its
first signed request. A request the venue refuses because its time is off (code -1021) is
sent once more after Cuwan reads the venue's time again; nothing else is
sent twice. `cuwan doctor` shows how far each exchange's clock is from this
computer's.

A live bot keeps its grid full: each filled order gets one counter order.
When the price leaves the range, `--on-exit pause` (the default) cancels
the grid, keeps the position and places the grid again when the price is
back; `stop` flattens and stops; `trail` moves the range. On spot, `trail`
moves the range down by one range width at most: a move further down sells
back what the bot bought and stops it. `--take-profit` and `--stop-loss`
flatten and stop. Cuwan checks them against the last price while it runs;
they are not orders on the exchange.

Ctrl-C (SIGINT), a closed terminal (SIGHUP) or SIGTERM ends a live run,
also while `cuwan run start` still places the grid or resumes: Cuwan
cancels the bot's orders first, where the exchange answers within 30
seconds, marks the bot halted and leaves the position open. The alert names
any order it could not cancel. Run `cuwan run stop NAME` before you start
it again; `--flatten` also closes the bot's own position. A spot bot that
sold more than it bought has nothing to sell back: `--flatten` cancels its
orders, marks it stopped and says how much it sold, and never buys back by
itself. `cuwan run stop`
ends a running loop with SIGTERM, also while `cuwan run start` still places
the grid or resumes, then cancels what is left and marks the bot stopped.
When the process dies without SIGINT, SIGHUP or SIGTERM (`kill -9`, SIGQUIT
from `Ctrl-\`, a crash, a power loss), its orders stay on the exchange,
and `cuwan run start` resumes the same run by client order ID. A grid
that cannot be placed, a resume that fails, or an audit entry that cannot
be written once orders are on the exchange, halts the bot as a signal
does. When the Cuwan folder cannot
be written, a halt still sends every cancel, and so does `cuwan run stop`
when it can open the folder but its saves fail (a full disk, say). Neither
can record the cancels, the halt or the stop: Cuwan names the orders it
cancelled and those it did not, `cuwan run status` may still show the bot
running, and you check its orders and position on the exchange. `--flatten`
then leaves the position open, because Cuwan records a close order before
it sends it. When the folder cannot be opened for writing at all (a file
system mounted read-only, say), `cuwan run stop` sends nothing: cancel the
bot's orders on the exchange's site or app. The table in [SECURITY.md](SECURITY.md#what-ends-a-live-loop)
lists every way a loop ends and what each leaves on the exchange.

## Safety

- `run start`, `run stop`, `bot rm` and `secret rm` ask you every time; no
  flag skips the question. One exception below. An agent that sets
  `CUWAN_AGENT=1` gets NEEDS_PERSON with the command and the question to
  hand to you.
- `run stop` without `--flatten` of a bot that holds no position asks no
  one, so your own script, a schedule or an agent can stop it. It cancels
  only the bot's own orders, by the order IDs in this Cuwan folder, and
  marks the bot stopped. Cuwan reads each open order of the bot on the
  exchange first. When the bot holds a position, an order's fill is not
  known yet, or that read fails, it asks, because the position stays open
  on the exchange and Cuwan no longer runs the preventive close; an agent
  gets NEEDS_PERSON.
  When an order fills during such a stop, the bot is not marked stopped,
  and a person decides about the position.
- The start question shows every setting of the bot and checks that
  nothing changed before it starts: LIVE or testnet, the exchange, the
  symbol, spot or futures with its leverage, the range and levels, the
  order size and the most the grid can spend, take-profit, stop-loss and
  the range exit. If the bot, its exchange or the exchange's key changed
  after you said yes, Cuwan starts nothing. `run stop` checks the same,
  and `bot edit`, `bot rm` and `secret set` of its key are refused while
  a bot is starting, running or stopping. Details:
  [SECURITY.md](SECURITY.md#what-the-question-shows).
- On macOS the question is a window, which an AI agent in a terminal
  cannot answer, unless the app the agent runs in has the Accessibility
  permission or the agent controls the screen. The window guards Cuwan's
  own program only: a program that runs as you can build its own Cuwan,
  and then the keychain window is the last stop. Every Cuwan command that opens the store reads the key,
  `bot list` as much as `run start`, and its keychain window looks the
  same. Allow a keychain window only for a command you started yourself.
- On Linux you type the yes at the terminal. An agent that runs as the
  same user can give that yes and can read the store key, so run agents
  as another user or in a container when that matters.
- The window is shown at the Mac's own screen only. Over SSH there is no
  yes, also for `run stop`, apart from a plain stop of a bot that holds no
  position. To stop a bot from afar, first turn off or
  delete its API key on the exchange's own site or app, so it can place no
  new order, then cancel its orders there; a futures position stays open
  until you close it there. With its key turned off, Cuwan cannot cancel
  anything itself: the loop at the Mac halts after six failed steps, and
  `cuwan run stop` fails, so the bot stays halted and cannot be started or
  removed. To clear it at the Mac, turn the key on
  again, or store a new key of the same account under the same name with
  `cuwan secret set` (it asks you, and says what changes), then run
  `cuwan run stop NAME`. The bot does not resume on the new key, and
  `run stop --flatten` is refused for it: close a futures position on the
  exchange.
- An exchange says where it trades: `--live` or `--testnet`. A bot on a
  futures exchange needs `bot add --leverage`, a whole number from 1 to 20.
- Cuwan refuses a key that can withdraw or transfer funds.
- Leverage is capped at 20x.
- The preventive close runs only while `cuwan run start` runs. Every 5
  seconds it reads the venue's mark price and closes the bot's own
  position once the mark has gone 95% of the way from entry to the
  liquidation price, or comes within 0.2% of entry of it, whichever comes
  first: the venue's own liquidation price, or a bound that assumes the
  largest maintenance margin. It runs before every other rule and cannot be turned
  off. A fast move can pass it between two checks, and once the loop has
  ended nothing watches the position. Spot bots stop and sell back 5% below
  their range.

| Position | Entry | Venue liquidation | Leverage | Closes at mark |
|---|---|---|---|---|
| Long | 100 | 96 | 20x | 96.2 |
| Long | 100 | none given | 20x | 97.7 |
| Short | 100 | 104 | 20x | 103.8 |
| Short | 100 | none given | 10x | 104.75 |
| Grid long filled at 95 | 95 | none given | 20x | 92.815 |

The formula and every case are in [docs/design/guard.md](docs/design/guard.md).

## Agents

Set `CUWAN_AGENT=1`. Start with `cuwan guide` and `cuwan schema`. The
audit log marks a command as an agent's only by `CUWAN_AGENT`; output that
is not a terminal is JSON too, but is not marked.
`cuwan guide install` adds the skill for Claude Code, Codex, Cursor and
Gemini CLI. Secrets print
as `[hidden]` / `[secret:NAME]`. See [AGENTS.md](AGENTS.md) and
[skills/cuwan/SKILL.md](skills/cuwan/SKILL.md).

## License

Cuwan is free and open source under the
[GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0). You can use it
for any purpose, at home or at work. If you change Cuwan and give it to
others, or let them use it over a network, you must share the source code
of your version under the same license.

Want to build Cuwan into a closed-source product, or does your company
not allow AGPL software? A [commercial license](COMMERCIAL_LICENSE.md) is
available. Contributors sign a short
[Contributor License Agreement](CLA.md) in each pull request.

Outside code that Cuwan uses or contains, and its licences, is listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

© Sugeng Agung Suganda
