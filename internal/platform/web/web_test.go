package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>app</title>"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "assets", "app-abc.js"), []byte("console.log(1)"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "sw.js"), []byte("//sw"), 0o644))
	must(os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("nope"), 0o644))
	h, err := Handler(dir)
	must(err)

	get := func(p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec
	}
	if r := get("/assets/app-abc.js"); r.Code != 200 || !strings.Contains(r.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %v", r.Code, r.Header())
	}
	if r := get("/sw.js"); r.Code != 200 || r.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw: %d %v", r.Code, r.Header())
	}
	for _, p := range []string{"/", "/t/AbCdEfGh", "/waiter/sessions/x", "/s/123/cart", "/admin/menu"} {
		r := get(p)
		if r.Code != 200 || !strings.Contains(r.Body.String(), "<title>app</title>") || r.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: %d %q", p, r.Code, r.Body.String())
		}
	}
	for _, p := range []string{"/assets/missing.js", "/api/v1/nope", "/ws", "/../secret.txt", "/%2e%2e/secret.txt"} {
		if r := get(p); r.Code != 404 || strings.Contains(r.Body.String(), "nope\n") || strings.Contains(r.Body.String(), "<title>") {
			t.Fatalf("%s should 404 as JSON, got %d %q", p, r.Code, r.Body.String())
		}
	}
	if _, err := Handler(t.TempDir()); err == nil {
		t.Fatal("a directory without index.html must be refused")
	}
}
