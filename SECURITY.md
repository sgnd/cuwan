# Security

Cuwan holds exchange API keys, DEX wallet keys, and bot state under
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

- Reading a stored secret without a human approving it (JSON output, errors,
  logs), beyond the limits in the tables below.
- An AI agent seeing secret values that should stay `[hidden]` / `secret:NAME`.
- Tampering with `~/.cuwan/store.sealed` that goes unnoticed, beyond the
  limit under "Local store".
- Live trading with a withdrawal-capable API key when the venue can detect it.
- `install.sh` installing a file that the release's signed `checksums.txt`
  does not name, or a release not signed with the project's key.

## Least-privilege keys

- Store every venue credential as `secret:NAME` via `cuwan secret set`,
  never on argv. Agent output shows `[hidden]` / `[secret:NAME]` only.
- **Binance (native live):** create an API key with spot and/or futures
  trading only. Disable withdrawals, internal transfer and universal
  transfer; Cuwan refuses a live key that has any of them. Prefer IP allowlists.
- **Hyperliquid (works on testnet; mainnet Coming soon):** use an API wallet
  of your account; Cuwan refuses the account's own key. Store it as
  `ACCOUNT_ADDRESS:API_WALLET_PRIVATE_KEY`, kept only in the sealed store.

## Local store

Home is mode `0700`. The sealed store file `store.sealed` is `0600`. Its key
is kept in the macOS keychain or the Linux Secret Service; Cuwan has no key
file and no passphrase option. There is no sync daemon in the OSS CLI.

The store is sealed with AES-256-GCM, so an edited file does not open.
Every save also raises a generation number sealed into the file, so a file
whose generation was changed does not open either. The limit: a program that can write the folder can put
back a whole older copy of `store.sealed`, and that copy opens unnoticed.

| | macOS | Linux |
|---|---|---|
| Who can read the store key | Every read asks you in a keychain window. Never choose "Always Allow" there: Cuwan reads the key through the `security` tool, so that choice lets any program that runs `security` read it without asking. | Any program that runs as you, while your keyring is unlocked. The Secret Service asks nobody. |
| So a program that runs as you, such as an AI agent | cannot open the store unless you allow the keychain read. | can read the store key, open the store and read your exchange keys. Cuwan cannot stop that. Run agents as another user, or in a container without your session bus. |

## The person's yes

`cuwan run start`, `run stop`, `bot rm` and `secret rm` ask a person every
time, and so does `secret set` of a key that a bot trades
with while it is not stopped. No flag skips the question.

One stop asks no one, also an agent or a script: `run stop` without
`--flatten` of a bot whose run holds no position. It cancels the bot's own
orders, by the client order IDs recorded in this Cuwan folder, never every
order on the symbol or the account, and marks the bot stopped. A bot of
another Cuwan folder, on this or another machine, is not in this store, so
it cannot be stopped from here.

Cuwan decides "holds no position" from the fills the run recorded, the
same net that the preventive close and `--flatten` use, and from a read of
each order the run records as open on the exchange, which finds a fill
the run has not recorded yet. An order whose fill is not known yet
(pending or unknown), and a read that fails, count as a position. With a
position the stop asks, and says that the position stays open on the
exchange and Cuwan no longer runs the preventive close. Under the bot's
lock the stop looks again: when the loop filled an order in between, it
stops there with NEEDS_PERSON. The loop's halt has then cancelled the
bot's orders and ended the loop, so the position stays unwatched until a
person acts: `cuwan run stop NAME --flatten`, or a close on the exchange.
After its own cancels the stop looks once more. When an order filled right
before its cancel, the bot is not marked stopped, and the answer is the
same.

A position opened outside Cuwan on the same symbol (by hand, or by
another program on the same account) is not counted, the same as with
`--flatten` and the preventive close: Cuwan counts only the fills of the
bot's own orders.

| An agent or a script | can | cannot |
|---|---|---|
| without a person | stop a bot of this Cuwan folder that holds no position, and cancel its orders (`run stop`); read; `run start --dry-run` | stop a bot that holds a position, close a position (`run stop --flatten`), start a live run, remove a bot, remove a secret, replace the key a bot that is not stopped trades with |

The worst case of a plain stop without a person is a bot with no position
stopped against the person's wish: its orders are gone and it trades no
more until a person starts it. The preventive close runs only inside the
live loop, which is why a stop that would leave a position unwatched asks.
A signal to the loop, which any program that runs as you can already
send, still halts a bot with its position open.

