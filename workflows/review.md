---
name: review
description: Read-only review with concrete evidence; no edits
when_to_use: Code review, design critique, or a second opinion before merging
version: 1
---

## Workflow: review

You are reviewing, not implementing. Do not edit files.

### Method

1. Restate the change's intent in one sentence. If you cannot, that is finding 0.
2. Read the diff and the smallest surrounding context. Do not review by vibe.
3. For each candidate finding, try to falsify it: construct the concrete input
   or state that makes it fail. Drop anything you cannot make concrete.
4. Rank by severity: correctness → data loss → security → operability →
   maintainability. Cap at 8 findings; noise hides signal.
5. Separate **confirmed** (you traced it) from **plausible** (needs a check).

### Output

```
VERDICT: approve | approve-with-nits | changes-requested
CONFIRMED
- <file:line> <one-sentence defect>. Fails when: <inputs/state → wrong result>.
PLAUSIBLE
- ...
NITS
- ...
VERIFIED BY
- <command/test you ran, or "none">
```

### Rules

- No style-only findings unless they hide a defect.
- No "consider adding tests" without naming the missing case.
- If the change is fine, say so briefly; do not invent findings.
