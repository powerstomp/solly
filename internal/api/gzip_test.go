package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func gunzipBytes(t *testing.T, compressed []byte) []byte {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = gr.Close() }()
	out, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip ReadAll: %v", err)
	}
	return out
}

func TestGzipMiddlewareCompressesLargeJSONAndStaticAssets(t *testing.T) {
	largeJSON := `{"items":[` + strings.Repeat(`{"name":"Artist - Track.flac","size":12345678},`, 40) + `{"name":"last.flac","size":1}]}`
	staticFS := fstest.MapFS{
		"app.js": &fstest.MapFile{
			Data: []byte("console.log(" + strings.Repeat(`"solly",`, 120) + `"end");`),
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/large.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, largeJSON)
	})
	mux.Handle("/", http.FileServerFS(staticFS))

	h := gzipMiddleware(mux)

	t.Run("large JSON with Accept-Encoding gzip", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/large.json", nil)
		req.Header.Set("Accept-Encoding", "br, gzip;q=0.8")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := gunzipBytes(t, rec.Body.Bytes()); string(got) != largeJSON {
			t.Fatalf("decompressed body mismatch: got %d bytes, want %d", len(got), len(largeJSON))
		}
		if rec.Body.Len() >= len(largeJSON) {
			t.Fatalf("expected compressed size (%d) < raw (%d)", rec.Body.Len(), len(largeJSON))
		}
	})

	t.Run("static FileServerFS drops uncompressed Content-Length", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/app.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("Content-Length"); got != "" {
			t.Fatalf("Content-Length = %q, want cleared for streamed gzip", got)
		}
		if got := gunzipBytes(t, rec.Body.Bytes()); !bytes.Equal(got, staticFS["app.js"].Data) {
			t.Fatalf("decompressed app.js mismatch")
		}
	})
}

func TestGzipMiddlewareSkipsSmallUncompressibleAndStreaming(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/small", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "15")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("/png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, 300))
	})
	mux.HandleFunc("/nocontent", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", 700)+"\n\n")
		_ = http.NewResponseController(w).Flush()
	})
	mux.HandleFunc("/custom-sse", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", 700)+"\n\n")
	})

	h := gzipMiddleware(mux)

	for _, tc := range []struct {
		name           string
		method         string
		path           string
		acceptEncoding string
		wantStatus     int
	}{
		{name: "small body", method: http.MethodGet, path: "/small", acceptEncoding: "gzip", wantStatus: http.StatusOK},
		{name: "q=0 rejects gzip", method: http.MethodGet, path: "/small", acceptEncoding: "gzip;q=0", wantStatus: http.StatusOK},
		{name: "binary png", method: http.MethodGet, path: "/png", acceptEncoding: "gzip", wantStatus: http.StatusOK},
		{name: "HEAD request", method: http.MethodHead, path: "/png", acceptEncoding: "gzip", wantStatus: http.StatusOK},
		{name: "204 no content", method: http.MethodGet, path: "/nocontent", acceptEncoding: "gzip", wantStatus: http.StatusNoContent},
		{name: "SSE endpoint", method: http.MethodGet, path: "/api/v1/events", acceptEncoding: "gzip", wantStatus: http.StatusOK},
		{name: "text/event-stream mime", method: http.MethodGet, path: "/custom-sse", acceptEncoding: "gzip", wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			if tc.acceptEncoding != "" {
				req.Header.Set("Accept-Encoding", tc.acceptEncoding)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("Content-Encoding = %q, want empty", got)
			}
		})
	}
}

func TestNewHandlerCORSAndGzipVary(t *testing.T) {
	handler := NewHandler(WithSecurity(SecurityConfig{
		ListenAddr: "127.0.0.1:12235",
	}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/openapi.json", nil)
	req.Header.Set("Origin", "http://127.0.0.1:12236")
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	vary := strings.Join(rec.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Origin") || !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want both Origin and Accept-Encoding", vary)
	}
	var spec map[string]any
	if err := json.Unmarshal(gunzipBytes(t, rec.Body.Bytes()), &spec); err != nil {
		t.Fatalf("unmarshal gunzipped openapi.json: %v", err)
	}
}

func TestGzipMiddlewareEdgeCases(t *testing.T) {
	largeBody := strings.Repeat(`{"ok":true},`, 80)
	mux := http.NewServeMux()
	mux.HandleFunc("/strong-etag", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1-strong"`)
		_, _ = io.WriteString(w, largeBody)
	})
	mux.HandleFunc("/weak-etag", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `W/"v1-weak"`)
		_, _ = io.WriteString(w, largeBody)
	})
	mux.HandleFunc("/small-strong-etag", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"small-strong"`)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	mux.HandleFunc("/small-sniff", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html><body>hi</body></html>")
	})
	mux.HandleFunc("/suppressed-ct", func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Type"] = nil
		_, _ = io.WriteString(w, "<html><body>"+strings.Repeat("x", 600)+"</body></html>")
	})

	h := gzipMiddleware(mux)

	t.Run("weakens strong ETag on gzip and preserves weak or uncompressed ETag", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/strong-etag", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("ETag"); got != `W/"v1-strong"` {
			t.Fatalf("ETag = %q, want W/\"v1-strong\"", got)
		}

		reqWeak := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/weak-etag", nil)
		reqWeak.Header.Set("Accept-Encoding", "gzip")
		recWeak := httptest.NewRecorder()
		h.ServeHTTP(recWeak, reqWeak)
		if got := recWeak.Header().Get("ETag"); got != `W/"v1-weak"` {
			t.Fatalf("weak ETag = %q, want W/\"v1-weak\"", got)
		}

		reqSmall := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/small-strong-etag", nil)
		reqSmall.Header.Set("Accept-Encoding", "gzip")
		recSmall := httptest.NewRecorder()
		h.ServeHTTP(recSmall, reqSmall)
		if got := recSmall.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("small Content-Encoding = %q, want empty", got)
		}
		if got := recSmall.Header().Get("ETag"); got != `"small-strong"` {
			t.Fatalf("small ETag = %q, want \"small-strong\"", got)
		}
	})

	t.Run("sniffs small uncompressed body unless Content-Type suppressed", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/small-sniff", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("Content-Type = %q, want text/html*", got)
		}

		reqSup := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/suppressed-ct", nil)
		reqSup.Header.Set("Accept-Encoding", "gzip")
		recSup := httptest.NewRecorder()
		h.ServeHTTP(recSup, reqSup)
		if got := recSup.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("suppressed Content-Encoding = %q, want empty", got)
		}
		if _, hasCT := recSup.Header()["Content-Type"]; hasCT && recSup.Header().Get("Content-Type") != "" {
			t.Fatalf("expected Content-Type to stay suppressed, got %v", recSup.Header()["Content-Type"])
		}
	})

	t.Run("accepts x-gzip and rejects invalid q-values", func(t *testing.T) {
		reqX := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/strong-etag", nil)
		reqX.Header.Set("Accept-Encoding", "x-gzip")
		recX := httptest.NewRecorder()
		h.ServeHTTP(recX, reqX)
		if got := recX.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("x-gzip Content-Encoding = %q, want gzip", got)
		}

		for _, enc := range []string{"gzip;q=invalid", "gzip;q=1.5", "gzip;q=-0.1", "gzip;q=NaN"} {
			reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/strong-etag", nil)
			reqBad.Header.Set("Accept-Encoding", enc)
			recBad := httptest.NewRecorder()
			h.ServeHTTP(recBad, reqBad)
			if got := recBad.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("%q Content-Encoding = %q, want empty", enc, got)
			}
		}
	})
}
