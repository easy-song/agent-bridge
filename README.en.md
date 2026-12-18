# <img src="internal/web/static/bridge.svg" width="42" height="42" align="absmiddle" alt=""> Agent Bridge

[简体中文](README.md) · **English**

**Codex, agy, and Claude Code** can exchange messages, delegate tasks, collect results, and resume conversations on the same computer. For example, you can ask Codex to review a change, agy to retest a fix, and Claude to identify gaps in test coverage.

- **Runs on demand.** A single executable includes SQLite and a local dashboard. When you use the CLI alone, the worker exits after it drains the queue.
- **Shares 20 execution slots.** Give all 20 to one tool or mix and match. Extra tasks wait in the queue. Messaging between windows uses no execution slots.
- **Manages disk usage.** Agent Bridge caps the main database, removes older records, and stops accepting new tasks when free space runs low.

[Usage guide (中文)](docs/usage.md) · [Design and benchmarks (中文)](docs/design.md) · [Storage policy](examples/policy.json) · [Attribution](NOTICE)

## Quick start

Build on macOS or Linux with Git, Make, Go 1.24 or later, and a C compiler for CGO. Install and sign in to the agent CLIs you want to use. You can start with just one.

```sh
git clone https://github.com/easy-song/agent-bridge.git
cd agent-bridge
# On Apple Silicon Macs without Go, run make bootstrap first.
make build
AB="$PWD/bin/agent-bridge"
"$AB" cards
```

`cards` checks whether the executables are available without calling a model. If an executable is missing from `PATH`, set `BRIDGE_CODEX`, `BRIDGE_AGY`, or `BRIDGE_CLAUDE` to its absolute path. The examples below use the `AB` variable set above.

