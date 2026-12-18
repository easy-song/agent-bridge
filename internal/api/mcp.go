package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"

	"agent-bridge/internal/version"
)

type Request struct {
	Version string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	ID      json.RawMessage `json:"id"`
	Params  json.RawMessage `json:"params"`
}

func Response(id json.RawMessage, result any) object {
	return object{"jsonrpc": "2.0", "id": id, "result": result}
}
func Failure(id json.RawMessage, code int, msg string) object {
	return object{"jsonrpc": "2.0", "id": id, "error": object{"code": code, "message": msg}}
}
func (s Service) MCP(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	go s.B.PulseHost(ctx, os.Getpid())
	enc := json.NewEncoder(out)
	var output, mu sync.Mutex
	var wg sync.WaitGroup
	pending := map[string]context.CancelFunc{}
	send := func(resp object) {
		output.Lock()
		defer output.Unlock()
		if err := enc.Encode(resp); err != nil {
			cancelAll()
		}
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 8192), 1<<20)
	for sc.Scan() {
		var r Request
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			send(Failure(nil, -32700, "parse error"))
			continue
		}
		if r.Version != "2.0" || r.Method == "" {
			send(Failure(nil, -32600, "invalid request"))
			continue
		}
		if len(r.ID) == 0 {
			if r.Method == "notifications/cancelled" {
				var p struct {
					ID json.RawMessage `json:"requestId"`
				}
				if json.Unmarshal(r.Params, &p) == nil {
					mu.Lock()
					if stop := pending[string(p.ID)]; stop != nil {
						stop()
					}
					mu.Unlock()
				}
			}
			continue
		}
		if r.Method != "tools/call" {
			send(s.rpc(ctx, r))
			continue
		}
		key := string(r.ID)
		mu.Lock()
		if pending[key] != nil || len(pending) >= 32 {
			mu.Unlock()
			send(Failure(r.ID, -32600, "duplicate id or too many concurrent requests"))
			continue
		}
		callCtx, stop := context.WithCancel(ctx)
		pending[key] = stop
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer stop()
			result := s.rpc(callCtx, r)
			mu.Lock()
			delete(pending, key)
			mu.Unlock()
			send(result)
		}()
	}
	cancelAll()
	wg.Wait()
	return sc.Err()
}

func (s Service) rpc(ctx context.Context, r Request) object {
	switch r.Method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(r.Params, &p)
		switch p.Version {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			p.Version = "2025-06-18"
		}
		return Response(r.ID, object{"protocolVersion": p.Version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "agent-bridge", "version": version.Version}})
	case "ping":
		return Response(r.ID, object{})
	case "tools/list":
		return Response(r.ID, object{"tools": Tools()})
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		if json.Unmarshal(r.Params, &p) != nil || p.Name == "" {
			return Failure(r.ID, -32602, "missing tool name")
		}
		data, err := s.Call(ctx, p.Name, p.Arguments)
		if errors.Is(err, context.Canceled) {
			return Failure(r.ID, -32800, "request cancelled")
		}
		raw, e := json.Marshal(data)
		if e != nil {
			err = e
		}
		if err != nil {
			raw = []byte(err.Error())
		}
		return Response(r.ID, object{"content": []object{{"type": "text", "text": string(raw)}}, "isError": err != nil})
	}
	return Failure(r.ID, -32601, "method not found")
}
