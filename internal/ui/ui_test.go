package ui_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/core"
	"github.com/venkymullapudi/keel/internal/testutil"
	"github.com/venkymullapudi/keel/internal/ui"
)

func TestDashboard(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("a.go", "package a\n")
	tr.Commit("init")
	w, err := core.Open(tr.Dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ui.Handler(w))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("index: %v %v", res, err)
	}
	res, err = http.Get(srv.URL + "/api/state")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("state: %v %v", res, err)
	}
	var s core.Snapshot
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	if s.Branch != "main" || !strings.Contains(s.Author, "Tester") || len(s.Log) != 1 {
		t.Fatalf("snapshot %+v", s)
	}
}
