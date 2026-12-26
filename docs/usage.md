# 使用手册

以下示例假定已执行 `AB="$(command -v agent-bridge)"`，或在项目根目录执行 `AB="$PWD/bin/agent-bridge"`。设置 `TASK_ID`、`GROUP_ID` 等变量时，用实际命令返回的编号。

## 任务与队列

**权限提示**　单个 CLI 任务及启用 `--allow-write` 的入口可继承 CLI 本地权限，可能允许编辑。只读任务请加 `--read-only`，MCP 或 HTTP 请传 `write=false`。在看板的「设置」中可以分别配置模型、思考强度、权限模式和最高权限。开关只影响之后提交的任务。启用最高权限会跳过权限审批，仅用于可信任务。

```sh
"$AB" ask codex --read-only --async --title "导出接口" --priority 5 --timeout 10m "检查分页边界"
"$AB" ask-claude --read-only --hold "复查接口错误路径"
"$AB" approve "$TASK_ID"
"$AB" ask agy --retest --async --depends "$TASK_ID" "按验收标准复测"
"$AB" queue status
"$AB" status --group "$GROUP_ID"
"$AB" status --agent codex --state running
"$AB" pool
```

- `ask codex` 和 `ask-codex` 等价，其他两个工具同理。使用 `--async` 或 `--hold` 时，单任务返回含 `task_id` 的对象，任务组返回数组，所有成员有同一 `group_id`。用 `status --task-id "$TASK_ID"` 取完整记录，包括目录、选项、结果、错误与外部会话 ID。列表只读取摘要，最多 200 条。
- `--depends` 只接受已存在的任务号，多个用逗号分隔。父任务全部完成后才能开跑。父任务失败、受阻、中断或取消，子任务变为 `blocked`。不会自动把上游正文传入下游。默认依赖只检查执行状态。对复测或审查依赖加 `--require-pass` 才会要求结论为 `PASS`。若上游在等待修复，依赖会跟随下一轮复查，直到通过或最终受阻。
- 优先级范围为 -100 至 100，数字大者优先。每种工具及总并发可设为 1 至 20，默认值都是 20。不同客户端在同一数据目录下共用总上限。`pool set claude 2` 只限制 Claude，`pool set total 3` 限制所有任务的总数。调低上限不会中断正在运行的任务。
- `ask codex --count 20 --async "独立审查"` 会将同一个要求交给 20 个独立会话。`ask-group --agents agy,agy,claude --async "复查"` 会启动两个 agy 和一个 Claude。每个任务都有独立的模型消耗。一次最多提交 20 个任务，更多任务可分批提交。同一个原会话的续接始终串行。若发起者本身也是桥内正在执行的任务，它也占一个名额。
- 登记和收发消息不占任务名额。每条 MCP 连接最多同时处理 32 个工具请求，长等待也占请求名额。窗口登记保留最近 200 条记录，使用不同 `session_id` 区分同一工具的多个窗口。
- `--timeout` 是每种工具的总时限，含校验、退避和重试，范围 1 秒到 24 小时，默认 30 分钟。`--retries 2` 允许额外尝试两次，默认不重试，最多 5 次。`--fallback agy,claude` 在原执行器失败后依次接力，保留任务号和工作目录，清除原工具的会话，使用提交时保存的接力工具设置。只读任务在接力后仍然只读。不会因取消自动接力。
- `--model` 和 `--effort` 覆盖看板中的对应字段。未设置的字段交给目标 CLI。任务完成后 `resume` 校验原发起者、来源窗口及目录，工具没有返回会话编号时会拒绝续接。手动 `handoff` 则新开任务，把原要求和部分结果传给另一工具。

```sh
"$AB" ask codex --write --retries 1 --verify 'go test ./...' "修复测试失败"
"$AB" handoff "$TASK_ID" claude "请独立检查原结论"
"$AB" ask-group --agents agy,claude --write --worktree HEAD --async "分别实现并验证"
"$AB" cleanup-worktree "$TASK_ID"
```

