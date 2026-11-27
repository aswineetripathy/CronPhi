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

func TestGameBuildServing(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>app</title>"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "games", "abc123"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "games", "abc123", "index.html"), []byte("<!doctype html><title>game</title>"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "games", "abc123", "index.wasm"), []byte("\x00asm-plain"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "games", "abc123", "index.wasm.br"), []byte("brotli-bytes"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "games", "abc123", "index.pck"), []byte("GDPC"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "games", "current.json"), []byte(`{"version":"abc123"}`), 0o644))
	h, err := Handler(dir)
	must(err)
	get := func(p, enc string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", p, nil)
		if enc != "" {
			r.Header.Set("Accept-Encoding", enc)
		}
		w := httptest.NewRecorder()
		// The global security middleware sets DENY; the game page must be able to replace it.
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
		return w
	}
	// Brotli when accepted; the type is the original file's, never sniffed from compressed bytes.
	w := get("/games/abc123/index.wasm", "gzip, deflate, br")
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "br" || w.Body.String() != "brotli-bytes" ||
		w.Header().Get("Content-Type") != "application/wasm" || w.Header().Get("Vary") != "Accept-Encoding" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("brotli wasm: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	w = get("/games/abc123/index.wasm", "gzip")
	if w.Header().Get("Content-Encoding") != "" || w.Body.String() != "\x00asm-plain" || w.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("plain wasm: %v %q", w.Header(), w.Body.String())
	}
	if w := get("/games/abc123/index.wasm", "br;q=0"); w.Header().Get("Content-Encoding") != "" {
		t.Fatal("br;q=0 means no Brotli")
	}
	if w := get("/games/abc123/index.pck", "br"); w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("pck: %v", w.Header())
	}
	// The game page: WebAssembly allowed, framed by our own pages only.
	w = get("/games/abc123/index.html", "br")
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "'wasm-unsafe-eval'") || !strings.Contains(csp, "frame-ancestors 'self'") || strings.Contains(csp, "'unsafe-eval'") ||
		w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("game page headers: %v", w.Header())
	}
	// The app itself still can't be framed or run WebAssembly.
	w = get("/s/123", "")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "wasm") {
		t.Fatalf("app CSP %q", csp)
	}
	if w := get("/games/current.json", "br"); w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("current.json names the newest build and is never cached: %v", w.Header())
	}
	if w := get("/games/abc123/missing.js", ""); w.Code != 404 {
		t.Fatalf("missing game file: %d", w.Code)
	}
}
