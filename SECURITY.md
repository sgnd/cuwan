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

| | macOS | Linux |
|---|---|---|
| Who can read the store key | Every read asks you in a keychain window. Never choose "Always Allow" there: cuwan reads the key through the `security` tool, so that choice lets any program that runs `security` read it without asking. | Any program that runs as you, while your keyring is unlocked. The Secret Service asks nobody. |
| So a program that runs as you, such as an AI agent | cannot open the store unless you allow the keychain read. | can read the store key, open the store and read your exchange keys. cuwan cannot stop that. Run agents as another user, or in a container without your session bus. |

## The person's yes

`cuwan run start`, `run stop`, `bot rm` and `secret rm` ask a person every
time. No flag skips the question.

| | macOS | Linux |
|---|---|---|
| Where the yes is given | A window of its own, with Cancel as the default button. It closes as a no after two minutes. | Typed at the terminal (`/dev/tty`). Stdin is never read as the answer. |
| An AI agent that drives a terminal | cannot answer the window, unless the app the agent runs in (a terminal, an editor or a desktop agent app) has the Accessibility permission (System Settings, Privacy & Security): then any program in that app can click the button. | can give the yes, like a person. |
| An AI agent that controls the screen | can click the button, like a person. | can type the yes. |
| A program that runs as you | can run its own build of cuwan, which does not ask. Then the keychain window is the only stop. Every cuwan command that opens the store reads the key, and its keychain window looks the same for each, so allow it only for a command you started yourself. | can give the yes and can read the store key (see the table above). Run agents as another user, or in a container without your session bus, when that matters. |
| No window or no terminal | Nothing is done. Over SSH the answer is NEEDS_PERSON. If the window cannot be shown, cuwan says so, apart from a person's no. | Nothing is done. |

An agent that sets `CUWAN_AGENT=1`, or whose output is not a terminal, gets
NEEDS_PERSON with the command before any question is asked.
