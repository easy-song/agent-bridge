package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-bridge/internal/api"
	"agent-bridge/internal/engine"
)

//go:embed static/*
var assets embed.FS

func token(dir string) (string, error) {
	path := filepath.Join(dir, "server.token")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		var buf [32]byte
		if _, err = rand.Read(buf[:]); err != nil {
			return "", err
		}
		if err = os.WriteFile(path, []byte(hex.EncodeToString(buf[:])+"\n"), 0600); err != nil {
			return "", err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(raw))
	if len(key) < 32 {
		return "", errors.New("invalid server.token")
	}
	return key, nil
}

func Serve(ctx context.Context, s api.Service, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("serve requires a loopback IP address")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	key, err := token(s.B.Dir)
	if err != nil {
		return err
	}
	if err = engine.Kick(s.B); err != nil {
		return err
	}
	go engine.Supervise(ctx, s.B)
	fmt.Fprintf(os.Stderr, "http://%s/  token file %s\n", ln.Addr(), filepath.Join(s.B.Dir, "server.token"))
	server := http.Server{Handler: handler(s, key), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { <-ctx.Done(); server.Close() }()
	err = server.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func handler(s api.Service, key string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]bool{"ok": true}) })
	for path, file := range map[string]string{
		"/{$}":        "index.html",
		"/app.js":     "app.js",
		"/app.css":    "app.css",
		"/bridge.svg": "bridge.svg",
	} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, assets, "static/"+file) })
	}
	auth := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
				http.Error(w, "unauthorized", 401)
				return
			}
			fn(w, r)
		}
	}
	mux.HandleFunc("POST /a2a", auth(func(w http.ResponseWriter, r *http.Request) {
		var q api.Request
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		if dec.Decode(&q) != nil || q.Version != "2.0" || q.Method == "" {
			write(w, api.Failure(nil, -32600, "invalid request"))
			return
		}
		result, err := s.Call(r.Context(), q.Method, q.Params)
		if err != nil {
			write(w, api.Failure(q.ID, -32602, err.Error()))
			return
		}
		write(w, api.Response(q.ID, result))
	}))
	mux.HandleFunc("GET /settings", auth(settings(s.B)))
	mux.HandleFunc("POST /settings", auth(settings(s.B)))
	mux.HandleFunc("GET /monitor/snapshot", auth(snapshot(s)))
	mux.HandleFunc("GET /events", auth(stream(s)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		mux.ServeHTTP(w, r)
	})
}
func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
