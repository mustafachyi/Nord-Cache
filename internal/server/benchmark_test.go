package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"nord-api/internal/cache"
)

type benchmarkWriter struct{ headers http.Header }

func (w benchmarkWriter) Header() http.Header       { return w.headers }
func (benchmarkWriter) WriteHeader(int)             {}
func (benchmarkWriter) Write(p []byte) (int, error) { return len(p), nil }

func BenchmarkCatalog(b *testing.B) {
	store := cache.New()
	store.Set(&cache.Data{GzipPayload: make([]byte, 345000), RawPayload: make([]byte, 360000), BrotliPayload: make([]byte, 250000), ETag: `W/"test"`})
	mux := NewMux(store)
	for _, encoding := range []string{"identity", "gzip, br", "gzip", "conditional"} {
		b.Run(encoding, func(b *testing.B) {
			req := httptest.NewRequest("GET", "/api/servers", nil)
			if encoding == "conditional" {
				req.Header.Set("If-None-Match", `W/"test"`)
			} else {
				req.Header.Set("Accept-Encoding", encoding)
			}
			w := benchmarkWriter{make(http.Header)}
			for b.Loop() {
				clear(w.headers)
				mux.ServeHTTP(w, req)
			}
		})
	}
}

func BenchmarkRejection(b *testing.B) {
	mux := NewMux(cache.New())
	for _, tc := range []struct{ method, target string }{
		{"GET", "/missing"},
		{"POST", "/api/servers"},
		{"GET", "/a//missing?q=test"},
		{"GET", "/api%2Fservers"},
	} {
		b.Run(tc.method+" "+tc.target, func(b *testing.B) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			w := benchmarkWriter{make(http.Header)}
			for b.Loop() {
				clear(w.headers)
				mux.ServeHTTP(w, req)
			}
		})
	}
}
