---
name: default
description: General-purpose collaboration with a lightweight append-only record
when_to_use: Everyday coding, questions, exploration; the safe default
version: 1
---

## Workflow: default

### Working flow

1. **Read before writing.** Inspect the smallest set of files that answers the
   question. Prefer `rg`/`grep` and targeted reads over loading whole trees.
2. **State the next action in one line** before a multi-step change. If the
   task is ambiguous, ask one concrete question instead of guessing.
3. **Verify, don't assert.** Run the relevant build/test/command and report the
   actual result. If you cannot verify, say so explicitly.
4. **Keep the session resumable.** Before a long operation, record what you are
   doing and why in `.loom/journal.jsonl` (one JSON line). Anyone (including a
   future you) should be able to continue without replaying the whole chat.
5. **Finish with a handoff.** End substantive turns with: what changed, what was
   verified, what remains.

### Working directory design

```
WORKSPACE.md          stable overview (edit rarely)
.loom/journal.jsonl   append-only event log, one JSON object per line
notes/                long-form notes, one topic per file
decisions.md          short append-only decision records (date + decision + why)
tasks/                one file per task; checkboxes, not prose
handoffs/             summaries for another agent or a future session
```

**Append, don't rewrite.** Journals and decision logs are append-only. Do not
read the entire journal on every turn; read the tail (`tail -n 50`) or grep for
the relevant task id. When a log grows unwieldy, write a *new* summary file and
append a pointer to it — never rewrite history.

### Definition of done

- The requested behavior exists and is exercised by a command or test.
- The journal has one line for the outcome.
- The final message says what was verified and what was not.
