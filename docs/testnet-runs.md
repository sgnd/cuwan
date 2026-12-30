# Testnet runs

Runs of Cuwan against an exchange's testnet, newest first: real requests to
the venue, no real money. Each entry says what the run showed and what it
did not.

## Binance spot, 2026-12-21

| Item | Value |
|---|---|
| Build | `main` at `7bee79b`, before v1.0.0 |
| Venue | Binance spot testnet |
| Bot | BTCUSDT, 8 levels from 44,600 to 45,400, 20 USDT per order, `--on-exit stop` |
| Length | 44 minutes, 15:42 to 16:26 UTC |

What happened:

- `run start` asked for a person's yes in the macOS window, then placed 8
  orders.
- One sell order filled and got its counter order. The price stayed inside
  the range.
- Eight steps failed: one because the request's time was more than 5
  seconds off the venue's (code -1021), seven because the testnet did not
  answer within 15 seconds, at most four in a row. The loop went on after
  each.
- The terminal was closed (SIGHUP). Cuwan halted the bot and cancelled its
  orders; the account's balances showed nothing locked afterwards.

What the run found, all fixed in v1.0.0 (see the
[changelog](../CHANGELOG.md)):

- A request more than 5 seconds off the venue's time failed.
- `cuwan orders` printed nothing when there were no open orders.
- The audit log marked a person's command as an agent's when the output was
  not a terminal.
- `run stop --flatten` refused a spot bot that had sold more than it
  bought.

What it did not cover: `run stop --flatten` on the exchange, take-profit
and stop-loss, the range exits, futures, and Hyperliquid.
