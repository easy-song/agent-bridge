# <img src="internal/web/static/bridge.svg" width="42" height="42" align="absmiddle" alt=""> Agent Bridge

[简体中文](README.md) · **English**

Connect **Codex, agy, and Claude Code** on one machine. Ask two agents to review a change independently, bring in a third if they disagree, then have the original reviewer verify the fix.

One executable includes SQLite and a local dashboard. In CLI-only use, the worker starts on demand and exits when the queue drains. The three tools share **20 execution slots**. Messages use no slots.

| Goal | Start here |
|---|---|
| Coordinate multiple agents from a chat | [Companion skill](#companion-skill) · `$agent-bridge` |
| Choose a model per task and switch during execution | [Models and permissions](#models-and-permissions) · `profiles`, `switch-profile` |
| Message a window, wait for a reply, or delegate into a session | [Messaging](#message-another-window) · `session bind`, `question`, `history` |
| Collect reviews and verify fixes | [Reviews and retests](#reviews-and-retests) · `group-review`, `recheck` |
| Pause work, hand off on quota limits, or recover files | [Task control and recovery](#task-control-and-recovery) · `pause`, `continue`, `checkpoint` |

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
"$AB" ask codex --read-only --cwd . "Explain the main entry point"
"$AB" ask agy --read-only --async --cwd . "Check whether cancellation leaves child processes running"
"$AB" ask claude --read-only --ephemeral --cwd . "Suggest two missing tests"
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

- **Concurrency.** `ask claude --read-only --count 20 --async "Review independently"` sends the same prompt to 20 independent sessions. Submit separate asynchronous tasks for different prompts. A batch can contain up to 20 tasks. Use `pool set total 4` to lower the shared limit or `pool set total 20` to restore it.
- **Permissions.** Single tasks inherit the dashboard or CLI permission mode and may write files. Pass `--read-only` to request read-only execution. Codex then uses `read-only`, while agy and Claude use `plan`. The `--write` flag selects `workspace-write`, `accept-edits`, and `acceptEdits` respectively. Plan mode depends on the underlying CLI and cannot guarantee filesystem isolation. You can explicitly request read-only access again when resuming a task.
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

Registering an inbox enables messaging. To delegate into an existing native session with `--target-session`, run `"$AB" session bind` inside that session first. Use `history` to read both sides of a conversation. Use `question` to wait for a matching reply and resume waiting by message ID after a timeout. Advertise availability and skills with `heartbeat`, inspect candidates with `match`, or use `ask auto` to select an agent.

## Reviews and retests

```sh
"$AB" ask-group --agents codex,claude --review --async "Check error handling and test coverage"
# Once both finish, set GROUP_ID to the returned group_id
"$AB" group-review "$GROUP_ID"
# Only for a CONFLICT, request a third review
"$AB" group-review --judge agy "$GROUP_ID"
```

Both `--review` and `--retest` run read-only checks. A completed task can still have a failing verdict. Use `--depends "$TASK_ID" --require-pass` to gate downstream work on a pass. To opt into follow-up checks, add `--auto-fix` from a bound session. The caller verifies the issue, makes authorized changes, and submits a `recheck` to the original reviewer. The default limit is three rounds including the first check.

`--notify` can wake the originating session and consume model quota. Passing checks and cancellations stay silent. Active agy and Claude windows need the corresponding [agy Stop hook](integrations/hooks/agy.json) or [Claude Stop hook](integrations/hooks/claude.json). Check the executable path before merging the snippet into your existing configuration. See [callbacks (中文)](docs/usage.md#回调与复查).

For external completion notices, configure a receiver in the private state directory and opt in per task with `--external-notify`. See [external notifications (中文)](docs/usage.md#可选外部通知).

## Task control and recovery

- Use `pause` and `continue` to suspend and resume work. Opt into `--auto-resume` to recover from worker loss up to three times using a persistent native session. Check for partial changes before continuing.
- Report progress with `progress`. By default, 300 seconds without progress triggers a warning. Use `--quota-fallback agy,claude` for quota-related handoffs and `--fallback` for ordinary errors.
- Use `checkpoint` on a finished task at the Git worktree root to capture the current working copy. Only tracked files are included by default. `restore-checkpoint` creates a separate worktree and preserves the original branch and index. See [checkpoints and cleanup (中文)](docs/usage.md#检查点与清理).

## Local dashboard

```sh
"$AB" serve
```

Open the [local dashboard](http://127.0.0.1:8766/). Read the token in another terminal and paste it into the sign-in form. Keep the token private and out of version control.

```sh
cat "${BRIDGE_HOME:-$HOME/.local/share/agent-bridge}/server.token"
```

The dashboard listens on loopback only. Create read-only tasks and inspect progress, verdicts, elapsed time, retries, token usage reported by the CLI, and disk usage. Press Ctrl+C to close the dashboard. Dispatched tasks run independently. On macOS, preview the login service with `"$AB" service plan` and run `"$AB" service install` once the binary has a stable path. Stop the manual server first to free the default port.

### Models and permissions

Open **设置 → 模型与权限** (Settings → Models and permissions). Each agent has `fast` and `deep` profiles. Add custom profiles as needed and use the radio button to select a default. Profile names are labels. Blank model and effort fields inherit the CLI's own settings.

```sh
"$AB" profiles codex
"$AB" ask codex --read-only --profile fast --async "Find the failing test"
# Set TASK_ID to the returned task_id. Switching a running task requires a resumable session.
"$AB" switch-profile "$TASK_ID" deep --reason "Investigate a race condition"
```

`--model` and `--effort` override the corresponding profile fields independently. Switching profiles during execution stops the current turn and resumes the native session. Prior actions are not undone. Task details show the switch history. Resume and recheck reuse the previous selection unless you request a new profile.

All profiles of an agent share permissions. **最高权限** (Full access) starts off. Enabling it selects `--yolo` for Codex or `--dangerously-skip-permissions` for agy and Claude. These flags can allow changes outside the project. Use only for trusted tasks. Explicit read-only requests, restricted endpoints, reviews, retests, dashboard submissions, and batches without isolated worktrees stay read-only.

Select **重置当前执行器** (Reset current agent) and save to restore one agent's defaults. Settings live in the local bridge database. Restart older MCP clients after upgrading.

## Connect via MCP

From the repository root, run the commands for the clients you use. Each command changes the corresponding client's configuration. Keep the executable at a stable path. If you installed it in your home directory, use `AB="$HOME/.local/bin/agent-bridge"` instead.

```sh
AB="$PWD/bin/agent-bridge"
codex mcp add agent_bridge -- "$AB" mcp --agent codex
agy mcp add agent_bridge -- "$AB" mcp --agent agy
claude mcp add -s user agent_bridge -- "$AB" mcp --agent claude
```

Reload the client, then use `discover` to check the installed tools, `delegate` to submit a task, and `status` to retrieve results. See the [MCP reference (中文)](docs/usage.md#mcp-与-http).

MCP and HTTP reject edits and worktree creation by default. Append `--allow-write` only on a trusted host. Once enabled, an omitted `write` inherits the dashboard or CLI permissions. Pass `write=false` for read-only analysis. Agent names and window IDs route messages. Processes under the same OS account can access shared state.

## Companion skill

Use the [agent-bridge skill (中文)](skill/agent-bridge/SKILL.md) to describe the division of work in a chat. The initiating agent delegates tasks, verifies the results, and reports disagreements. The skill requires explicit invocation. CLI-only users can skip it.

### Installation

1. [Connect via MCP](#connect-via-mcp) in the client that will initiate tasks. Use `agent_bridge` (underscore) for the MCP server and `agent-bridge` (hyphen) for the skill.
2. Run the following from the repository root. The example uses the Codex user skills directory. For Claude Code, replace the first line with `skills="$HOME/.claude/skills"`. For agy, use the skills directory configured in your client. Install once if your clients share a directory.

```sh
skills="$HOME/.codex/skills"
mkdir -p "$skills" &&
  mkdir "$skills/agent-bridge" &&
  cp -R skill/agent-bridge/SKILL.md skill/agent-bridge/agents "$skills/agent-bridge/"
```

3. Reload your client and look for `agent-bridge` in the skill list. The commands stop if the destination already exists. To upgrade, check for local edits before replacing [SKILL.md](skill/agent-bridge/SKILL.md) and [agents/openai.yaml](skill/agent-bridge/agents/openai.yaml).

### Using the skill in a chat

In Codex, try the prompt below. In other clients, select `agent-bridge` from the skill menu and describe the task.

> $agent-bridge Ask agy to check edge cases in this change and Claude to review test coverage. Keep both tasks read-only. Verify the findings and rank them by risk, with file names and line numbers.

To check the connection first, ask the skill to run only `discover` and `pool` without delegating tasks. Delegation uses model quota. For edits, specify which files may change and enable write access on the MCP server. Requesting a notification alone does not authorize repairs. See [callbacks and rechecks (中文)](docs/usage.md#回调与复查).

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

**The 128 MiB cap applies only to the main database.** Git checkpoints live under `refs/agent-bridge/` in the repository. `agent-bridge gc` leaves those references intact. WAL files, shared memory, Git LFS, build artifacts, and external CLI sessions and caches take additional space. Periodic checks cannot prevent sudden writes by other processes. For one-off Codex or Claude tasks, `--ephemeral` disables session persistence and prevents resuming the task. agy does not support this option.

```sh
"$AB" storage
"$AB" gc
```

Copy the fields you want to change from the [example policy](examples/policy.json) into `policy.json` in the state directory. Omitted fields use defaults. Once the current batch finishes, restart the dashboard and MCP servers. Lowering a limit does not immediately shrink an existing database. Run `gc` to reclaim free pages.

## Development and testing

```sh
make check   # Check formatting, run go vet, and test with the race detector
make smoke   # Test all three CLIs with local doubles, callbacks, recovery, and profile switches (Python 3 + Git)
make stress  # Write 5,000 simulated results
make bench   # Run database benchmarks
```
