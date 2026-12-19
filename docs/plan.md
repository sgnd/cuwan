# Roadmap

Where cuwan is going, what works today, and what comes next. The command
line in this repository is free and open source. The paid plan adds the
web app, the iPhone and iPad app and the hosted service, which live in
separate repositories.

## Goal

cuwan runs grid trading bots, spot and futures, on the crypto exchanges you
use, from your own computer. Hosted bot services hold your exchange keys
and run the bots on their servers. cuwan keeps the keys and the bots on
your machine, with safety rules that no flag turns off, and you and your AI
agent drive it with the same commands.

A grid bot places buy and sell orders at fixed price levels across a range
and refills each side as the price moves.

| Value | What it means for cuwan |
|---|---|
| Open source, for transparency | The CLI is AGPL. Every order decision is code you can read; there is no hidden engine. |
| Self-hosted, for ownership | Bots, keys and history live in `~/.cuwan`. cuwan needs no cuwan server. |
| Private, for protection | cuwan talks only to the exchanges you add. |
| Secure, for trust | Keys are sealed on your machine. A key that can withdraw is refused, leverage is capped, and live orders need a person. |
| Cloud, for convenience | The paid plan keeps a bot running while your computer is off. Optional. |
| Commercial, for sustainability | The paid plan and a commercial licence for the CLI pay for the work. |

cuwan is a tool. It gives no trading advice and never holds your funds.

## Works today

On `main`. There is no release yet: build it from source (see the README).

| Area | What you can do |
|---|---|
| Exchanges | Binance spot and USD-M futures, live or on testnet. Hyperliquid perpetuals on testnet. Every exchange is added as `--live` or `--testnet`, never by default (`exchange add`, `exchange list`). |
| Key check | `exchange test` refuses a key that can withdraw or transfer funds. |
| Keys | `secret set` reads a key from standard input and seals it with AES-256-GCM in `~/.cuwan`. The store key is kept in the macOS keychain or the Linux Secret Service. Output shows `[secret:NAME]`, never the value. |
| Bots | Define a grid (`bot add`, `edit`, `list`, `show`, `rm`): symbol, lower and upper price, number of levels, order size or a quote amount, leverage on futures. |
| Range exits | When the price leaves the range: wait (`--on-exit pause`, the default), close and stop (`stop`), or move the range (`trail`). `--take-profit` and `--stop-loss` close and stop. |
| Run | `run start --dry-run` shows every order and sends nothing. `run start` places the grid and keeps it full: each filled order gets one counter order. A restarted run finds its orders again by client order ID. `run stop --flatten` cancels the grid and closes the bot's own position. |
| Guards | Leverage is at most 20x. On futures, a reduce-only close fires before the liquidation price; on spot, a bot stops 5% below its range. Six failed steps in a row halt the bot and cancel its orders. None of these can be turned off. |
| Read | `orders`, `positions` and `balance` read the exchange. `audit` lists what cuwan did and who asked. |
| Agents | `CUWAN_AGENT=1` gives JSON. An agent never starts a live run: it gets `NEEDS_PERSON`. `guide install` writes the cuwan skill for Claude Code, Codex, Cursor and Gemini CLI; `schema` lists every command. |
| Platforms | macOS and Linux, amd64 and arm64. |

## Comes next

In this order.

| Step | What it adds |
|---|---|
| First release | A recorded testnet run on Binance, then the first tagged release, so `install.sh` works. Signed checksums that `install.sh` verifies, as komando does. |
| One command structure | The same grammar as komando: `cuwan exchange PROVIDER VERB NAME` for the exchanges you connect, `cuwan NOUN VERB` for cuwan's own things, in one clean change with the skill, AGENTS.md and README. |
| Try before you risk money | Paper trading on live public prices, a backtest of a grid on past candles, and a profit report per bot (realised, unrealised, fees). |
| Agents over MCP | A local MCP server over the same commands, with the same guards: live orders still need a person. |
| Alerts | Fills, stops, halts and the protective close sent to a channel you own: ntfy, Telegram or a webhook. |
| A range from the market | `bot draft-range` proposes a range from the recent price range and volatility, by fixed rules. |
| A bot that outlives the terminal | Live runs keep going after the terminal closes, as a background process on your machine. |
| Backup and move | Export bots and history to a file and import them on another machine. Keys stay out of the file. |
| Hyperliquid live | After its testnet run is recorded. |

Later:

| Item | Note |
|---|---|
| More exchanges, spot and futures | One exchange at a time. Each needs order status from the exchange, its tick and step sizes, a key check that refuses withdraw keys, and a testnet run. |
| Windows | Waits on a key store for Windows; cuwan never falls back to a key file. |

## Paid plan

The CLI stays complete without an account. The paid plan adds what needs a
server or a phone. It lives in `efolusi/cuwan-cloud` (the hosted service
and the web app) and `efolusi/cuwan-apps` (iPhone and iPad). There is no
desktop app: the web app covers desk work. It starts after the first
release of the CLI.

| What you get | Where |
|---|---|
| Bots keep running while your computer is off, on the same engine as the CLI | Cloud |
| Manage bots and positions in a browser; exchange keys never reach the browser | Web app |
| Alerts on the phone and a stop button | iPhone and iPad app |
| Exchange keys kept in the phone's keychain | iPhone and iPad app |
| Approve a live start from the phone | iPhone and iPad app |
| Your bots and history on all your devices; exchange keys are not synced | Cloud |
| Sign in with your Efolusi account, the same one other Efolusi products use | Efolusi account and billing |

None of the paid plan is built yet. Login and billing come from the shared
Efolusi account and billing service and are never built into cuwan.

## How this file is kept

An item moves to "Works today" when it lands on `main` and to the release
notes when it ships. An item that is put off stays here with the reason.
The history of this file is in git.
