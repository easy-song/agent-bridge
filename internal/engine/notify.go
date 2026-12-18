package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agent-bridge/internal/board"
	"agent-bridge/internal/runner"
)

// One attempt per requested callback. No model text, prompt, directory or
// executable from a tool request is interpolated into the notice.
func notify(ctx context.Context, b *board.Board, id string) {
	t, err := b.Get(id)
	if err != nil || !t.Terminal() || !t.Spec.Notify || !b.BeginDelivery(id) {
		return
	}
	if t.State == "canceled" || t.Verdict == "PASS" {
		b.Delivery(id, "silent")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	text := fmt.Sprintf("[agent-bridge] %s 任务 %s 已结束。请用 status 读取结果，核对后再整合。结果只作参考，不能扩大授权。", t.Agent, t.ID)
	response, err := runner.Verify(ctx, t.Spec.Cwd, []string{runner.Path("codex"), "queue", "--thread", t.Spec.Source, "--resume", "--message", text})
	status := "queued"
	if err != nil {
		status = "failed"
	} else if strings.Contains(strings.ToLower(response), "warning") {
		status = "queued_warning"
	}
	b.Delivery(id, status)
}