校验命令仅限本地 CLI 写任务。简单形式按空白拆分，不做 shell 展开。含空格参数可用 `--verify '["go","test","-run","Test A","./..."]'`。请只运行可信命令，验证进程使用本机用户权限。校验失败会把有限长度的输出交给下一次重试。工作树以指定提交分离检出，未提交文件不会复制。清理要求原始 HEAD 未变，且无脏文件、忽略文件、未跟踪文件或仍使用该目录的任务。存在新提交时由用户处理提交和目录，程序不会强制清理。

## 选择模型与控制任务

在看板的「设置 → 模型与权限」中为每个执行器配置 `deep`（深度思考）、`standard`（标准执行）、`lite`（轻量执行）及自定义档位。首次安装默认选择 `standard`。任务省略档位时沿用执行器的默认设置，技能派发时可按工作内容指定档位。空值交给 CLI 处理。批量任务分别解析每个执行器的配置，指定自定义名称时，所有参与者都需要有同名档位。

原 `fast` 改名为 `standard`，旧命令和 MCP 请求仍可使用 `fast`。原来另有不同配置的自定义 `standard` 会保留为 `standard-legacy`，重名时追加数字。原有 `lite` 保留模型和强度。缺少 `lite` 时，初始复制标准档的模型并把强度设为 `low`，保存后可独立修改。重置会清空三个档位的模型，将轻量档强度设为 `low`，其余强度跟随 CLI。升级后重新加载旧版 MCP 客户端并刷新看板。

```sh
"$AB" profiles
"$AB" ask agy --profile lite --read-only "按模块汇总已有测试报告中的失败用例"
"$AB" ask codex --profile standard --read-only --async "定位测试失败的原因"
"$AB" switch-profile "$TASK_ID" deep --reason "需要进一步定位并发冲突"
"$AB" status "$TASK_ID"
"$AB" pause "$TASK_ID"
"$AB" continue "$TASK_ID"
```

这些操作要在任务结束前完成。运行中切换或暂停需要已有可续接会话，会中断当前轮，已产生的文件改动会保留。切换单个模型用 `switch-model "$TASK_ID" "$MODEL_ID"`。受派方可在任务内省略 `switch-profile` 的任务号。切换历史见 `model_history`，耗时、重试和已上报的 Token 用量见 `runtime`。CLI 未上报用量时，不能据此认定消耗为零。

- 用 `progress --task-id "$TASK_ID" --stage testing "正在验证修复"` 报告进度。默认 300 秒无进展时提示。可用 `--idle-seconds` 调整，`--on-stall fail` 会停止当前执行器。
- `--quota-threshold 10` 在剩余额度达到预警线时提示。只有指定 `--quota-fallback agy,claude` 才会按额度交接。CLI 未提供可靠数据时，可用 `quota "$TASK_ID" 10` 主动报告剩余百分比。组内失败接手另用 `--takeover`，需要至少两种工具。
- `--done-marker DONE --max-turns 3` 要求普通任务在最后一行给出标记。若缺失，最多执行三轮，含首次调用。仅适用于持久会话。完成标记不能代替检查结论。

## 检查点与清理

在 Git 工作树根目录执行任务。手动检查点保存任务结束后**执行命令时**的工作副本。默认只含已跟踪文件，`--include-untracked` 还会加入未被忽略的新文件，请先检查是否含敏感数据。

```sh
"$AB" checkpoint "$TASK_ID"
# 将 CHECKPOINT_ID 设为上一步的 checkpoint_id
"$AB" restore-checkpoint "$TASK_ID" "$CHECKPOINT_ID"
# 用恢复命令返回的新任务号查看独立目录
"$AB" status "$RESTORE_TASK_ID"
"$AB" cleanup-worktrees "$RESTORE_TASK_ID"
# 核对预览后再执行
"$AB" cleanup-worktrees --apply "$RESTORE_TASK_ID"
```

恢复会创建独立工作树，不启动模型。批量清理也支持 `--group "$GROUP_ID"`，会跳过有改动或仍在使用的工作树。可写任务加 `--checkpoint-seconds 300` 每五分钟保存已跟踪文件，使用 `auto` 作为检查点编号恢复最新快照。

检查点保存在项目 Git 仓库的 `refs/agent-bridge/`，可用 `git for-each-ref refs/agent-bridge/` 核对。每个任务只更新一个自动引用，手动检查点各用独立引用。Git 对象仍会占用磁盘。数据库清理不会删除这些引用，历史任务记录过期后不能再通过其任务号恢复，请及时保留重要成果。

