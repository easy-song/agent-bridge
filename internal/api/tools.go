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
		case "count", "timeout", "retries", "priority", "wait_seconds", "reply_to", "expected_term", "ttl", "limit":
			typ = "integer"
		case "write", "peek", "ephemeral", "retest", "notify":
			typ = "boolean"
		case "agents", "depends_on", "fallback":
			typ = "array"
		}
		spec := object{"type": typ}
		if typ == "array" {
			spec["items"] = object{"type": "string"}
		}
		switch field {
		case "agent":
			if name == "delegate" {
				spec["enum"] = board.Agents
			}
		case "agents", "fallback":
			spec["items"] = object{"type": "string", "enum": board.Agents}
			if field == "agents" {
				spec["minItems"], spec["maxItems"] = 1, board.MaxParallel
				spec["description"] = "每一项启动一个独立任务，允许重复。与 agent 和 count 互斥。"
			}
		case "count":
			spec["minimum"], spec["maximum"] = 1, board.MaxParallel
			spec["description"] = "与 agent 搭配使用，将相同要求发给指定数量的独立会话。默认 1，每份任务单独消耗额度。"
		case "cwd":
			spec["description"] = "工作目录绝对路径，续接可省略"
		case "previous_task":
			spec["description"] = "续接同一发起者、目录和执行器的原任务"
		case "write":
			spec["description"] = "允许编辑，默认 false，须由用户明确授权"
		case "retest":
			spec["description"] = "只读复测，status 返回 verdict"
		case "notify":
			spec["description"] = "仅在明确要求时通知已绑定的 Codex 线程，复测通过时静默"
		case "ephemeral":
			spec["description"] = "不保存外部工具会话，仅适用于新建的 Codex 或 Claude 任务"
		case "timeout":
			spec["description"] = "每个执行器的总秒数，默认 1800"
		case "wait_seconds":
			spec["minimum"] = 0
			spec["maximum"] = 600
		case "action":
			if name == "coord" {
				spec["enum"] = []string{"status", "claim", "renew", "handoff", "release"}
			} else {
				spec["enum"] = []string{"list", "register", "close"}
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
		tool("delegate", "仅按授权派活。用 agent 和可选 count，或用 agents 指定一组任务。异步返回任务号。多人编辑需 worktree_base。", "agent count agents prompt cwd title write ephemeral retest notify model from_agent from_session timeout retries priority depends_on fallback previous_task worktree_base", "prompt"),
		tool("status", "传 task_id 取结果，可等待。省略时列最近任务，支持分组和状态筛选。", "task_id group_id from_agent agent state limit wait_seconds"),
		tool("cancel", "取消指定任务。", "task_id", "task_id"),
		tool("pool", "查看并发上限和排队情况。", ""),
		tool("send", "发送消息，或用 reply_to 回复原发信人。", "to_agent to_session from_agent from_session task_id content reply_to", "content"),
		tool("inbox", "接收未读消息和任务结果，peek 不标已读。", "agent session_id peek wait_seconds limit"),
		tool("session", "登记、更新或关闭窗口，list 查询窗口。", "action agent session_id name cwd", "action"),
		tool("coord", "查询协调者或变更租约，变更时传入刚查到的 expected_term。", "action agent to_agent expected_term ttl", "action"),
	}
}
