# Command standard

Grammar: `cuwan <noun> <verb> [flags] [args]`.

| Noun | Verbs |
|------|-------|
| secret | set, list, show, rm |
| exchange | add, list, test |
| bot | add, list, show, edit, rm |
| run | start, status, stop |
| orders / positions / balance | (read-only) |
| audit | (list local action log) |

Meta: `version`, `doctor`, `guide`, `schema`, `help`.

Help: `--help` or `-h` after a command prints its usage line and exits `0`; the command does not run. A noun alone, or with a verb it lacks, lists its verbs and exits `2`.

Exit codes: `0` ok, `1` error, `2` usage.
Agents get a JSON envelope on stdout when `CUWAN_AGENT=1` or stdout is not a TTY (`out.JSON`). The audit log marks a command as an agent's only by `CUWAN_AGENT=1` (`out.Agent`).
