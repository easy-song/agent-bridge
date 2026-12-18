# 使用手册

以下示例假定已执行 `AB="$(command -v agent-bridge)"`，或在项目根目录执行 `AB="$PWD/bin/agent-bridge"`。设置 `TASK_ID`、`GROUP_ID` 等变量时，用实际命令返回的编号。

## 任务与队列

```sh
"$AB" ask codex --async --title "导出接口" --priority 5 --timeout 10m "检查分页边界"
"$AB" ask-claude --hold "复查接口错误路径"
"$AB" approve "$TASK_ID"
"$AB" ask agy --async --depends "$TASK_ID" "按验收标准复测"
"$AB" queue status
"$AB" status --group "$GROUP_ID"
"$AB" status --agent codex --state running
"$AB" pool
```

- `ask codex` 和 `ask-codex` 等价，其他两个工具同理。单任务返回 `task_id`，任务组返回数组，所有成员有同一 `group_id`。用 `status --task-id "$TASK_ID"` 取完整记录，包括目录、选项、结果、错误与外部会话 ID。列表只读取摘要，最多 200 条。
- `--depends` 只接受已存在的任务号，多个用逗号分隔。父任务全部完成后才能开跑。父任务失败、受阻、中断或取消，子任务变为 `blocked`。不会自动把上游正文传入下游。复测结论和任务是否成功执行是两件事，依赖判断只看执行状态。
- 优先级范围为 -100 至 100，数字大者优先。每种工具及总并发可设为 1 至 20，默认值都是 20。不同客户端在同一数据目录下共用总上限。`pool set claude 2` 只限制 Claude，`pool set total 3` 限制所有任务的总数。调低上限不会中断正在运行的任务。
- `ask codex --count 20 --async "独立审查"` 会将同一个要求交给 20 个独立会话。`ask-group --agents agy,agy,claude --async "复查"` 会启动两个 agy 和一个 Claude。每个任务都有独立的模型消耗。一次最多提交 20 个任务，更多任务可分批提交。同一个原会话的续接始终串行。若发起者本身也是桥内正在执行的任务，它也占一个名额。
- 登记和收发消息不占任务名额。每条 MCP 连接最多同时处理 32 个工具请求，长等待也占请求名额。窗口登记保留最近 200 条记录，使用不同 `session_id` 区分同一工具的多个窗口。
- `--timeout` 是每种工具的总时限，含校验、退避和重试，范围 1 秒到 24 小时，默认 30 分钟。`--retries 2` 允许额外尝试两次，默认不重试，最多 5 次。`--fallback agy,claude` 在原执行器失败后依次接力，保留任务号和工作目录，清除原工具的会话和模型选项。不会因取消自动接力。
- `--model` 由目标 CLI 解析。任务完成后 `resume` 校验原发起者、来源窗口及目录，工具没有返回会话编号时会拒绝续接。手动 `handoff` 则新开任务，把原要求和部分结果传给另一工具。

```sh
"$AB" ask codex --write --retries 1 --verify 'go test ./...' "修复测试失败"
"$AB" handoff "$TASK_ID" claude "请独立检查原结论"
"$AB" ask-group --agents agy,claude --write --worktree HEAD --async "分别实现并验证"
"$AB" cleanup-worktree "$TASK_ID"
```

校验命令仅限本地 CLI 写任务。简单形式按空白拆分，不做 shell 展开。含空格参数可用 `--verify '["go","test","-run","Test A","./..."]'`。请只运行可信命令，验证进程使用本机用户权限。校验失败会把有限长度的输出交给下一次重试。工作树以指定提交分离检出，未提交文件不会复制。清理要求原始 HEAD 未变，且无脏文件、忽略文件、未跟踪文件或仍使用该目录的任务。存在新提交时由用户处理提交和目录，程序不会强制清理。

## 发信与团队协作

```sh
"$AB" session register --agent claude --name main --session review-window --cwd .
"$AB" send --from codex --to claude --to-session review-window "请检查测试范围"
"$AB" inbox --session review-window --peek claude
"$AB" send --from claude --session review-window --reply-to 1 "已核对"
"$AB" inbox --wait 30s codex
"$AB" session close --agent claude --session review-window
"$AB" coord status
"$AB" coord claim --agent codex --term 0 --ttl 3m
"$AB" coord handoff --agent codex --term 1 --to agy
```

`reply-to` 使用消息编号，接收者和任务号跟随原消息。定向邮件仅由匹配的窗口读取，未定向邮件由先读取的窗口标记已读。协调者变更需要最新 `term`，过期后可重新认领，`renew` 续期，`release` 释放。租约用于协作分工，未限制其他同账户进程的操作权限。