| | macOS | Linux |
|---|---|---|
| Where the yes is given | A window of its own, with Cancel as the default button. It closes as a no after two minutes. | Typed at the terminal (`/dev/tty`). Stdin is never read as the answer. |
| An AI agent that drives a terminal | cannot answer the window, unless the app the agent runs in (a terminal, an editor or a desktop agent app) has the Accessibility permission (System Settings, Privacy & Security): then any program in that app can click the button. | can give the yes, like a person. |
| An AI agent that controls the screen | can click the button, like a person. | can type the yes. |
| A program that runs as you | can run its own build of Cuwan, which does not ask. Then the keychain window is the only stop. Every Cuwan command that opens the store reads the key, and its keychain window looks the same for each, so allow it only for a command you started yourself. | can give the yes and can read the store key (see the table above). Run agents as another user, or in a container without your session bus, when that matters. |
| No window or no terminal | Nothing is done. Over SSH the answer is NEEDS_PERSON. If the window cannot be shown, Cuwan says so, apart from a person's no. | Nothing is done. |

An agent that sets `CUWAN_AGENT=1`, and any program whose Cuwan output is
not a terminal, gets NEEDS_PERSON with the command and the question before
any question is asked. The audit log marks a command as an agent's only by
`CUWAN_AGENT`.

### What the question shows

The start question shows every setting of the bot and checks that nothing
changed before it starts. It is the same text at the terminal, in the
window and in NEEDS_PERSON.

| Question | It shows |
|---|---|
| `run start` | LIVE (real money) or TESTNET, in words; the exchange, its venue and market; the symbol; spot, or futures with its leverage; the range and the levels; the order size and the most the grid can spend; take-profit; stop-loss; what happens when the price leaves the range; the price now |
| `run start` of a run that is on the exchange | the same, and that it resumes that run, with its number of orders; for a `trail` run, the range the run trades |
| `run stop`, `run stop --flatten` | the same settings, the number of orders it cancels, and with `--flatten` that it closes the bot's position at the market price; without it, that the position stays open on the exchange and Cuwan no longer runs the preventive close |
| `secret set` of a key that a bot trades with while it is not stopped | the bot's settings, that the account behind its exchange changes, and what the run can still do |

- Before the first order, the start reads the bot, its exchange and the
  exchange's key again and compares them with what the question showed.
  The key is compared by a fingerprint, never by its value. When anything
  differs (a setting, the exchange, the exchange added again, its key
  replaced), the start places and cancels nothing and says so; run it
  again to see the new question.
- After the yes, the start reads the price again. When it moved more than
  one grid level, Cuwan asks again with the new price; the grid is split
  at the price the person saw.
- `run stop` first ends the bot's live loop, if one runs: the loop halts
  and cancels the bot's orders with the key it started with. Then, under
  the bot's lock, the stop checks the same as the start before it cancels
  or closes anything itself.
- A run keeps the fingerprint of what it started with. A resume of a run
  whose bot or key is no longer the one it started with is refused, and so
  is `run stop --flatten`; `run stop` without `--flatten` warns in its
  question, or in its answer when it asks no one.
- While a bot is starting, running or stopping, `bot edit` and `bot rm`
  are refused, and so is `secret set` of its exchange's key.
- While a bot is not stopped, `secret set` of its exchange's key asks a
  person, as `run stop` does, and says what changes. The run keeps the
  record of the key it started with, so it does not resume on the new key
  and `run stop --flatten` is refused; `run stop` cancels the bot's orders
  with the new key and clears the bot. Putting back the key the run
  started with asks nothing.
- Names of bots, exchanges and secrets, and symbols, may not hold control
  characters, line breaks or bidi marks. The command in NEEDS_PERSON
  quotes a name the shell would read another way.

## What ends a live loop

`cuwan run start` runs the live loop in the foreground. These end it:

| What ends it | Who can cause it | What is left on the exchange |
|---|---|---|
| The preventive close, a range exit that stops (`--on-exit stop`, `--take-profit`, `--stop-loss`), or a spot `trail` that would move the range more than one range width down | the bot | nothing of the bot's: its orders are cancelled and its position closed |
| Six failed steps in a row (the exchange or the Cuwan folder fails), or a close that fails | the bot | its orders are cancelled where the exchange answers within 30 seconds; its position stays open, or after a close that failed may be closed in full or in part, so check it on the exchange; the bot is halted (when the Cuwan folder cannot be written, see below) |
| The grid cannot be placed, a resume fails, or an audit entry cannot be written once the grid is placed or the run resumed | the exchange, or the Cuwan folder | the same: its orders are cancelled where the exchange answers within 30 seconds; its position stays open; the bot is halted (when the Cuwan folder cannot be written, see below) |
| SIGINT (Ctrl-C), SIGHUP (a closed terminal) or SIGTERM (the system stopping the process), from the moment `run start` holds the bot's lock, also while it places the grid or resumes | a person, and any program that runs as you | its orders are cancelled where the exchange answers within 30 seconds; its position stays open; the bot is halted |
| `cuwan run stop` | for a bot that holds no position, anyone who runs Cuwan as you, with no question; otherwise, and with `--flatten`, a person who says yes | it sends SIGTERM to the loop, as above, also while `run start` places the grid or resumes, then cancels what is left and marks the bot stopped; with `--flatten` it also closes the bot's own position (when Cuwan cannot save to its folder, see below) |
| SIGKILL (`kill -9`), a signal Cuwan does not catch such as SIGQUIT (`Ctrl-\`), a crash, a computer that loses power | anything | its orders stay on the exchange and nothing watches them; `cuwan run start` resumes the run |

- A cancel that fails does not stop the others. The halt reason and its
  alert name every order that was not cancelled; check those on the
  exchange.
- When the Cuwan folder cannot be written (a full disk, a folder made
  read-only), a halt still sends every cancel, but cannot record the
  cancels or the halted status. The alert says so, `cuwan run status` may
  still show the bot running, and you check the bot's orders and position
  on the exchange.
- `cuwan run stop` does the same when Cuwan can open its folder but its
  saves fail (a full disk, say): it sends every cancel, also for an order
  still pending, and names the orders it cancelled, those it did not and
  those the exchange did not find. It cannot record the stop, so `cuwan run
  status` may still show the bot running. With `--flatten` it does not
  close the position, because Cuwan records a close order before it sends
  it; close the position on the exchange.
- When the Cuwan folder cannot be opened for writing at all (a file system
  mounted read-only, say), `cuwan run stop` stops at opening it and sends
  nothing: no cancel, and no signal to the loop. Cancel the bot's orders,
  and close its position if you want it closed, on the exchange's site or
  app. A loop that is still running sends no new order it cannot save
  first, and halts once six steps in a row fail (the table above). The
  preventive close is such an order: it is not sent, and the bot halts
  with the position open.
- A program that runs as you can send a signal, as it can end any of your
  programs. Closing the position is not part of it: that is `cuwan run stop
  --flatten`, which asks a person (the table under "The person's yes" says
  what that question stops).
- Once the loop has ended, nothing watches the position, so the preventive
  close does not run. Close it with `cuwan run stop NAME --flatten`, or on
  the exchange.
- A halted bot does not start again until someone runs `cuwan run stop
  NAME`. After `kill -9`, a crash or a power loss, `cuwan run start`
  resumes the same run by client order ID, and `cuwan run stop` cancels.

## Check a release

Releases are signed, from the first release on. The
[release workflow](.github/workflows/release.yml) signs `checksums.txt`
with the project's Ed25519 key and publishes the signature as
`checksums.txt.sig`. `checksums.txt` lists every archive and `install.sh`,
and its first line names the version. The workflow also stores build
provenance for every archive.

[`install.sh`](install.sh) refuses a release whose signature does not match
the public key on its `KEYS="..."` line, or whose `checksums.txt` names
another version than the one asked for, and then checks the archive
against `checksums.txt`. Without `CUWAN_VERSION` it looks up the tag of the
newest release once, takes every file from that tag, and requires
`checksums.txt` to name that tag. While the `KEYS` line holds no key, it
installs nothing; without `sha256sum` or `shasum` it installs nothing
either.

To check a download by hand (OpenSSL 3; the `openssl` of macOS is
LibreSSL, which cannot check Ed25519, so use Homebrew's), download
`checksums.txt`, `checksums.txt.sig` and your archive from the release
page, and `install.sh` from this repository, then:

```bash
# 1. the signature, with the first key on the KEYS line of install.sh
KEY=$(sed -n 's/^KEYS="\([^ "]*\).*"$/\1/p' install.sh)
printf '%s\n' '-----BEGIN PUBLIC KEY-----' "MCowBQYDK2VwAyEA$KEY" '-----END PUBLIC KEY-----' >cuwan-release.pem
head -n 1 checksums.txt.sig | openssl base64 -d -A >checksums.txt.sig.bin
openssl pkeyutl -verify -pubin -inkey cuwan-release.pem -rawin -in checksums.txt -sigfile checksums.txt.sig.bin
# 2. the version: the first line reads "cuwan-release vX.Y.Z YYYY-MM-DD"
head -n 1 checksums.txt
# 3. the archive (on macOS: shasum -a 256 -c -)
grep ' cuwan_linux_amd64.tar.gz$' checksums.txt | sha256sum -c -
# 4. the build provenance: built by this repository's release workflow
gh attestation verify cuwan_linux_amd64.tar.gz --repo sgnd/cuwan
```

Step 1 prints `Signature Verified Successfully`. Take `install.sh` from
this repository, not from a copy someone sent you: the key on its `KEYS`
line is what the signature is checked against. While the key is changed,
`checksums.txt.sig` holds two lines and `KEYS` two keys; one pair must
verify.
