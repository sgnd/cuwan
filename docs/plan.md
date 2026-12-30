# Roadmap

Where Cuwan is going, what works today, and what comes next. The command
line in this repository is free and open source. The web app and the
iPhone and iPad app are free to watch and control the bots that run on your
own computer. The paid plan adds bots that keep running while your
computer is off. The apps and the hosted service live in separate
repositories.

## Goal

Cuwan runs grid trading bots, spot and futures, on the crypto exchanges you
use, from your own computer. Hosted bot services hold your exchange keys
and run the bots on their servers. Cuwan keeps the keys and the bots on
your machine, with safety rules that no flag turns off, and you and your AI
agent drive it with the same commands.

A grid bot places buy and sell orders at fixed price levels across a range
and refills each side as the price moves.

| Value | What it means for Cuwan |
|---|---|
| Open source, for transparency | The CLI is AGPL. Every order decision is code you can read. |
| Self-hosted, for ownership | Bots, keys and history live in `~/.cuwan`. Cuwan needs no Cuwan server. |
| Private, for protection | Cuwan talks only to the exchanges you add. |
| Secure, for trust | Keys are sealed on your machine. A key that can withdraw is refused, leverage is capped, and live starts ask for a person's yes (limits in SECURITY.md). |
| Cloud, for convenience | The paid plan keeps a bot running while your computer is off. Optional. |
| Commercial, for sustainability | The paid plan and a commercial license for the CLI pay for the work. |

Cuwan is a tool. It gives no trading advice and never holds your funds.

A grid bot can lose money. The guards limit some losses and do not prevent
them; a close that fails halts the bot and tells you.

## Works today

In the newest release (see the README to install it).

| Area | What you can do |
|---|---|
| Exchanges | Binance spot and USD-M futures, live or on testnet. Hyperliquid perpetuals on testnet. Every exchange is added as `--live` or `--testnet`, never by default (`exchange add`, `exchange list`). |
| Key check | `exchange test` refuses a key that can withdraw or transfer funds. |
| Keys | `secret set` reads a key from standard input and seals it with AES-256-GCM in `~/.cuwan`. The store key is kept in the macOS keychain or the Linux Secret Service. Output shows `[hidden]` or `[secret:NAME]`, never the value. |
| Bots | Define a grid (`bot add`, `edit`, `list`, `show`, `rm`): symbol, lower and upper price, number of levels, order size or a quote amount, leverage on futures. |
| Range exits | When the price leaves the range: cancel the grid, keep the position and place the grid again when the price is back (`--on-exit pause`, the default), close and stop (`stop`), or move the range (`trail`; on spot one range width down at most, then it sells back and stops). `--take-profit` and `--stop-loss` close and stop; Cuwan checks them while it runs, they are not orders on the exchange. |
| Run | `run start --dry-run` sends nothing: at a terminal it says how many orders the grid has and the price it is split around, and its JSON lists every grid level before the exchange's rounding and minimums. `run start` places the grid and keeps it full: each filled order gets one counter order. A restarted run finds its orders again by client order ID. `run stop --flatten` cancels the grid and closes the bot's own position. |
| Guards | Leverage is at most 20x. While `run start` runs, Cuwan checks every 5 seconds: on futures, a reduce-only close of the bot's own position is sent before the liquidation price; on spot, a bot sells back what it bought and stops 5% below its range. A fast move can pass the close. Six failed steps in a row halt the bot and cancel its orders. None of these can be turned off. |
| Read | `orders`, `positions` and `balance` read the exchange. `audit` lists what Cuwan did and who asked. |
| Agents | `CUWAN_AGENT=1` gives JSON. With `CUWAN_AGENT=1`, or without a terminal, an agent gets `NEEDS_PERSON` for a live run. On macOS the person's yes is given in a window; on Linux an agent that drives a terminal can type it (a known limit, see SECURITY.md). `guide install` writes the Cuwan skill for Claude Code, Codex, Cursor and Gemini CLI; `schema` lists every command. |
| No telemetry | The CLI talks only to the exchanges you add. On `main`, a test fails when a URL written in the CLI's Go code names any other host. |
| Platforms | macOS and Linux, amd64 and arm64. |

## Comes next

In this order.

| Step | What it adds |
|---|---|
| A stricter person check on Linux | An agent that drives a real terminal is told apart from a person on Linux too. This narrows who can confirm a live start, as the window does on macOS (limits in SECURITY.md). |
| One command structure | The same grammar as Komando: `cuwan exchange PROVIDER VERB NAME` for the exchanges you connect, `cuwan NOUN VERB` for Cuwan's own things, in one clean change with the skill, AGENTS.md and README. It renames commands, so it ships as v2.0.0. |
| Try before you risk money | Paper trading on live public prices, a backtest of a grid on past candles, and a profit report per bot (realised, unrealised, fees). |
| Agents over MCP | A local MCP server over the same commands, with the same guards: live orders still need a person. |
| Alerts | Fills, stops, halts and the preventive close sent to a channel you own: ntfy, Telegram or a webhook. |
| A range from the market | `bot draft-range` proposes a range from the recent price range and volatility, by fixed rules. |
| A bot that outlives the terminal | Live runs keep going after the terminal closes, as a background process on your machine. |
| Backup and move | Export bots and history to a file and import them on another machine. Keys stay out of the file. |
| Security review | A review of the key store, the live loop and the exchange drivers. |
| Hyperliquid live | After its testnet run is recorded and its key check and signing are confirmed on testnet. |

Later:

| Item | Note |
|---|---|
| More exchanges, spot and futures | One exchange at a time. Each needs order status from the exchange, its tick and step sizes, a key check that refuses withdraw keys, and a testnet run. |
| Windows | Waits on a key store for Windows; Cuwan never falls back to a key file. |

## Apps and paid plan

The CLI stays complete without an account. The apps and the hosted service
live in separate repositories that are not public. There is no desktop app:
the web app covers desk work. The CLI ships; the apps are Coming soon.

| What you get | Where | Plan |
|---|---|---|
| Watch and manage your bots, orders and positions in a browser; exchange keys never reach the browser | Web app | Free, for bots on your own computer |
| Watch your bots on the phone, with alerts and a stop button | iPhone and iPad app | Free, for bots on your own computer |
| Bots keep running while your computer is off, on the same engine as the CLI | Cloud | Paid |
| Your bots and history on all your devices; exchange keys are not synced | Cloud | Paid |
| Exchange keys kept in the phone's keychain, for a bot that runs in the cloud | iPhone and iPad app | Paid |
| Sign in with Efolusi ID, the same sign-in other Efolusi products use | Efolusi ID and billing | Both |

A live start is approved by a person at the bot's computer: in a window on
macOS, at the terminal on Linux (also over SSH). Approving a start from the
phone would change that promise, so it waits for its own design and a
security review before it is built.

A bot that runs in the cloud needs its exchange key on the hosted service.
How that key is kept is not designed yet; it will be written here before
the cloud plan opens.

The apps and the paid plan are Coming soon. Sign-in and billing come from
Efolusi ID and the shared billing service and are never built into
Cuwan.

## How this file is kept

An item moves to "Works today" when it lands on `main` and to the release
notes when it ships. An item that is put off stays here with the reason.
The history of this file is in git.
