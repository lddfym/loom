# Examples

Copy these into your Loom home (default `./.loom/`, created on first run):

```bash
mkdir -p .loom
cp examples/providers.json examples/agents.json examples/reviewer.md .loom/
```

- `providers.json` — three CLI instances: `ducc` (Claude-compatible), `claude`, `codex`,
  plus a `claude-plan` instance pinned to read-only planning. Adjust `command` to what
  is on your `PATH`.
- `agents.json` — `main` (chair), `reviewer` (strict, persona file), `planner`.
  `system_prompt_file` is resolved relative to the config file.
- `reviewer.md` — the persona referenced above.

After copying, verify:

```bash
loom providers
loom agents
loom chat
```

```text
main> @reviewer 读一下 internal/engine/turn.go，指出最弱的一个假设
reviewer> ...
reviewer> @@planner: 把这个假设拆成三个可独立验证的步骤
[planner (delegated)]
...
```

Note: a provider instance marked `missing` is fine — Loom reports it and refuses turns
only when that provider is actually selected.
