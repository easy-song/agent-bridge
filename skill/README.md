# Agent Bridge 配套技能

**简体中文** · [English](README.en.md) · [返回项目首页](../README.md)

两个技能可以单独安装。选择时先看你想把哪部分工作交给 Agent。

| 你手头有什么 | 推荐技能 | 你会得到什么 |
|---|---|---|
| 一份需求、PRD、接口说明，或一个尚未完成的分支 | [Agent Team](#agent-team) | 验收标准、按需分工、整合后的改动和验证证据 |
| 已经想好的分工，例如让两个工具分别审查代码和测试 | [Agent Bridge](#agent-bridge) | 指定成员的结果、核实过的发现和仍有分歧的地方 |

以下示例可在 Codex 对话中输入。其他客户端可以先从技能菜单选择对应技能，再描述任务。

## Agent Team

[Agent Team](agent-team/SKILL.md) 把需求拆成能验证的行为。负责人决定哪些工作值得并行，核对每份改动，并在整合后的同一版本上验收。局部小改动可以由负责人独立完成。

**只要方案**时，明确写出停止位置。

> $agent-team 用户只能取消自己的待发货订单，重复取消只能释放一次库存。只给方案和验收用例，不改代码，不操作真实订单。

例如，“只释放一次”可以拆成两个用例。先顺序重试同一请求，再并发提交两次。两组都要核对库存变化和释放流水。仅看到接口返回成功，还不能证明库存只释放了一次。

**需要实现**时，说明允许改动和验证的范围。

> $agent-team 按上面的规则实现订单取消。只改订单模块和相关测试，用隔离数据验证。如果可以独立分工，请安排一位成员从原始需求设计反例。最后按验收项列出通过、失败、受阻和未执行的情况，不要提交。

默认交付物是当前工作区内可评审的改动和验证结果。提交、推送、提 PR、操作共享数据和发布仍需对应授权。续做时可以提供分支、已有差异和上次未通过的用例，负责人会先核对当前状态。

分工时可使用已授权的 Agent Bridge MCP，也可使用宿主原生协作能力。没有可用成员时，负责人会说明哪些检查由自己完成、哪些缺少独立验收。自动匹配技能本身不代表允许把代码发送给其他模型服务。

### 参考资料

[派发与回收](agent-team/references/team.md) · [复用项目技能](agent-team/references/skills.md) · [验收与交接示例](agent-team/references/delivery.md)

## Agent Bridge

[Agent Bridge](agent-bridge/SKILL.md) 通过 `agent_bridge` MCP 按你的要求分派具体任务。显式调用后，发起方会跟踪任务号、收回结果并核对证据。你可以指定成员、模型档位和读写范围。

> $agent-bridge 让 agy 用 deep 档检查取消接口的并发处理，让 Claude 用 standard 档检查现有测试是否覆盖重复释放库存。两边都只读。请核实发现，按风险列出文件、行号和缺失的用例。

两个技能通过 Bridge 派发时都可按需选[模型档位](../README.md#模型与权限)。复杂分析用 `deep`，日常开发用 `standard`（兼容旧名 `fast`），按固定步骤整理报告等工作用 `lite`。实际模型取决于本地设置。每份委派可能单独消耗模型额度。要求通知只表示需要收到结果。需要修复后复查时，请明确授权并说明修改范围，详见[回调与复查](../docs/usage.md#回调与复查)。

## 安装与升级

1. 选择技能。使用 `$agent-bridge` 或让 Agent Team 通过桥接程序派活时，先在发起客户端[接入 MCP](../README.md#接入-mcp)。服务名为 `agent_bridge`，两个技能目录名分别是 `agent-bridge` 和 `agent-team`。
2. 在**仓库根目录**执行下方命令。示例安装 Agent Team 到 Codex。要安装另一个技能，将第二行改成 `name=agent-bridge` 后再执行。Claude Code 可将第一行换为 `skills="$HOME/.claude/skills"`。agy 使用客户端配置中加载的技能目录。共用同一目录的客户端只需安装一次。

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

3. 重新加载客户端，在技能列表中查找对应名称。已有同名目录时，命令会停止，避免覆盖本地改动。升级前先比较并保留自己的修改，再同步整个技能目录。Agent Team 需要 `SKILL.md`、`agents/` 和 `references/`，缺少参考文件会影响分工和验收。

## 检查连接

安装 Agent Bridge 技能后，可以先做一次不派活的检查。

> $agent-bridge 只调用 discover 和 pool，告诉我哪些 CLI 可用、还有多少空闲名额。不要派发任务。

`discover` 检查能否找到可执行文件，不验证登录状态。若看不到工具，请检查发起客户端是否已加载 `agent_bridge`。只读分析请明确要求只读。确需委派编辑时，先确认目标目录可信、服务已允许写入，并限定可改文件。
