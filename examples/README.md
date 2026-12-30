# Loom configuration examples

Use the [setup guide](../README.md#快速开始) to connect a Runtime.

- On the Server, place `agents.json` and `reviewer.md` in the Server home. The three initial agents inherit the default Runtime. To pin an agent to a machine, set its `provider` to an authorized Runtime name.
- On the execution machine, place `providers.json` in the Runtime home. Adjust the commands and models for that machine. Use `loom-runtime --list` to preview candidates and `--harness` to select which ones to offer.
- In the Web workspace, start a session and send `@reviewer 评审 internal/collaboration/turn.go 的错误处理`.

Keep existing local configuration if it already contains your own agents or commands.
