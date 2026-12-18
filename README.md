# <img src="internal/web/static/bridge.svg" width="42" height="42" align="absmiddle" alt=""> Agent Bridge

**简体中文** · [English](README.en.md)

在同一台电脑上连接 **Codex、agy 和 Claude Code**。你可以让两个 Agent 分别审查同一份改动，意见冲突时请第三个复核，再让原来的审查者验证修复。

一个可执行文件内置 SQLite 和任务看板。只用命令行时，调度器按需启动，处理完队列后退出。三个工具共享 **20 个执行名额**，收发消息不占名额。

| 想做什么 | 从这里开始 |
|---|---|
| 在对话中直接让多个 Agent 分工 | [配套技能](#配套技能) · `$agent-bridge` |
| 给不同任务选模型，执行中切换档位 | [模型与权限](#模型与权限) · `profiles`、`switch-profile` |
| 给已有窗口发消息、等回复或派任务 | [窗口间通信](#窗口间通信) · `session bind`、`question`、`history` |
| 收集多人意见，修复后交回验证 | [审查与复测](#审查与复测) · `group-review`、`recheck` |
| 暂停任务、处理额度不足或恢复工作副本 | [任务控制与恢复](#任务控制与恢复) · `pause`、`continue`、`checkpoint` |

[使用手册](docs/usage.md) · [架构与实测](docs/design.md) · [存储策略示例](examples/policy.json) · [项目署名](NOTICE)

## 快速开始

支持 macOS 和 Linux。构建需要 Git、Make、Go 1.24 或更高版本，以及支持 CGO 的 C 编译器。请先安装并登录你要使用的 Agent CLI，可以只装其中一种。

```sh
git clone https://github.com/easy-song/agent-bridge.git
cd agent-bridge
# Apple Silicon Mac 若未安装 Go，可先执行 make bootstrap
make build
AB="$PWD/bin/agent-bridge"
"$AB" cards
```

`cards` 只检查能否找到可执行文件，不调用模型。命令不在 `PATH` 中时，可把 `BRIDGE_CODEX`、`BRIDGE_AGY` 或 `BRIDGE_CLAUDE` 设为相应程序的绝对路径。下文沿用上面的 `AB` 变量。

可选安装到用户目录，确保 `~/.local/bin` 在 `PATH` 中。编译完成后，运行 Agent Bridge 本身无需 Go、Python 或 Node。

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 "$AB" "$HOME/.local/bin/agent-bridge"
```

## 委派任务

在可信的项目目录中执行。下面的命令会使用对应模型的额度，每个并行任务单独计费或计入用量。

```sh
"$AB" ask codex --read-only --cwd . "说明这个项目的主入口"
"$AB" ask agy --read-only --async --cwd . "检查取消任务后是否遗留子进程"
"$AB" ask claude --read-only --ephemeral --cwd . "找出两个值得补充的测试"
"$AB" ask-group --agents codex,agy,claude --cwd . "独立审查本次改动，列出证据"
```

选项放在提示词前。用 `-` 从标准输入读正文。同步调用把任务号写到 stderr，最终回复写到 stdout。`--async` 立即返回含 `task_id` 的 JSON，关闭发起端后任务仍可执行。把下方的 `TASK_ID` 换成返回的任务号。

```sh
"$AB" status --mine
"$AB" wait "$TASK_ID"
"$AB" resume "$TASK_ID" "再给出复现步骤"
"$AB" cancel "$TASK_ID"
"$AB" pool
"$AB" watch
```

- **并发**。`ask claude --read-only --count 20 --async "独立复核"` 把同一要求交给 20 个独立会话。不同要求可分别异步提交。每批最多 20 个任务。`pool set total 4` 可把共享上限调至 4，`pool set total 20` 恢复默认值。
- **权限**。单任务未指定权限时，会使用看板设置或对应 CLI 的本地权限，可能允许写入。需要只读时请传 `--read-only`。此时 Codex 使用 `read-only`，agy 和 Claude 使用 `plan`。显式传入 `--write` 后，三者分别使用 `workspace-write`、`accept-edits` 和 `acceptEdits`。计划模式依赖各工具的实现，无法保证文件系统隔离。续接时也可以显式传入只读参数。
- **写入冲突**。同一规范化目录中的写任务会与其他读写任务互斥。批量编辑需加 `--worktree HEAD`，每个任务获得独立 Git 工作树，结果不会自动合并。父子目录或同一仓库下的不同目录仍需自行协调。

## 窗口间通信

先登记接收窗口，再定向发信。这个例子只使用本地收件箱，不启动模型。

```sh
"$AB" session register --agent claude --session review --cwd .
"$AB" send --from codex --to claude --to-session review "请检查测试范围"
"$AB" inbox --session review claude
"$AB" session close --agent claude --session review
```

`inbox --peek` 可保留未读状态。任务结果会返回发起者的收件箱，指定 `--session` 后要用同一编号收取。登记表保留最近 200 个窗口。更多示例见[发信与团队协作](docs/usage.md#发信与团队协作)。

登记信箱只用于收发消息。在目标原生会话中运行 `"$AB" session bind`，才能通过 `--target-session` 向该会话派任务。用 `history` 查看双向消息，用 `question` 等待匹配的回复，超时后可凭消息号续等。用 `heartbeat` 上报状态和能力，`match` 查看推荐，`ask auto` 自动选择执行器。

## 审查与复测

```sh
"$AB" ask-group --agents codex,claude --review --async "检查错误处理与测试覆盖"
# 两个任务结束后，将 GROUP_ID 设为返回的 group_id
"$AB" group-review "$GROUP_ID"
# 仅在汇总结果为 CONFLICT 时，请第三方复核
"$AB" group-review --judge agy "$GROUP_ID"
```

`--review` 和 `--retest` 都是只读检查。任务执行结束不代表检查通过。用 `--depends "$TASK_ID" --require-pass` 让下游等待检查通过。需要修复后再查时，在已绑定的发起窗口显式加 `--auto-fix`。发起方核实问题、完成获授权的修改后，用 `recheck` 交回原检查者，默认最多三轮，含首次检查。

`--notify` 可唤醒发起会话，可能消耗模型额度。检查通过或任务取消时静默。活跃的 agy、Claude 窗口需要对应的 [agy Stop 钩子](integrations/hooks/agy.json)或 [Claude Stop 钩子](integrations/hooks/claude.json)。合并到现有配置前，请核对可执行文件路径。详见[回调与复查](docs/usage.md#回调与复查)。

如需向外部系统发送结束通知，先在私有状态目录配置接收方，再为指定任务启用 `--external-notify`。参见[外部通知设置](docs/usage.md#可选外部通知)。

## 任务控制与恢复

- `pause` 和 `continue` 暂停或继续任务。开启 `--auto-resume` 后，调度器意外中断时可用原生会话续接，最多恢复三次。继续前请检查已执行的操作。
- `progress` 汇报进度。默认连续 300 秒无进展时提示。用 `--quota-fallback agy,claude` 指定额度不足时的接手顺序，普通错误接力另用 `--fallback`。
- 在 Git 工作树根目录完成任务后，可用 `checkpoint` 保存当前工作副本，默认只含受跟踪文件。`restore-checkpoint` 恢复到独立工作树，保留原分支和暂存区。详见[检查点与清理](docs/usage.md#检查点与清理)。

## 本地看板

```sh
"$AB" serve
```

打开 [本地看板](http://127.0.0.1:8766/)。在另一个终端读取令牌，粘贴到登录页。请勿分享令牌或提交到仓库。

```sh
cat "${BRIDGE_HOME:-$HOME/.local/share/agent-bridge}/server.token"
```

看板只监听本机。可以创建只读任务，查看进度、检查结论、耗时、重试次数、CLI 上报的 Token 用量和磁盘占用。按 Ctrl+C 关闭看板，已派发任务独立运行。macOS 可先用 `"$AB" service plan` 预览登录服务，确认使用稳定的程序路径后用 `"$AB" service install` 安装。手动服务与登录服务不能同时占用默认端口。

### 模型与权限

在 **设置 → 模型与权限** 中选择执行器。每个执行器都有 `fast`（日常执行）和 `deep`（深度思考），也可添加自定义配置。点击左侧圆点选择默认档。档位名称本身不决定模型或强度，留空的字段沿用 CLI 设置。

```sh
"$AB" profiles codex
"$AB" ask codex --read-only --profile fast --async "定位失败用例"
# 将 TASK_ID 设为上一步返回的 task_id。运行中切换需要可续接的会话
"$AB" switch-profile "$TASK_ID" deep --reason "需要排查并发问题"
```

单次任务的 `--model` 和 `--effort` 分别覆盖所选档位。切换运行中的档位会停止当前轮并续接原会话，已执行的操作不会撤销。任务详情记录切换历史。普通续接和复查未指定新档位时沿用上次选择。

同一执行器的档位共用权限。**最高权限**默认关闭，开启后 Codex 使用 `--yolo`，agy 和 Claude 使用 `--dangerously-skip-permissions`。这些参数可能允许修改项目外文件，仅限可信任务。显式要求只读、使用只读入口、审查、复测或从看板新建的任务仍按只读执行。批量编辑需要独立工作树。

点击 **重置当前执行器** 并保存，即可恢复该执行器的默认设置。设置仅保存在本地桥接数据库中。升级后请重启旧版 MCP 客户端。

## 接入 MCP

在项目根目录按需选择以下命令。它们会修改相应客户端的配置，使用的程序必须保留在稳定路径。如果已安装到用户目录，可改用 `AB="$HOME/.local/bin/agent-bridge"`。

```sh
AB="$PWD/bin/agent-bridge"
codex mcp add agent_bridge -- "$AB" mcp --agent codex
agy mcp add agent_bridge -- "$AB" mcp --agent agy
claude mcp add -s user agent_bridge -- "$AB" mcp --agent claude
```

重新加载客户端后，用 `discover` 查看可用工具，`delegate` 提交任务，`status` 获取结果。参阅 [MCP 参数](docs/usage.md#mcp-与-http)。

MCP 和 HTTP 默认拒绝编辑与创建工作树。仅在受信任的服务上追加 `--allow-write`。启用后，省略 `write` 会沿用看板或 CLI 权限。只读分析请明确传 `write=false`。身份和窗口编号只用于路由，同一系统账户下的进程可以访问共享状态。

## 配套技能

[agent-bridge 技能](skill/agent-bridge/SKILL.md)让你在对话中直接描述分工。发起方负责派发任务、核对结果和汇总分歧。只有明确调用时才启用，日常对话不会自动派活。只用命令行时可以跳过安装。

### 安装

1. 在发起协作的客户端[接入 MCP](#接入-mcp)，服务名使用 `agent_bridge`（下划线）。技能名是 `agent-bridge`（连字符）。
2. 在仓库根目录执行以下命令。示例使用 Codex 的用户技能目录。Claude Code 可将第一行换成 `skills="$HOME/.claude/skills"`。agy 使用其配置中加载的技能目录。多个客户端共用同一目录时只需安装一次。

```sh
skills="$HOME/.codex/skills"
mkdir -p "$skills" &&
  mkdir "$skills/agent-bridge" &&
  cp -R skill/agent-bridge/SKILL.md skill/agent-bridge/agents "$skills/agent-bridge/"
```

3. 重新加载客户端，在技能列表中查找 `agent-bridge`。如果安装目录已存在，上面的命令会停止，避免覆盖已有版本。升级时请先核对本地修改，再更新 [SKILL.md](skill/agent-bridge/SKILL.md) 和 [agents/openai.yaml](skill/agent-bridge/agents/openai.yaml)。

### 在对话中使用

在 Codex 中输入下面的提示。其他客户端可从技能菜单选择 `agent-bridge`，再输入任务要求。

> $agent-bridge 请让 agy 检查这次改动的边界条件，让 Claude 检查测试覆盖。两边都只读。你核实后按风险排序，列出文件和行号。

要先验证连接，可以要求「只用 `discover` 和 `pool` 检查可用工具与空闲名额，不派发任务」。实际派活会消耗模型额度。需要编辑时请说清允许修改的范围，并确认 MCP 已启用写入。只要求通知不会授权自动修复，详见[回调与复查](docs/usage.md#回调与复查)。

## 磁盘保护

状态目录默认为 `~/.local/share/agent-bridge`。如需更改，请把所有客户端的 `BRIDGE_HOME` 指向同一个权限为 `0700` 的独立本地目录。

| 保护项 | 默认策略 |
|---|---|
| 主数据库 | 上限 128 MiB。入队前为未结束任务预留结果空间。回收历史后仍不足时拒绝新增任务。 |
| 历史 | 保留 14 天内最近 500 条普通已结束任务、1,000 条消息和 5,000 条事件。约每 32 个事件，或距上次维护满一小时后的下一次写入时清理。 |
| SQLite 日志 | WAL 约每 256 页尝试合并，复用目标 1 MiB。外部读取阻碍回收且日志达到高水位时，暂停接收新任务。 |
| 单次输出 | 最终回复最多 1 MiB，诊断约 8 KiB，单帧最多 4 MiB。回信引用结果，正文只存一份。 |
| 磁盘余量 | 默认预留 2 GiB。提交和执行前检查，运行期间每 5 秒检查，余量过低时拒绝新增并中断受影响的任务。 |
| Git 工作树 | 默认不创建。最多 20 个，检出前合计估算上限 1 GiB。使用 `cleanup-worktree` 显式清理。 |

未读消息也会过期。空间紧张时可能提前清理较早的已结束任务，请另存重要结果。程序会保护正在执行、等待批准和未结束任务仍依赖的记录。

**128 MiB 仅限制主数据库。** Git 检查点保存在仓库的 `refs/agent-bridge/` 下，`agent-bridge gc` 不会删除这些引用。 WAL、共享内存、Git LFS、构建产物和外部 CLI 的会话与缓存另计。定期检查无法阻止外部进程瞬间大量写入。一次性 Codex 或 Claude 任务可以用 `--ephemeral` 关闭会话保存，之后无法续接。agy 不支持此选项。

```sh
"$AB" storage
"$AB" gc
```

将[示例策略](examples/policy.json)中需要修改的字段写入状态目录下的 `policy.json`。省略的字段使用默认值。等当前批次结束后重启看板和 MCP 服务。调低上限不会立即缩小已有数据库，可执行 `gc` 回收空闲页。

## 开发与验证

```sh
make check   # 格式检查、go vet 和竞态检测
make smoke   # 使用 Python 3 和 Git，在临时目录模拟三种 CLI，覆盖回调、协作、恢复和切换档位
make stress  # 连续写入 5,000 份模拟结果
make bench   # 数据库基准测试
```
