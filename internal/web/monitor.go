package web

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"agent-bridge/internal/api"
	"agent-bridge/internal/board"
)

func snapshot(s api.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		seq, err := s.B.Latest()
		if err != nil {
			http.Error(w, "database unavailable", 500)
			return
		}
		tasks, err := s.B.List(board.Filter{Limit: 80})
		if err != nil {
			http.Error(w, "database unavailable", 500)
			return
		}
		for i := range tasks {
			tasks[i].Title = ""
			if tasks[i].State == "running" {
				if p, e := s.B.Activity(tasks[i].ID); e == nil && p != nil {
					tasks[i].Stalled = p.Stalled
				}
			}
		}
		pool, err := s.B.Pool()
		if err != nil {
			http.Error(w, "database unavailable", 500)
			return
		}
		disk, err := s.B.Meter()
		if err != nil {
			http.Error(w, "storage unavailable", 500)
			return
		}
		defaults, err := s.B.Settings()
		if err != nil {
			http.Error(w, "settings unavailable", 500)
			return
		}
		write(w, map[string]any{"seq": seq, "tasks": tasks, "pool": pool, "storage": disk, "agents": api.Cards(), "defaults": defaults, "allow_write": s.AllowWrite})
	}
}

// The browser requests a redacted snapshot only when the event cursor advances.
func stream(s api.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		seq, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		w.Header().Set("Content-Type", "text/event-stream")
		rc := http.NewResponseController(w)
		if rc.Flush() != nil {
			return
		}
		for {
			ch, err := s.B.Changes()
			if err != nil {
				return
			}
			last, err := s.B.Latest()
			if err != nil {
				return
			}
			if last != seq {
				seq = last
				rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err = fmt.Fprintf(w, "data: %d\n\n", seq); err != nil {
					return
				}
				if rc.Flush() != nil {
					return
				}
				rc.SetWriteDeadline(time.Time{})
			}
			select {
			case <-r.Context().Done():
				return
			case <-ch:
			}
		}
	}
}