默认身份从 `BRIDGE_FROM` 和 `BRIDGE_SESSION` 获取，也可识别 `CODEX_THREAD_ID`、`ANTIGRAVITY_CONVERSATION_ID` 或 `CLAUDE_CODE_SESSION_ID`。无上下文时默认为 user。窗口编号是回信地址，目标工具返回的 `session_id` 是续接会话，两者用途不同。

### 复测与可选通知

```sh
"$AB" ask agy --async --retest "按复现步骤核验修复，列出证据"
# 仅在绑定了原始 Codex 线程的环境中，且希望回调时使用
"$AB" ask agy --async --notify --retest "核对导出结果"
```

复测要求只读并提取唯一的 `VERDICT: PASS`、`VERDICT: FAIL` 或 `VERDICT: BLOCKED` 行。缺失、冲突或异常退出按受阻处理。同步复测只有 PASS 时成功退出。请独立核对证据。

可选通知仅允许当前绑定的 Codex 线程 UUID，单派一次。桥接程序用 `codex queue --thread … --resume` 发出不含任务正文的提示，可能唤醒原线程并产生模型费用。复测通过时静默。通知尝试最多 10 秒，最多两个同时发送，超出记为 busy。普通任务的最终结果始终以看板为准。排队期间就取消、依赖受阻、意外崩溃等情况不保证回调。agy 和 Claude 通过收件箱或 status 获取结果。

## MCP 与 HTTP

MCP 使用换行分隔的 JSON-RPC 2.0，工具清单由 `tools/list` 返回。常用参数如下。

| 工具 | 参数和作用 |
|---|---|
| `discover`、`pool` | 查看 CLI 可用性、并发与排队 |
| `delegate` | `agent` 搭配可选的 `count`，或用 `agents` 指定执行器列表，允许重复。传 `prompt` 和可信 `cwd`，立即返回任务号。另有 `timeout`（秒）、`previous_task`、`fallback`、`depends_on`、`retest`、`ephemeral` 等 |
| `status` | 指定 `task_id` 返回完整记录。可设 `wait_seconds` 为 0 至 600。超时返回当前记录，任务继续。省略编号时列出最近摘要 |
| `cancel` | 指定 `task_id` 取消任务。MCP 的请求取消只停止当前请求的等待 |
| `send`、`inbox` | 发信使用 `to_agent`、`content`，也可传 `reply_to`。收件支持 `session_id`、`peek` 和 `wait_seconds` |
| `session`、`coord` | 通过 `action` 管理窗口或协调租约 |

示例委派参数如下。把路径改为实际项目绝对路径。

```json
{"agent":"agy","cwd":"/path/to/repo","prompt":"核对测试覆盖，列出证据","timeout":600}
```

启用 `serve` 后，`GET /healthz` 只返回存活状态，`GET /monitor/snapshot` 返回去除标题和目录的摘要，`GET /events?after=0` 提供 SSE 游标。`POST /a2a` 接受与 MCP 工具同名的 JSON-RPC 方法，部分 Demo 名称也可调用。这是本地接口，不是完整的 A2A 标准实现。除页面静态资源和健康检查外，所有请求都要带 Bearer 令牌。

```sh
curl -fsS http://127.0.0.1:8766/a2a \
  -H "Authorization: Bearer $(cat "${BRIDGE_HOME:-$HOME/.local/share/agent-bridge}/server.token")" \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"pool","params":{}}'
```

## 出现问题时

- 缺少命令时，检查启动进程的 PATH，或将 `BRIDGE_CODEX`、`BRIDGE_AGY`、`BRIDGE_CLAUDE` 设为对应可执行文件的绝对路径。后台执行器使用启动这一批任务时继承的环境。不要把这些变量设为带参数的 shell 命令。
- 任务似乎不动时，先查 `status`、`pool`、`storage` 和前置任务。等待批准或等待同一目录的写入结束是正常排队。
- 机器重启后可运行 `recover`。服务启动、再次派活或等待中检查到执行器丢失时也会尝试恢复。孤立的运行中任务标记为 `interrupted`，不自动重做已发生的修改。检查外部进程、工作目录和日志后再决定是否续接。尚未执行且满足条件的排队任务会继续。
- 数据目录必须私有，不能把整个项目或主目录设为状态目录。若日志被旧读事务阻塞，请退出持有快照的数据库客户端，然后运行 `gc`。不要手动删除正在使用的 WAL 文件。
