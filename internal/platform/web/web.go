// Package web serves the built React apps (guest PWA and waiter app) from WEB_DIR, same-origin with
// the API so the refresh cookie and WebSocket need no CORS.
package web

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// csp allows only same-origin scripts, styles (React inline styles), connections (API, WebSocket) and
// workers; dish photos may come from any HTTPS host.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data: blob:; " +
	"connect-src 'self'; worker-src 'self'; manifest-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'self'; frame-ancestors 'none'"

// gameCSP is for the game page (/games/<version>/index.html), which the guest app shows in a
// same-origin iframe: the Godot engine compiles WebAssembly ('wasm-unsafe-eval', which allows only
// WebAssembly compilation, not JavaScript eval) and may be framed by our own pages only.
const gameCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; " +
	"connect-src 'self'; worker-src 'self'; font-src 'self'; media-src 'self' blob:; object-src 'none'; base-uri 'self'; " +
	"form-action 'self'; frame-ancestors 'self'"

// Handler serves files from dir, falling back to index.html for app routes (/t/…, /s/…, /waiter/…).
// It answers API and WebSocket paths with the JSON 404 so they never return HTML.
func Handler(dir string) (http.Handler, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if _, err := root.Stat("index.html"); err != nil {
		return nil, errors.New("WEB_DIR has no index.html (run npm run build in web/)")
	}
	return httpx.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		p := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(p, "/api/") || p == "/api" || p == "/ws" {
			return httpx.NotFound("route")
		}
		rel := strings.TrimPrefix(p, "/")
		if rel != "" && rel != "index.html" {
			if f, err := root.Open(rel); err == nil {
				defer f.Close()
				st, err := f.Stat()
				if err == nil && st.Mode().IsRegular() {
					h := w.Header()
					// Pre-compressed copies (build output: file.br) are served when the browser
					// takes Brotli (PRD 7.1: the game build ships pre-compressed).
					if br := rel + ".br"; acceptsBrotli(r) {
						if bf, err := root.Open(br); err == nil {
							if bst, err := bf.Stat(); err == nil && bst.Mode().IsRegular() {
								defer bf.Close()
								f, st = bf, bst
								h.Set("Content-Encoding", "br")
							} else {
								bf.Close()
							}
						}
					}
					if strings.HasSuffix(rel, ".br") || fileExists(root, rel+".br") {
						h.Add("Vary", "Accept-Encoding")
					}
					if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
						h.Set("Content-Type", ct) // never sniffed from compressed bytes
					} else {
						h.Set("Content-Type", "application/octet-stream")
					}
					switch {
					case strings.HasPrefix(rel, "games/") && strings.HasSuffix(rel, ".html"):
						h.Set("Content-Security-Policy", gameCSP)
						h.Set("X-Frame-Options", "SAMEORIGIN")
						h.Set("Cache-Control", "public, max-age=31536000, immutable")
					case rel == "games/current.json":
						h.Set("Cache-Control", "no-cache") // points at the newest build
					case strings.HasPrefix(rel, "assets/"), strings.HasPrefix(rel, "games/"):
						// Content-hashed names, or a versioned game build directory.
						h.Set("Cache-Control", "public, max-age=31536000, immutable")
					case rel == "sw.js" || rel == "manifest.webmanifest":
						w.Header().Set("Cache-Control", "no-cache")
					default:
						w.Header().Set("Cache-Control", "public, max-age=86400")
					}
					if rel == "sw.js" {
						w.Header().Set("Service-Worker-Allowed", "/")
					}
					http.ServeContent(w, r, path.Base(rel), st.ModTime(), f)
					return nil
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return httpx.NotFound("file")
			}
			// A missing file with an extension is a real 404, not an app route (never send HTML as JS).
			if path.Ext(rel) != "" {
				return httpx.NotFound("file")
			}
		}
		f, err := root.Open("index.html")
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Security-Policy", csp)
		h.Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "index.html", st.ModTime(), f)
		return nil
	}), nil
}

func acceptsBrotli(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(enc), "br") {
			return strings.TrimSpace(q) != "q=0"
		}
	}
	return false
}

func fileExists(root *os.Root, name string) bool {
	st, err := root.Stat(name)
	return err == nil && st.Mode().IsRegular()
}
