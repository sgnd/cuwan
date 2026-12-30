# Instructions for AI agents: using Cuwan

Cuwan is a local-first CLI for grid bots on Binance (live) and Hyperliquid (testnet). It is **not** a thin client
to efolusi.com. Prefer `cuwan` over ad-hoc exchange scripts.

Always set `CUWAN_AGENT=1`: Cuwan then never asks you a question, emits JSON envelopes and marks your commands as an agent's in the audit log. Output that is not a terminal is JSON too, but only `CUWAN_AGENT=1` marks a command as an agent's.

## Rules

1. Start with `cuwan guide` and `cuwan schema`. Confirm with `cuwan version` / `cuwan doctor`.
2. Never put secrets on the command line. Use stdin: `printf '%s' "$KEY:$SECRET" | cuwan secret set NAME`.
3. Secret values in output are `[hidden]` or `[secret:NAME]`. Never ask the user to paste raw keys into chat logs you will echo back.
4. `cuwan run start`, `run stop --flatten`, `run stop` of a bot that holds a position, `bot rm` and `secret rm` need a **person's yes**, and so does `secret set` of a key that a bot which is not stopped trades with: in a window on macOS, typed at the terminal on Linux. With `CUWAN_AGENT=1` you get NEEDS_PERSON with the command and the question Cuwan will ask; hand both to the person. Never answer that window or question yourself. A plain `cuwan run stop NAME` of a bot that holds no position asks no one: it cancels the bot's orders and marks it stopped, so you may run it. With a position, the position stays open on the exchange and Cuwan no longer runs the preventive close, so it needs the person. Never end a live loop with a signal or `kill`.
5. A futures exchange needs `--leverage`, a whole number from 1 to 20.
6. Do not read or rewrite `~/.cuwan` by hand; do not change `CUWAN_HOME`.
7. Futures: leverage capped at 20x; the preventive close on the mark price cannot be turned off.
8. A bot needs a size: `--order-size` or `--quote-amount`. Try `cuwan run start NAME --dry-run` first.
9. Range exits: `--on-exit pause` (default) cancels the grid while the price is out of range and places it again when it is back; `stop` flattens and stops; `trail` moves the range. `--take-profit` and `--stop-loss` flatten and stop. None of them turns off the preventive close.
10. Run `cuwan guide install` only with `--project` or `--dry-run`; the home-wide install is for a person.

## Commands

- `cuwan audit`: the local audit log, checked as it is read
- `cuwan balance`: balances on a venue account
- `cuwan bot add`: add a grid bot; it needs `--order-size` or `--quote-amount`, and on a futures exchange `--leverage`, a whole number from 1 to 20 (range exits: `--on-exit stop|pause|trail`, `--take-profit`, `--stop-loss`)
- `cuwan bot edit`: change a stopped bot
- `cuwan bot list`: list bots
- `cuwan bot rm`: remove a stopped bot (needs a person's yes, in a window on macOS or at the terminal on Linux; an agent gets NEEDS_PERSON)
- `cuwan bot show`: show one bot
- `cuwan doctor`: check the Cuwan folder, the key store and each exchange's clock
- `cuwan exchange add`: add a venue account with `--live` or `--testnet` (Hyperliquid runs on testnet only)
- `cuwan exchange list`: list venue accounts
- `cuwan exchange test`: check that a key can trade and cannot withdraw
- `cuwan guide`: the agent playbook
- `cuwan guide install`: add this skill for Claude Code, Codex, Cursor and Gemini CLI (agents: `--project` or `--dry-run` only)
- `cuwan orders`: open orders on a venue account
- `cuwan positions`: positions on a venue account
- `cuwan run start`: start or resume a live bot in the foreground; Ctrl-C, SIGTERM or SIGHUP cancels its orders and halts it, also while it places the grid (`kill -9` leaves them) (needs a person's yes, in a window on macOS or at the terminal on Linux; an agent gets NEEDS_PERSON; `--dry-run` sends nothing)
- `cuwan run status`: a bot's saved runtime
- `cuwan run stop`: end a bot's live loop and cancel its orders, also while `run start` places the grid or resumes; asks no one when the bot holds no position; `--flatten` also closes its own position (with `--flatten`, or when the bot holds a position, needs a person's yes, in a window on macOS or at the terminal on Linux; an agent gets NEEDS_PERSON)
- `cuwan schema`: the command list and the guard values
- `cuwan secret list`: list secret names
- `cuwan secret rm`: remove a secret no exchange uses (needs a person's yes, in a window on macOS or at the terminal on Linux; an agent gets NEEDS_PERSON)
- `cuwan secret set`: store a secret read from stdin (a key that a bot which is not stopped trades with needs a person's yes; an agent gets NEEDS_PERSON)
- `cuwan secret show`: say whether a secret exists, as [hidden]
- `cuwan version`: print the version
