// Package ui serves the local Keel dashboard.
package ui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/venkymullapudi/keel/internal/advise"
	"github.com/venkymullapudi/keel/internal/ai"
	"github.com/venkymullapudi/keel/internal/auto"
	"github.com/venkymullapudi/keel/internal/core"
)

//go:embed static
var static embed.FS

// AdviceTTL is how long history analysis is cached; the dashboard polls every
// few seconds and walking hundreds of commits each time would be wasteful.
var AdviceTTL = time.Minute

type adviceCache struct {
	mu   sync.Mutex
	at   time.Time
	head string
	val  []advise.Advice
}

func (c *adviceCache) get(w *core.Workspace) ([]advise.Advice, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	head, _ := w.Repo.Run("rev-parse", "HEAD")
	if c.val != nil && head == c.head && time.Since(c.at) < AdviceTTL {
		return c.val, nil
	}
	v, err := advise.Run(w.Repo, advise.Options{})
	if err != nil {
		return nil, err
	}
	// AI suggestions come from the last automatic run (never fetched per poll)
	if cached := auto.LoadCache(w); cached != nil {
		var sugg []ai.Suggestion
		for _, a := range cached.Advice {
			if a.Source == "ai" {
				sugg = append(sugg, ai.Suggestion{Kind: a.Kind, Title: a.Title, Detail: a.Detail, Path: a.Path, Impact: impact(a.Weight)})
			}
		}
		v = auto.Merge(v, sugg)
	}
	if v == nil {
		v = []advise.Advice{}
	}
	c.val, c.at, c.head = v, time.Now(), head
	return v, nil
}

// Handler returns the dashboard's HTTP handler.
func Handler(w *core.Workspace) http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	cache := &adviceCache{}
	mux.HandleFunc("/api/state", func(rw http.ResponseWriter, r *http.Request) {
		s, err := w.Build(r.URL.Query().Get("base"), false)
		if err == nil && r.URL.Query().Get("advice") != "0" {
			s.Advice, err = cache.get(w)
		}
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

func impact(weight int) string {
	switch {
	case weight >= 50:
		return "high"
	case weight >= 35:
		return "medium"
	}
	return "low"
}
