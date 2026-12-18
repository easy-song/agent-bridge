package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"agent-bridge/internal/board"
)

// Settings are local administrative controls. Do not expose them as MCP tools
// or as methods that an agent could invoke through /a2a.
func settings(b *board.Board) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var changes []board.Settings
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&changes) != nil || dec.Decode(new(any)) != io.EOF {
				http.Error(w, "设置格式无效", http.StatusBadRequest)
				return
			}
			if err := b.SaveSettings(changes); err != nil {
				if errors.Is(err, board.ErrSettingsConflict) {
					http.Error(w, err.Error(), http.StatusConflict)
				} else {
					http.Error(w, "无法保存，请检查模型名称、思考强度和磁盘空间。", http.StatusBadRequest)
				}
				return
			}
			write(w, map[string]bool{"saved": true})
			return
		}
		defaults, err := b.Settings()
		if err != nil {
			http.Error(w, "无法读取设置", http.StatusInternalServerError)
			return
		}
		write(w, map[string]any{"agents": defaults, "efforts": board.Efforts})
	}
}
