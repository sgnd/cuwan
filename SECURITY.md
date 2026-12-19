# Security

cuwan holds exchange API keys, DEX wallet keys, and bot state under
`~/.cuwan`. A security bug can expose those secrets to an AI agent or
another user of the same machine.

## Report a problem

Please don't open a public issue for a security problem. Report it privately:

1. Open the [Security tab](https://github.com/sgnd/cuwan/security) of this repo.
2. Click **Report a vulnerability**.

Include what you found, how to reproduce it, and what an attacker could do.
You get an answer within a week. Once it is fixed, a new release says what
changed.

## What counts

- Reading a stored secret without a human approving it (JSON output, errors, logs).
- An AI agent seeing secret values that should stay `[hidden]` / `secret:NAME`.
- Tampering with `~/.cuwan/store.sealed` that goes unnoticed.
- Changing `CUWAN_HOME` for an agent without a person's yes.
- Live trading with a withdrawal-capable API key when the venue can detect it.

## Least-privilege keys

- Store every venue credential as `secret:NAME` via `cuwan secret set`,
  never on argv. Agent output shows `[hidden]` / `[secret:NAME]` only.
- **Binance (native live):** create an API key with spot and/or futures
  trading only. Disable withdrawals. Prefer IP allowlists.
- **Hyperliquid (testnet only):** keep the trading wallet private key only
  in the sealed store. Prefer an API wallet with limited permissions when the
  venue supports it.

## Local store

Home is mode `0700`. The sealed store file `store.sealed` is `0600`. Its key
is kept in the macOS keychain or the Linux Secret Service; cuwan has no key
file and no passphrase option. There is no sync daemon in the OSS CLI.

## Safety rules that hold for AI agents

- An AI agent cannot start, stop or remove anything: it gets NEEDS_PERSON.
  A person types the yes at their own terminal (`/dev/tty`); stdin is never
  read as the answer.
- On macOS the store key asks the person on every read. Never choose
  "Always Allow" on that keychain prompt: it would let cuwan, and anything
  that runs as cuwan, read the key without asking. On Linux the Secret
  Service hands it to any process of the user once the keyring is unlocked.
- Known limit: an agent that drives a real terminal (a pty) looks like a
  person to cuwan. Run agents without a terminal, or with `CUWAN_AGENT=1`.
