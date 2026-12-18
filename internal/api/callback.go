package api

import (
	"errors"
	"os"

	"agent-bridge/internal/board"
)

// BindNative is a local CLI action only. A routing label from tools/call is
// deliberately insufficient to resume an arbitrary model conversation.
func BindNative(b *board.Board) (any, error) {
	agent, id := Identity()
	if !board.Agent(agent) || !threadID.MatchString(id) {
		return nil, errors.New("run agent-bridge bind in the originating Codex, agy or Claude session")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	key, err := b.Bind(agent, id, cwd)
	if err != nil {
		return nil, err
	}
	return map[string]any{"agent": agent, "callback_key": key, "expires_in": 600}, nil
}

func (s Service) routeCallback(spec *board.Spec) error {
	if spec.CallbackDir != "" || spec.OriginPID != 0 || spec.OwnerLaunch != "" {
		return errors.New("callback_dir is set by the host")
	}
	if spec.From == "" {
		spec.From = s.From
	}
	if !spec.Notify && !spec.AutoFix {
		if spec.Binding != "" {
			return errors.New("callback_key requires notify or auto_fix")
		}
		if spec.Source == "" {
			spec.Source = s.Source
		}
		return nil
	}
	if !board.Agent(s.From) || spec.From != s.From {
		return errors.New("notify requires a bound Codex, agy or Claude origin")
	}
	origin, dir := s.Source, ""
	if spec.Binding != "" {
		id, path, err := s.B.Bound(spec.Binding, s.From)
		if err != nil {
			return err
		}
		if origin != "" && origin != id {
			return errors.New("binding does not match the current conversation")
		}
		origin, dir = id, path
	}
	if !threadID.MatchString(origin) || spec.Source != "" && spec.Source != origin {
		return errors.New("notify requires the current session UUID. If MCP has no session, run agent-bridge bind in your own shell and pass callback_key")
	}
	if s.MCPHost && s.From != "codex" {
		spec.OriginPID = os.Getpid()
	}
	spec.Source = origin
	spec.CallbackDir = dir
	if spec.CallbackDir == "" && spec.Previous == "" {
		spec.CallbackDir, _ = os.Getwd()
	}
	spec.Notify = true
	return nil
}
