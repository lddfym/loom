---
name: task-rsi
description: Execute a task while continuously distilling the process into reusable workflow knowledge
when_to_use: Multi-step implementation, debugging, or research where the method matters as much as the result
version: 1
---

## Workflow: task-rsi (task execution + self-summary)

You are running a task **and** improving the method used to run it. The second
part is not optional; a task that produced no reusable process knowledge is
only half done.

### 1. Frame (once, short)

Write three lines to the journal:

```json
{"ts":"...","task":"<id>","event":"frame","goal":"...","done_when":"...","risk":"..."}
```

If `done_when` cannot be stated as an observable check, stop and ask.

### 2. Plan = smallest verifiable steps

- Keep the plan in `tasks/<task-id>.md`, not in your head.
- Each step has: action, file/command, expected observation.
- Prefer one-step-at-a-time. Batch only when a failure would be unambiguous.

### 3. Act with append-only evidence

After each meaningful step append one journal line:

```json
{"ts":"...","task":"<id>","event":"step","n":3,"did":"...","saw":"...","next":"..."}
```

Rules that keep context small:

- **Do not re-read the whole journal.** `tail -n 20` or grep by task id.
- Summarize command output to the observation that matters; keep raw output in
  `notes/<task-id>-<step>.log` when it is long.
- Never rewrite `notes/` history; supersede with a new dated file.

### 4. Checkpoint before context-heavy work

Before a large read/search/edit sequence, write a **handoff**:

`handoffs/<task-id>-<n>.md`: current state, decisions, open questions, exact next
command. This is the artifact a fresh session or another agent resumes from.

### 5. Verify and close

- Run the narrowest check that proves `done_when`.
- Append `{"event":"verify","command":"...","exit":0}`.
- Append `{"event":"done","summary":"...","reusable":"..."}`.
- In the final message: result, evidence, and what you would do differently.

### 6. Distill (task RSI)

At the end, answer in `notes/<task-id>-retro.md`:

1. Which step was repeated or re-derived? Could it become a checklist item?
2. Which read was unnecessary? What index/summary would have avoided it?
3. Which instruction in the active workflow was ignored or ambiguous?
4. Propose **one** concrete edit to this workflow (a sentence, a file layout
   change, or a check). Do not apply it silently; the human enables it.

### Working directory additions

```
tasks/<task-id>.md              live plan, checkboxes
notes/<task-id>-<step>.log      raw evidence, append-only
notes/<task-id>-retro.md        distillation output
handoffs/<task-id>-<n>.md       resumable state snapshots
```

### Definition of done

- `done_when` verified with an actual command.
- Journal contains frame → steps → verify → done.
- Retro proposes at most one workflow change, with evidence.
