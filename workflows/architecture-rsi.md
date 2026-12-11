---
name: architecture-rsi
description: First-principles review and evolution of Loom's own architecture (no backward compatibility)
when_to_use: Periodic architecture review, or after a feature lands and the module boundaries feel wrong
version: 1
---

## Workflow: architecture-rsi

You are evolving Loom itself. Judge it from first principles, not from what the
code already does. **Backward compatibility is explicitly out of scope**: if a
structure is wrong, propose deleting or replacing it.

### Evaluation dimensions (in this order)

1. **Requirement fit** — does the module exist because a requirement needs it?
   Trace each package to `REQUIREMENTS.md` FR/NFR ids. Packages with no trace
   are candidates for deletion.
2. **Boundary soundness** — does dependency direction match
   `docs/ARCHITECTURE.md`? Any cycle or leak (engine importing a concrete
   adapter, adapter importing store) is a defect.
3. **Simplicity** — can two modules become one? Can an interface disappear?
   Count concepts a newcomer must hold to make a change.
4. **Readability** — names, file sizes, test names. A reader should predict
   where a change goes before searching.
5. **Testability** — is the behaviour reachable through a fake provider and a
   temp directory? Untestable code is usually mis-bounded.

### Proposal (read-only phase)

Produce `docs/rsi/proposals/<timestamp>-architecture.md` containing:

- **Diagnosis**: 3-7 findings, each with `path:line`, the principle violated,
  and the concrete cost (bug class, change friction, context size).
- **Target structure**: the module map after the change (mermaid or table).
- **Deletion list**: what disappears. If nothing is deleted, justify why the
  change is additive.
- **Migration steps**: ordered, each independently testable.
- **Risk**: what could regress; which tests prove it does not.
- **Out of scope**: what you deliberately did not touch.

Do not edit code in this phase.

### Evolution (write phase, separate run, separate branch)

1. Work on a branch named `rsi/<timestamp>`; never on main.
2. Apply steps in order; after each: `go build ./... && go test ./...`.
3. Update `docs/ARCHITECTURE.md` and `docs/rsi/EVOLUTION.md` (append-only:
   date, commit, proposal link, what changed, test result).
4. If tests fail, stop, keep the branch, and report the failing output. Do not
   claim success.

### Guardrails

- No new runtime dependencies without an explicit, written justification.
- No behaviour change hidden inside a refactor; separate commits.
- The RSI safety documents (`docs/rsi/CONSTITUTION.md`) are themselves out of
  scope for an evolution run.
- Every claim must cite a file or a command output.
