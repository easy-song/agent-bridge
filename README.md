# <img src="internal/web/static/bridge.svg" width="42" height="42" align="absmiddle" alt=""> Agent Bridge

**简体中文** · [English](README.en.md)

让同一台电脑上的 **Codex、agy 和 Claude Code** 互相发消息、委派任务、接收结果和续接会话。比如，让 Codex 审查一处改动，agy 复测修复，Claude 汇总测试遗漏。

- **按需运行**。一个可执行文件，内置 SQLite 和本地看板。仅使用命令行时，队列处理完后调度器自动退出。
- **共享 20 个执行名额**。可以全给一种工具，也可以混用。超出上限的任务自动排队，窗口之间收发消息不占名额。
- **控制磁盘用量**。限制主数据库大小，自动清理历史，磁盘余量过低时停止接收新任务。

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
"$AB" ask codex --cwd . "说明这个项目的主入口"
"$AB" ask agy --async --cwd . "检查取消任务后是否遗留子进程"
"$AB" ask claude --ephemeral --cwd . "找出两个值得补充的测试"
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

- **并发**。`ask claude --count 20 --async "独立复核"` 把同一要求交给 20 个独立会话。不同要求可分别异步提交。每批最多 20 个任务。`pool set total 4` 可把共享上限调至 4，`pool set total 20` 恢复默认值。
- **权限**。任务默认只读。Codex 使用 `read-only`，agy 和 Claude 使用 `plan`。显式传入 `--write` 后，三者分别使用 `workspace-write`、`accept-edits` 和 `acceptEdits`。计划模式依赖各工具的实现，无法保证文件系统隔离。续接时仍需显式授权编辑。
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

## 本地看板

```sh
"$AB" serve
```

打开 [http://127.0.0.1:8766](http://127.0.0.1:8766/)。在另一个终端读取令牌，粘贴到登录页。令牌仅保存在当前页面的内存中，请勿分享或提交到仓库。

```sh
cat "${BRIDGE_HOME:-$HOME/.local/share/agent-bridge}/server.token"
```

看板只监听本机，支持创建只读任务、实时查看进度、筛选、取消和查看磁盘用量。按 Ctrl+C 关闭看板，已派发的任务独立运行。

## 接入 MCP

在项目根目录按需选择以下命令。它们会修改相应客户端的配置，使用的程序必须保留在稳定路径。如果已安装到用户目录，可改用 `AB="$HOME/.local/bin/agent-bridge"`。

```sh
AB="$PWD/bin/agent-bridge"
codex mcp add agent_bridge -- "$AB" mcp --agent codex
agy mcp add agent_bridge -- "$AB" mcp --agent agy
claude mcp add -s user agent_bridge -- "$AB" mcp --agent claude
```

重新加载客户端后，用 `discover` 查看可用工具，`delegate` 提交任务，`status` 获取结果。参阅 [MCP 参数](docs/usage.md#mcp-与-http)和[可选协作技能](integrations/agent-bridge/SKILL.md)。

MCP 和 HTTP 默认拒绝编辑与创建工作树。仅在受信任的服务上追加 `--allow-write`，并在具体请求中指定 `write=true`。身份和窗口编号只用于路由，同一系统账户下的进程可以访问共享状态。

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

**128 MiB 仅限制主数据库。** WAL、共享内存、Git LFS、构建产物和外部 CLI 的会话与缓存另计。定期检查无法阻止外部进程瞬间大量写入。一次性 Codex 或 Claude 任务可以用 `--ephemeral` 关闭会话保存，之后无法续接。agy 不支持此选项。

```sh
"$AB" storage
"$AB" gc
```

将[示例策略](examples/policy.json)中需要修改的字段写入状态目录下的 `policy.json`。省略的字段使用默认值。等当前批次结束后重启看板和 MCP 服务。调低上限不会立即缩小已有数据库，可执行 `gc` 回收空闲页。

## 开发与验证

```sh
make check   # 格式检查、go vet 和竞态检测
make smoke   # 使用 Python 3 和 Git，在临时目录模拟三种 CLI
make stress  # 连续写入 5,000 份模拟结果
make bench   # 数据库基准测试
```