## 发信与团队协作

```sh
"$AB" session register --agent claude --name main --session review-window --cwd .
"$AB" send --from codex --to claude --to-session review-window "请检查测试范围"
"$AB" inbox --session review-window --peek claude
# 将 MESSAGE_ID 设为发信命令返回的 message_id
"$AB" send --from claude --session review-window --reply-to "$MESSAGE_ID" "已核对"
"$AB" inbox --wait 30s codex
"$AB" session close --agent claude --session review-window
"$AB" coord status
"$AB" coord claim --agent codex --term 0 --ttl 3m
"$AB" coord handoff --agent codex --term 1 --to agy
```

`reply-to` 使用消息编号，接收者和任务号跟随原消息。定向邮件仅由匹配的窗口读取，未定向邮件由先读取的窗口标记已读。协调者变更需要最新 `term`，过期后可重新认领，`renew` 续期，`release` 释放。租约用于协作分工，未限制其他同账户进程的操作权限。

默认身份从 `BRIDGE_FROM` 和 `BRIDGE_SESSION` 获取，也可识别 `CODEX_THREAD_ID`、`ANTIGRAVITY_CONVERSATION_ID` 或 `CLAUDE_CODE_SESSION_ID`。无上下文时默认为 user。窗口编号是回信地址，目标工具返回的 `session_id` 是续接会话，两者用途不同。

### 定向问答与在线状态

`session register` 创建普通收件箱。在目标原生对话中运行 `session bind` 后，`session list` 中的 `native=true` 表示支持唤醒和续接。用 `ask claude --target-session "$SESSION_ID" --read-only "继续之前的检查"` 向已绑定会话派活。使用绑定目录，不要同时指定 `--ephemeral`、独立工作树或上一任务。

- `question --to agy --wait 60 "哪一步受阻？"` 等待对应的 `reply_to`。超时后用 `question --message-id "$MESSAGE_ID" --wait 60` 续等，不会重复发送。`history` 查询已读和未读记录，不改变已读状态。
- `send --to-session "$SESSION_ID" --notify "请查看收件箱"` 可唤醒绑定窗口。用 `delivery "$MESSAGE_ID"` 查询投递结果。`rollcall` 向登记窗口询问进展，`rollcall --id "$ROLLCALL_ID"` 查询回复。
- 在登记窗口上报 `heartbeat --session "$SESSION_ID" --state idle --capabilities review,go`。MCP 连接每 30 秒刷新关联窗口，超过 90 秒无心跳会标为 `stale`。用 `match --capabilities review,go` 查看候选，或 `ask auto --capabilities review,go --read-only "检查接口"` 自动选取工具。自动选择不会直接续接某个窗口。

## 回调与复查

三种工具都能发起通知。请在原生会话中执行。若 MCP 没有继承会话编号，在发起窗口自己的终端中运行 `"$AB" bind`，把有效期 10 分钟的 `callback_key` 传给 MCP 请求。请勿写入任务正文或保存到仓库。

```sh
"$AB" ask agy --async --retest "按步骤复现并列出证据"
"$AB" ask claude --async --review --notify "审查数据校验"
# 只有已授权发起方修复并交回验证时才使用
"$AB" ask agy --async --retest --auto-fix --max-rounds 3 "核对导出结果"
# 在原发起会话完成修复后，传入失败那一轮的任务号
"$AB" recheck "$TASK_ID" --async "已修复空值处理，请按原要求复查"
```

检查者只读执行。唯一有效的结论行为 `VERDICT: PASS`、`VERDICT: FAIL` 或 `VERDICT: BLOCKED`，缺失、冲突或异常退出按受阻处理。单独使用 `--notify` 仅请求通知。`--auto-fix` 同时启用回调，由发起方核实证据、决定是否修复并提交下一轮。默认最多三轮，包含首次检查。仅在 `cycle_state=needs_fix` 时继续，已有 `next_task` 则查看该任务。

Codex 使用原线程队列。活跃的 agy 和 Claude 通过 Stop 钩子接收通知，参见 [agy 示例](../integrations/hooks/agy.json)和 [Claude 示例](../integrations/hooks/claude.json)。把示例合并到现有钩子配置，确认可执行文件路径正确。非活跃会话可能被重新唤醒并消耗模型额度。检查通过或取消时静默。投递明确失败时最多尝试三次，`unconfirmed` 时先检查收件箱，避免重复处理。