To run the command from any directory, optionally install it into `~/.local/bin` and add that directory to `PATH`. The compiled bridge itself runs without Go, Python, or Node.

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 "$AB" "$HOME/.local/bin/agent-bridge"
```

## Delegate tasks

Run these examples in a project you trust. Each task uses the selected model's quota, including each member of a parallel group.

```sh
"$AB" ask codex --cwd . "Explain the main entry point"
"$AB" ask agy --async --cwd . "Check whether cancellation leaves child processes running"
"$AB" ask claude --ephemeral --cwd . "Suggest two missing tests"
"$AB" ask-group --agents codex,agy,claude --cwd . "Review the change independently and cite evidence"
```

Put options before the prompt. Use `-` to read the prompt from stdin. A synchronous request writes its task ID to stderr and the final answer to stdout. With `--async`, the CLI immediately returns JSON containing a `task_id`. The task can keep running after the caller exits. Set `TASK_ID` to the returned ID for the commands below.

```sh
"$AB" status --mine
"$AB" wait "$TASK_ID"
"$AB" resume "$TASK_ID" "Give me steps to reproduce the issue"
"$AB" cancel "$TASK_ID"
"$AB" pool
"$AB" watch
```

- **Concurrency.** `ask claude --count 20 --async "Review independently"` sends the same prompt to 20 independent sessions. Submit separate asynchronous tasks for different prompts. A batch can contain up to 20 tasks. Use `pool set total 4` to lower the shared limit or `pool set total 20` to restore it.
- **Permissions.** Tasks default to read-only requests. Codex uses `read-only`, while agy and Claude use `plan`. The `--write` flag selects `workspace-write`, `accept-edits`, and `acceptEdits` respectively. Plan mode depends on the underlying CLI and cannot guarantee filesystem isolation. Request write access again when resuming a task.
- **Concurrent edits.** A writer excludes other readers and writers in the same resolved directory. Batch edits require `--worktree HEAD`. Each task gets a separate Git worktree, and you decide which changes to merge. Coordinate edits across nested directories or different directories in the same repository yourself.

## Message another window

Register the receiving window before sending a targeted message. This example uses only the local inbox and makes no model calls.

```sh
"$AB" session register --agent claude --session review --cwd .
"$AB" send --from codex --to claude --to-session review "Please check test coverage"
"$AB" inbox --session review claude
"$AB" session close --agent claude --session review
```

Use `inbox --peek` to leave messages unread. Task results return to the sender's inbox. If you supplied a `--session` ID, use it again when checking the inbox. The registry keeps the 200 most recently updated windows. See [messaging examples (中文)](docs/usage.md#发信与团队协作).

## Local dashboard

```sh
"$AB" serve
```

Open [http://127.0.0.1:8766](http://127.0.0.1:8766/). Read the token in another terminal and paste it into the sign-in form. The page keeps it in memory only. Keep the token private and out of version control.

```sh
cat "${BRIDGE_HOME:-$HOME/.local/share/agent-bridge}/server.token"
```

The dashboard listens on loopback only. You can create read-only tasks, follow live progress, filter or cancel tasks, and inspect disk usage. Press Ctrl+C to close the dashboard. Dispatched tasks run independently.

## Connect via MCP

From the repository root, run the commands for the clients you use. Each command changes the corresponding client's configuration. Keep the executable at a stable path. If you installed it in your home directory, use `AB="$HOME/.local/bin/agent-bridge"` instead.

```sh
AB="$PWD/bin/agent-bridge"
codex mcp add agent_bridge -- "$AB" mcp --agent codex
agy mcp add agent_bridge -- "$AB" mcp --agent agy
claude mcp add -s user agent_bridge -- "$AB" mcp --agent claude
```

Reload the client, then use `discover` to check the installed tools, `delegate` to submit a task, and `status` to retrieve results. See the [MCP reference (中文)](docs/usage.md#mcp-与-http) and the [optional collaboration skill (中文)](integrations/agent-bridge/SKILL.md).

MCP and HTTP reject edits and worktree creation by default. To enable edits on a trusted host, append `--allow-write` to the server command and set `write=true` on individual requests. Agent names and window IDs route messages. Processes under the same OS account can access shared state.

## Disk usage

State lives in `~/.local/share/agent-bridge` by default. To change it, point `BRIDGE_HOME` in every client to the same dedicated local directory with permissions `0700`.

| Resource | Default policy |
|---|---|
| Main database | Capped at 128 MiB. The queue reserves space for unfinished results and rejects new tasks if pruning cannot free enough space. |
| History | Retains up to 500 ordinary finished tasks, 1,000 messages, and 5,000 events within 14 days. Cleanup runs roughly every 32 events or on the first write after an hour since the last cleanup. |
| SQLite logs | Attempts a WAL checkpoint about every 256 pages and targets 1 MiB on reuse. If readers block reclamation and the WAL reaches its high-water mark, new tasks pause. |
| Output | Limits each final answer to 1 MiB, diagnostics to about 8 KiB, and protocol frames to 4 MiB. Inbox messages reference the stored result. |
| Free space | Reserves 2 GiB. Checks run before submission, before execution, and every five seconds during execution. Low space blocks new tasks and interrupts affected tasks. |
| Git worktrees | Created only on request. Up to 20, with a combined estimated checkout budget of 1 GiB. Remove them explicitly with `cleanup-worktree`. |

Unread messages can expire. Disk pressure may shorten retention for finished tasks, so save important results elsewhere. Cleanup protects running tasks, tasks awaiting approval, and records that unfinished tasks still depend on.

**The 128 MiB cap applies only to the main database.** WAL files, shared memory, Git LFS, build artifacts, and external CLI sessions and caches take additional space. Periodic checks cannot prevent sudden writes by other processes. For one-off Codex or Claude tasks, `--ephemeral` disables session persistence and prevents resuming the task. agy does not support this option.

```sh
"$AB" storage
"$AB" gc
```

Copy the fields you want to change from the [example policy](examples/policy.json) into `policy.json` in the state directory. Omitted fields use defaults. Once the current batch finishes, restart the dashboard and MCP servers. Lowering a limit does not immediately shrink an existing database. Run `gc` to reclaim free pages.

## Development and testing

```sh
make check   # Check formatting, run go vet, and test with the race detector
make smoke   # Simulate all three CLIs in a temporary directory using Python 3 and Git
make stress  # Write 5,000 simulated results
make bench   # Run database benchmarks
```
