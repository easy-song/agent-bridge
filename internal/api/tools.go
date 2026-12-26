package api

import (
	"agent-bridge/internal/board"
	"strings"
)

type object = map[string]any
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       object `json:"inputSchema"`
}

func tool(name, desc, fields string, required ...string) Tool {
	props := object{}
	for _, field := range strings.Fields(fields) {
		typ := "string"
		switch field {
		case "remaining_percent", "before_id", "max_turns", "checkpoint_seconds", "quota_threshold", "idle_seconds", "message_id", "quorum", "max_rounds", "count", "timeout", "retries", "priority", "wait_seconds", "reply_to", "expected_term", "ttl", "limit":
			typ = "integer"
		case "auto_resume", "external_notify", "takeover", "require_pass", "include_untracked", "apply", "review", "auto_fix", "write", "peek", "ephemeral", "retest", "notify":
			typ = "boolean"
		case "capabilities", "task_ids", "quota_fallback", "agents", "depends_on", "fallback":
			typ = "array"
		}
		spec := object{"type": typ}
		if typ == "array" {
			spec["items"] = object{"type": "string"}
		}
		switch field {
		case "agent":
			if name == "delegate" {
				spec["enum"] = append(append([]string{}, board.Agents...), "auto")
			}
		case "agents", "fallback", "quota_fallback":
			spec["items"] = object{"type": "string", "enum": board.Agents}
			if field == "quota_fallback" {
				spec["description"] = "仅在额度或限流错误时按顺序交接，沿用相同工作区"
			}
			if field == "agents" {
				spec["minItems"], spec["maxItems"] = 1, board.MaxParallel
				spec["description"] = "每一项启动一个独立任务，允许重复。与 agent 和 count 互斥。"
			}
		case "idle_seconds":
			spec["minimum"], spec["maximum"] = 1, 86400
			spec["description"] = "无活动告警秒数，默认 300"
		case "on_stall":
			spec["enum"] = []string{"warn", "fail"}
			spec["description"] = "默认仅提醒。fail 会中止这一执行器并允许按 fallback 接力"
		case "auto_resume":
			spec["description"] = "显式允许在进程中断后续接原会话，最多恢复三次"
		case "require_pass":
			spec["description"] = "仅允许全部检查依赖通过后执行，等待已开启的复查链"
		case "checkpoint_seconds":
			spec["description"] = "可写任务定期保存已跟踪文件到检查点 auto，默认关闭"
		case "quota_threshold":
			spec["description"] = "剩余额度百分比预警线，设置 quota_fallback 时提前交接"
		case "takeover":
			spec["description"] = "组内失败时按成员顺序由其他执行器接手"
		case "done_marker":
			spec["description"] = "仅在需要时指定最后一行完成标记，缺失时续接原会话，默认上限 3 次"
		case "external_notify":
			spec["description"] = "向本机配置的通知渠道发送任务号与最后状态，不含正文"
		case "profile":
			spec["description"] = "按任务选择 deep（深度思考）、standard（标准执行，兼容 fast）、lite（轻量执行，步骤明确且易核验）或自定义名称。未指定时沿用原任务或 Agent 默认。"
		case "reason":
			spec["description"] = "可选，简述为什么切换，例如遇到设计分歧或方案已明确。"
		case "target_session":
			spec["description"] = "通过 session bind 登记的原生会话编号，沿用该会话目录"
		case "judge":
			spec["enum"] = board.Agents
			spec["description"] = "可选。仅在存在分歧时明确指定复核人，另开一次只读审查"
		case "count":
			spec["minimum"], spec["maximum"] = 1, board.MaxParallel
			spec["description"] = "与 agent 搭配使用，将相同要求发给指定数量的独立会话。默认 1，每份任务单独消耗额度。"
		case "cwd":
			spec["description"] = "工作目录绝对路径，续接可省略"
		case "previous_task":
			spec["description"] = "续接同一发起者、目录和执行器的原任务"
		case "write":
			spec["description"] = "明确只读时必须传 false。省略时沿用看板或 CLI 权限，可能允许写入。编辑须经授权。"
		case "effort":
			spec["description"] = "本次任务的思考强度，留空时按看板或 CLI 默认值"
		case "retest":
			spec["description"] = "只读复测，status 返回 verdict"
		case "notify":
			if name == "question" || name == "rollcall" || name == "send" {
				spec["description"] = "唤醒绑定的目标窗口，默认只投递到收件箱"
				break
			}
			spec["description"] = "明确要求时主动唤醒原 Codex、agy 或 Claude 会话。仅检查通过时静默"
		case "review":
			spec["description"] = "只读代码审查，返回 verdict。不会自动开启修复"
		case "auto_fix":
			spec["description"] = "仅在用户明确要求修复后再次测试或审查时设为 true。发起方判断、修复后用 recheck 继续，默认共三轮"
		case "max_rounds":
			spec["minimum"] = 1
			spec["description"] = "仅在 auto_fix=true 时指定，总轮数包含首次检查，默认为 3"
		case "callback_key":
			spec["description"] = "未绑定时，通过发起方自己的 shell 运行 agent-bridge bind 获得，不能填对话编号"
		case "ephemeral":
			spec["description"] = "不保存外部工具会话，仅适用于新建的 Codex 或 Claude 任务"
		case "timeout":
			spec["description"] = "每个执行器的总秒数，默认 1800"
		case "wait_seconds":
			spec["minimum"] = 0
			spec["maximum"] = 600
		case "action":
			if name == "control" {
				spec["enum"] = []string{"pause", "continue", "switch_model", "switch_profile"}
			} else if name == "coord" {
				spec["enum"] = []string{"status", "claim", "renew", "handoff", "release"}
			} else {
				spec["enum"] = []string{"list", "bind", "register", "close"}
			}
		}
		props[field] = spec
	}
	in := object{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		in["required"] = required
	}
	return Tool{name, desc, in}
}
func Tools() []Tool {
	return []Tool{
		tool("discover", "列出本机支持的三种工具及安装状态。", ""),
		tool("delegate", "仅按授权派活。用 agent 和可选 count，或用 agents 指定一组任务。异步返回任务号。多人编辑需 worktree_base。", "agent count agents prompt cwd title write ephemeral retest review auto_fix max_rounds notify callback_key profile model effort from_agent from_session timeout retries priority depends_on fallback quota_fallback idle_seconds on_stall target_session previous_task worktree_base auto_resume require_pass checkpoint_seconds quota_threshold takeover done_marker max_turns capabilities external_notify", "prompt"),
		tool("recheck", "仅用于已显式开启的闭环。核实失败并修复后发起下一轮，自动沿用原要求、目录和会话。prompt 可附修复说明。", "task_id prompt callback_key from_session profile", "task_id"),
		tool("status", "传 task_id 取结果，可等待。省略时列最近任务，支持分组和状态筛选。", "task_id group_id from_agent agent state limit wait_seconds"),
		tool("cancel", "取消指定任务。", "task_id", "task_id"),
		tool("pool", "查看并发上限和排队情况。", ""),
		tool("send", "发送消息，或用 reply_to 回复原发信人。", "to_agent to_session from_agent from_session task_id content reply_to notify callback_key", "content"),
		tool("inbox", "接收未读消息和任务结果，peek 不标已读。", "agent session_id message_id peek wait_seconds limit"),
		tool("session", "bind 将当前真实会话登记为可唤醒和续接。register 仅登记信箱。", "action agent session_id name cwd callback_key", "action"),
		tool("profiles", "查看可选的模型配置和默认档位。受派 Agent 也可查询自身任务编号和当前配置。", "agent"),
		tool("control", "暂停、继续或自主升降档。switch_profile 配合 profile 和可选 reason；受派方可省略 task_id 操作自身。会中断本轮并在原会话续接，先保存进度。", "task_id action model profile reason", "action"),
		tool("quota", "汇报剩余额度百分比。达到配置的阈值时预警或交接。", "task_id remaining_percent", "remaining_percent"),
		tool("match", "按能力、心跳和空闲名额推荐执行器。可在 delegate 使用 agent=auto。", "capabilities"),
		tool("heartbeat", "更新已登记窗口的在线状态和能力。state 可选 online, idle, busy, offline。", "session_id state capabilities"),
		tool("history", "按窗口和任务双向查询历史消息，包含已读，用 before_id 翻页。", "agent session_id task_id before_id limit"),
		tool("question", "发送问题并等待匹配 reply_to 的回复。超时后用返回的 message_id 继续等，不会重发。", "to_agent to_session content message_id task_id wait_seconds notify callback_key from_session"),
		tool("rollcall", "向各登记窗口点名，默认仅发信。传 rollcall_id 查询回复、等待及超时情况。", "rollcall_id content notify ttl callback_key"),
		tool("progress", "汇报进展或阻塞，默认使用 BRIDGE_TASK_ID。", "task_id stage content", "content"),
		tool("delivery", "查询唤醒消息投递结果。", "message_id", "message_id"),
		tool("group_review", "汇总 agents + review=true 的审查，默认全部通过。有分歧时可指定 judge。", "group_id quorum judge", "group_id"),
		tool("checkpoint", "保存终态任务的 Git 工作区快照。默认仅跟踪文件，include_untracked 包含未忽略的新文件。", "task_id include_untracked", "task_id"),
		tool("restore_checkpoint", "恢复到新隔离工作树，返回任务号，用 status 查看目录。", "task_id checkpoint_id", "task_id", "checkpoint_id"),
		tool("cleanup_worktrees", "按组或任务列表预览工作树清理。明确传 apply=true 才执行，跳过脏目录和仍在使用的目录。", "group_id task_ids apply"),
		tool("coord", "查询协调者或变更租约，变更时传入刚查到的 expected_term。", "action agent to_agent expected_term ttl", "action"),
	}
}
