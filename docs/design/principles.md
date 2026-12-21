# Design principles

1. **Local-first.** Runtime is this CLI on the user's machine. No dependency on `efolusi.com`.
2. **Secrets never leak.** Vault values are double-sealed; agent JSON shows `[hidden]` / `[secret:NAME]`.
3. **Safe by default.** Live start, stop, flatten and removals need a person's yes, every time: a window on macOS, the terminal on Linux. Futures: 20x hard cap + ~5% preventive close (no disable).
4. **Dual UX.** Humans may be prompted; agents (`CUWAN_AGENT=1`) never are. Missing input is an error.
5. **Noun verb.** `cuwan <noun> <verb> …` (exchange add, bot list, run start).
6. **Pure Go.** `CGO_ENABLED=0`, single static binary.
