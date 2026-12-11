# Evolution log

Append-only. One entry per RSI write run; the human reviews and merges the branch.

<!--
Format produced by `loom rsi evolve` (do not rewrite earlier entries):

## YYYY-MM-DD HH:MM — rsi/YYYYMMDD-HHMMSS

- session: `<session-id>`
- proposal: `docs/rsi/proposals/<file>.md`
- build: pass | FAIL
- test: pass | FAIL
- failing output (tail): (only on failure)
- status: awaiting human review (not committed, not merged)

After review, append a human decision line rather than editing the entry:

- reviewed by <name>: merged as <commit> | abandoned — <one-line reason>
-->
