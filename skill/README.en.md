# Agent Bridge companion skills

[简体中文](README.md) · **English** · [Back to the project](../README.en.md)

You can install either skill independently. Choose based on what you want the initiating agent to handle.

| Starting point | Skill | Expected result |
|---|---|---|
| A requirement, PRD, API specification, or unfinished branch | [Agent Team](#agent-team) | Acceptance criteria, work assignments as needed, integrated changes, and verification evidence |
| A specific division of work, such as separate code and test reviews | [Agent Bridge](#agent-bridge) | Results from the agents you selected, verified findings, and unresolved disagreements |

Use the prompts below in a Codex chat. In other clients, select the skill from the skill menu and describe the task.

## Agent Team

[Agent Team](agent-team/SKILL.md) turns requirements into testable behaviors. The lead decides what can run independently, reviews each contribution, and checks the integrated version against the acceptance criteria. The lead can handle small, local changes alone.

**For a plan only**, say where to stop.

> $agent-team Customers can cancel only their own unshipped orders. Retrying a cancellation must release inventory only once. Give me a plan and acceptance tests only. Do not edit code or touch real orders.

For example, test a repeated request first, then two concurrent requests. In both cases, check the inventory balance and the release records. A successful HTTP response alone cannot prove that inventory was released exactly once.

**For implementation**, specify the scope and test environment.

> $agent-team Implement the cancellation rules above. Edit only the order module and its tests. Use isolated data. If an independent reviewer is available, have them design counterexamples from the original requirements. Report each acceptance check as passed, failed, blocked, or untested. Do not commit.

By default, you receive reviewable changes in the current workspace and evidence of verification. Commits, pushes, pull requests, changes to shared data, and releases need separate authorization. To resume work, provide the branch, existing changes, and any failing cases. The lead checks the current state before continuing.

Agent Team can use an authorized Agent Bridge MCP connection or the host's native collaboration features. If no other agent is available, the lead distinguishes local checks from outstanding independent verification. Automatic skill selection alone does not authorize sending code to another model provider.

### Reference material in Chinese

[Delegation and collection](agent-team/references/team.md) · [Using project skills](agent-team/references/skills.md) · [Acceptance and handoff examples](agent-team/references/delivery.md)

## Agent Bridge

[Agent Bridge](agent-bridge/SKILL.md) uses the `agent_bridge` MCP server to delegate specific assignments. Invoke the skill explicitly to have the initiating agent track task IDs, collect results, and verify evidence. You can choose agents, model profiles, and read or write boundaries.

> $agent-bridge Ask agy to check cancellation concurrency using the deep profile. Ask Claude to check whether the tests cover duplicate inventory releases using standard. Keep both tasks read-only. Verify the findings and list affected files, line numbers, and missing tests in risk order.

Both skills can choose [model profiles](../README.en.md#models-and-permissions) when delegating through Bridge. Use `deep` for complex analysis, `standard` (formerly `fast`) for everyday development and `lite` for routine tasks such as collecting results. Their models depend on local settings. Each delegated task can consume model quota. Requesting notification alone does not authorize repairs. For a fix followed by another review, grant permission and specify the scope. See [callbacks and rechecks (中文)](../docs/usage.md#回调与复查).

## Installation and upgrades

1. Choose a skill. To use `$agent-bridge` or delegate through the bridge from Agent Team, first [connect via MCP](../README.en.md#connect-via-mcp) in the initiating client. The server name is `agent_bridge`. The skill directories are `agent-bridge` and `agent-team`.
2. Run the commands below from the **repository root**. This example installs Agent Team for Codex. To install the other skill, change the second line to `name=agent-bridge` and run the block again. For Claude Code, replace the first line with `skills="$HOME/.claude/skills"`. For agy, use the skills directory configured in the client. Install once if clients share a directory.

```sh
skills="$HOME/.codex/skills"
name=agent-team
(
  set -e
  mkdir -p "$skills"
  mkdir "$skills/$name"
  cp -R "skill/$name/SKILL.md" "skill/$name/agents" "$skills/$name/"
  if [ -d "skill/$name/references" ]; then
    cp -R "skill/$name/references" "$skills/$name/"
  fi
)
```

3. Reload the client and look for the skill by name. If the destination already exists, the commands stop to protect local edits. Before upgrading, compare and preserve your changes, then sync the complete skill directory. Agent Team needs `SKILL.md`, `agents/`, and `references/` for its delegation and acceptance guidance.

## Check the connection

After installing the Agent Bridge skill, try a check that delegates no tasks.

> $agent-bridge Run only discover and pool. Tell me which CLIs are available and how many slots are free. Do not delegate any tasks.

`discover` checks executable availability. It cannot confirm login status. If the tools are missing, check that the initiating client loaded `agent_bridge`. Request read-only analysis explicitly. For delegated edits, use a trusted working directory, enable write access on the server, and specify which files may change.
