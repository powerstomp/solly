package api

import (
	"compress/gzip"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const gzipMinBytes = 512

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			r.Header.Get("Upgrade") != "" ||
			r.Header.Get("Range") != "" ||
			r.URL.Path == "/api/v1/events" {
			next.ServeHTTP(w, r)
			return
		}

		appendVary(w.Header(), "Accept-Encoding")
		if !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}

		gw := &gzipResponseWriter{w: w}
		defer func() {
			_ = gw.close()
		}()

		next.ServeHTTP(gw, r)
	})
}

type gzipState uint8

const (
	stateUndecided gzipState = iota
	statePassThrough
	stateGzip
)

type gzipResponseWriter struct {
	w          http.ResponseWriter
	gz         *gzip.Writer
	buf        []byte
	statusCode int
	state      gzipState
}

func (g *gzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.state != stateUndecided || g.statusCode != 0 {
		return
	}
	g.statusCode = code

	if !statusHasBody(code) || g.shouldBypassByHeaders() {
		_ = g.commitPassThrough()
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	switch g.state {
	case statePassThrough:
		return g.w.Write(p)
	case stateGzip:
		return g.gz.Write(p)
	case stateUndecided:
	}

	if g.statusCode == 0 {
		g.statusCode = http.StatusOK
	}
	if len(p) == 0 {
		return 0, nil
	}
	if g.shouldBypassByHeaders() {
		if err := g.commitPassThrough(); err != nil {
			return 0, err
		}
		return g.w.Write(p)
	}

	g.buf = append(g.buf, p...)
	if len(g.buf) < gzipMinBytes {
		return len(p), nil
	}

	ct := g.w.Header().Get("Content-Type")
	if ct == "" {
		if _, hasCT := g.w.Header()["Content-Type"]; hasCT {
			if err := g.commitPassThrough(); err != nil {
				return 0, err
			}
			return len(p), nil
		}
		ct = http.DetectContentType(g.buf)
		g.w.Header().Set("Content-Type", ct)
	}
	if !isCompressibleContentType(ct) {
		if err := g.commitPassThrough(); err != nil {
			return 0, err
		}
		return len(p), nil
	}

	if err := g.commitGzip(); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (g *gzipResponseWriter) Flush() {
	if g.state == stateUndecided {
		if g.statusCode == 0 {
			g.statusCode = http.StatusOK
		}
		_ = g.commitPassThrough()
	}
	if g.state == stateGzip && g.gz != nil {
		_ = g.gz.Flush()
	}
	_ = http.NewResponseController(g.w).Flush()
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *gzipResponseWriter) shouldBypassByHeaders() bool {
	if g.w.Header().Get("Content-Encoding") != "" {
		return true
	}
	if ct := g.w.Header().Get("Content-Type"); ct != "" && !isCompressibleContentType(ct) {
		return true
	}
	return false
}

func (g *gzipResponseWriter) commitPassThrough() error {
	g.state = statePassThrough
	code := g.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	if len(g.buf) > 0 && statusHasBody(code) {
		if _, hasCT := g.w.Header()["Content-Type"]; !hasCT {
			g.w.Header().Set("Content-Type", http.DetectContentType(g.buf))
		}
	}
	g.w.WriteHeader(code)
	if len(g.buf) == 0 {
		return nil
	}
	buf := g.buf
	g.buf = nil
	_, err := g.w.Write(buf)
	return err
}

func (g *gzipResponseWriter) commitGzip() error {
	g.state = stateGzip
	h := g.w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	if etag := strings.TrimSpace(h.Get("ETag")); strings.HasPrefix(etag, `"`) {
		h.Set("ETag", "W/"+etag)
	}

	code := g.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	g.w.WriteHeader(code)

	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(g.w)
	g.gz = gz

	if len(g.buf) == 0 {
		return nil
	}
	buf := g.buf
	g.buf = nil
	_, err := gz.Write(buf)
	return err
}

func (g *gzipResponseWriter) close() error {
	switch g.state {
	case stateUndecided:
		if g.statusCode != 0 || len(g.buf) > 0 {
			return g.commitPassThrough()
		}
		return nil
	case statePassThrough:
		return nil
	case stateGzip:
		if g.gz == nil {
			return nil
		}
		err := g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
		return err
	default:
		return nil
	}
}

func statusHasBody(code int) bool {
	return (code < 100 || code >= 200) &&
		code != http.StatusNoContent &&
		code != http.StatusNotModified &&
		code != http.StatusPartialContent
}

func acceptsGzip(header string) bool {
	for item := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(item), ";")
		coding = strings.TrimSpace(coding)
		if !strings.EqualFold(coding, "gzip") && !strings.EqualFold(coding, "x-gzip") {
			continue
		}
		q := 1.0
		for param := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || math.IsNaN(parsed) || parsed < 0 || parsed > 1 {
				q = 0
				continue
			}
			q = parsed
		}
		return q > 0
	}
	return false
}

func isCompressibleContentType(ct string) bool {
	mediaType, _, _ := strings.Cut(ct, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || mediaType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	if strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
		return true
	}
	switch mediaType {
	case "application/json", "application/javascript", "application/xml", "application/wasm":
		return true
	default:
		return false
	}
}

func appendVary(h http.Header, token string) {
	for _, existing := range h.Values("Vary") {
		for part := range strings.SplitSeq(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}
