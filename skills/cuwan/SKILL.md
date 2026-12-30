---
name: cuwan
description: Local grid trading CLI for crypto exchanges (live on Binance; Hyperliquid on testnet). Use when running or configuring Cuwan bots, secrets, or exchanges from an agent.
---

# Cuwan

## Setup

```bash
export CUWAN_AGENT=1
cuwan doctor
cuwan guide
cuwan schema
cuwan bot add --help   # any command: its usage line, nothing runs
```

With `CUWAN_AGENT=1` Cuwan emits JSON, never asks, and the audit log marks
the command as an agent's. Output that is not a terminal is JSON too, but
is not marked. This is on purpose, for agents and scripts: then every
answer, errors too, is one JSON envelope on stdout, so read stdout and
check `ok`. At a terminal, errors go to stderr.

Cuwan keeps its store key in the macOS keychain or the Linux Secret
Service, never in a file. Without one (a Linux server or CI box with no
Secret Service) `exchange list`, `bot list`, `secret list` and `audit`
answer an empty list, and the first write fails, keeping nothing.

## Secrets

```bash
printf '%s' "$API_KEY:$API_SECRET" | cuwan secret set binance-main
# output: [secret:binance-main] = [hidden]
```

## Exchange and bot

```bash
cuwan exchange add binance --venue binance --market usdm --secret binance-main --testnet
cuwan exchange test binance               # can trade, cannot withdraw
cuwan bot add btc-grid --exchange binance --symbol BTCUSDT --lower 90000 --upper 110000 --levels 10 --order-size 0.001 --leverage 3
cuwan run start btc-grid --dry-run        # always allowed; sends nothing
```

## Live (a person's yes)

Starting, stopping and removing need a person's yes. With `CUWAN_AGENT=1`
Cuwan answers NEEDS_PERSON with the command and the question it will ask.
Show both to the person; they run it and say yes: in Cuwan's window on
macOS, at their terminal on Linux. Never answer that window or question
yourself. One stop asks no one: `cuwan run stop NAME` of a bot that holds
no position cancels its orders and marks it stopped, so you may run it.
When the bot holds a position you get NEEDS_PERSON, because the position stays open on the exchange and Cuwan no longer runs the preventive close.
Never end a live loop with a signal or `kill`.

```bash
cuwan run start btc-grid                  # the person runs it; cuwan asks them
cuwan bot edit btc-grid --on-exit trail --take-profit 120000 --stop-loss 85000   # only while stopped
cuwan run stop btc-grid                   # asks no one when the bot holds no position
cuwan run stop btc-grid --flatten         # the person runs it; closes the bot's own position
```

## Commands

- `cuwan audit`: the log of every change Cuwan made here, newest last; each entry is chained to the one before, so an edited log is refused when read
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

## Guardrails

- Max leverage: 20x (clamped; no disable)
- Preventive close on the mark price, before the liquidation price (docs/design/guard.md); no switch
- Cuwan never prints a secret value (`[hidden]` / `[secret:NAME]`)
