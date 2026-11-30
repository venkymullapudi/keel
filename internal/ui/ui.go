// Package ui serves the local Keel dashboard.
package ui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"time"

	"github.com/venkymullapudi/keel/internal/core"
)

//go:embed static
var static embed.FS

// Handler returns the dashboard's HTTP handler.
func Handler(w *core.Workspace) http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/state", func(rw http.ResponseWriter, r *http.Request) {
		s, err := w.Build(r.URL.Query().Get("base"), r.URL.Query().Get("advice") != "0")
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(rw).Encode(s)
	})
	return mux
}

// Serve blocks serving the dashboard on addr.
func Serve(addr string, w *core.Workspace) error {
	srv := &http.Server{Addr: addr, Handler: Handler(w), ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}
