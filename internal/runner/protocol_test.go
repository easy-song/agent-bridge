package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestOnlyFinalAnswer(t *testing.T) {
	for _, tc := range []struct {
		input string
		ok    bool
	}{
		{"", false}, {`{"type":"turn.failed","error":{"message":"no"}}`, false},
		{"plain text", false}, {`{"type":"turn.completed"}`, true},
	} {
		line := `{"type":"thread.started","thread_id":"thread"}
{"type":"item.completed","item":{"type":"agent_message","text":"draft"}}
{"type":"item.completed","item":{"type":"agent_message","text":"final"}}
` + tc.input
		var id string
		got, err := parseCodex(bufio.NewScanner(strings.NewReader(line)), func(s string) error { id = s; return nil })
		if (err == nil) != tc.ok || tc.ok && got != "final" || id != "thread" {
			t.Fatal(tc, got, id, err)
		}
	}
}

func TestReverseRequestID(t *testing.T) {
	in := strings.NewReader(`{"id":"1","method":"session/request_permission"}
{"id":"1","result":{"ignore":true}}
{"method":"session/update","params":{"sessionId":"t","update":{"sessionUpdate":"tool_call","content":[]}}}
{"method":"session/update","params":{"sessionId":"t","update":{"sessionUpdate":"tool_call_update","content":[{"type":"content","content":{"type":"text","text":"not an answer"}}]}}}
{"method":"session/update","params":{"sessionId":"other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"other"}}}}
{"method":"session/update","params":{"sessionId":"t","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"right"}}}}
{"id":1,"result":{"stopReason":"end_turn"}}
`)
	var out bytes.Buffer
	p := peer{session: "t", in: bufio.NewScanner(in), out: json.NewEncoder(&out)}
	got, err := p.call("session/prompt", object{})
	if err != nil || !strings.Contains(string(got), "end_turn") || p.answer.String() != "right" || !strings.Contains(out.String(), `"id":"1"`) || !strings.Contains(out.String(), "cancelled") {
		t.Fatal(err, string(got), p.answer.String(), out.String())
	}
}

func TestCaptureBound(t *testing.T) {
	var b = capture{limit: 42}
	n, err := io.Copy(&b, io.LimitReader(strings.NewReader(strings.Repeat("s", 8192)), 8000))
	if err != nil || n != 8000 || b.Len() != 42 || !b.overflow {
		t.Fatal(n, b.Len(), err)
	}
	if Clip("🐼123", 3) != "…" {
		t.Fatal("split UTF8 code point")
	}
}