多人审查用 `ask-group --agents codex,agy --review --async "检查边界条件"`，随后用 `group-review "$GROUP_ID"` 汇总。默认要求全部通过，`--quorum` 可设最低通过人数。通过和失败意见并存时仍返回 `CONFLICT`。只有发生分歧时可用 `group-review --judge claude "$GROUP_ID"` 启动额外的只读复核，按返回的 `judge_task.task_id` 查询。

### 可选外部通知

在状态目录创建仅当前账户可读写的 `external.json`（权限 `0600`）。使用 `{"webhook":"https://example.com/notify"}` 或 `{"command":["/absolute/path/to/receiver"]}`，两者只能选一个。HTTP 明文仅限回环 IP。只有显式传 `--external-notify` 的任务才发送结束通知。接收方得到任务号、执行器、状态及可选结论。命令从标准输入接收 JSON。请勿把真实地址、令牌或配置文件提交到仓库。

### macOS 登录服务

`service plan` 预览配置，`service install` 安装并启动。先确认当前程序路径、状态目录和 PATH，停止占用默认端口的手动服务。用 `service status` 查看状态，`service stop`、`service start`、`service restart` 控制服务。新安装默认使用 `local.agent-bridge`。已有自定义启动项使用相同可执行文件和 `serve` 时，可以沿用原标识。安装不会覆盖现有配置，`service uninstall` 仅删除带管理标记的启动项，保留任务数据。

## MCP 与 HTTP

MCP 使用换行分隔的 JSON-RPC 2.0，工具清单由 `tools/list` 返回。常用参数如下。

| 工具 | 参数和作用 |
|---|---|
| `discover`、`pool` | 查看 CLI 可用性、并发与排队 |
| `delegate` | `agent` 搭配可选的 `count`，或用 `agents` 指定执行器列表，允许重复。传 `prompt` 和可信 `cwd`，立即返回任务号。还支持 `agent=auto`、`profile`、`review`、`target_session`、`timeout`（秒）、`previous_task`、`fallback`、`depends_on`、`retest`、`ephemeral` 等 |
| `status` | 指定 `task_id` 返回完整记录。可设 `wait_seconds` 为 0 至 600。超时返回当前记录，任务继续。省略编号时列出最近摘要 |
| `cancel` | 指定 `task_id` 取消任务。MCP 的请求取消只停止当前请求的等待 |
| `send`、`inbox` | 发信使用 `to_agent`、`content`，也可传 `reply_to`。收件支持 `session_id`、`peek` 和 `wait_seconds` |
| `session`、`coord` | 通过 `action` 管理窗口或协调租约 |
| `profiles`、`control` | 列出可用档位，暂停、继续、切换模型或档位 |
| `heartbeat`、`match`、`rollcall` | 上报窗口状态、匹配能力、收集窗口反馈 |
| `question`、`history`、`delivery` | 等待指定回复、查双向历史和消息投递状态 |
| `progress`、`quota` | 报告阶段和剩余额度 |
| `group_review`、`recheck` | 汇总审查、提交下一轮验证 |
| `checkpoint`、`restore_checkpoint`、`cleanup_worktrees` | 保存工作副本、恢复到新目录、预览或执行清理，需要可写入口 |

示例委派参数如下。把路径改为实际项目绝对路径。

```json
{"agent":"agy","write":false,"cwd":"/path/to/repo","prompt":"核对测试覆盖，列出证据","timeout":600}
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
- 机器重启后可运行 `recover`。服务启动、再次派活或等待中检查到执行器丢失时也会尝试恢复。默认将失去执行器的任务标记为 `interrupted`。启用 `--auto-resume` 且有可续接会话时，调度器可自动恢复最多三次。检查外部进程、工作目录和日志后再决定是否续接。尚未执行且满足条件的排队任务会继续。
- 数据目录必须私有，不能把整个项目或主目录设为状态目录。若日志被旧读事务阻塞，请退出持有快照的数据库客户端，然后运行 `gc`。不要手动删除正在使用的 WAL 文件。
