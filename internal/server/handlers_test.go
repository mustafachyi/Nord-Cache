package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"nord-api/internal/cache"
)

func TestCatalogNegotiatesBrotli(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{
		RawPayload:    []byte("raw"),
		BrotliPayload: []byte("brotli"),
		ETag:          `W/"sha256-test"`,
	})

	request := httptest.NewRequest(http.MethodGet, "/api/servers", nil)
	request.Header.Set("Accept-Encoding", "gzip, br")
	response := httptest.NewRecorder()

	NewMux(store).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if response.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("Content-Encoding = %q, want br", response.Header().Get("Content-Encoding"))
	}
	if response.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("Vary = %q, want Accept-Encoding", response.Header().Get("Vary"))
	}
	if response.Body.String() != "brotli" {
		t.Fatalf("body = %q, want brotli", response.Body.String())
	}
}

func TestCatalogRejectsDisabledBrotli(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{
		RawPayload:    []byte("raw"),
		BrotliPayload: []byte("brotli"),
		ETag:          `W/"sha256-test"`,
	})

	request := httptest.NewRequest(http.MethodGet, "/api/servers", nil)
	request.Header.Set("Accept-Encoding", "br;q=0, *;q=1")
	response := httptest.NewRecorder()

	NewMux(store).ServeHTTP(response, request)

	if response.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q, want empty", response.Header().Get("Content-Encoding"))
	}
	if response.Body.String() != "raw" {
		t.Fatalf("body = %q, want raw", response.Body.String())
	}
}

func TestCatalogMatchesWeakETagList(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{
		RawPayload:    []byte("raw"),
		BrotliPayload: []byte("brotli"),
		ETag:          `W/"sha256-test"`,
	})

	request := httptest.NewRequest(http.MethodGet, "/api/servers", nil)
	request.Header.Set("If-None-Match", `"other", "sha256-test"`)
	response := httptest.NewRecorder()

	NewMux(store).ServeHTTP(response, request)

	if response.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNotModified)
	}
	if response.Body.Len() != 0 {
		t.Fatalf("body length = %d, want 0", response.Body.Len())
	}
}

func TestCatalogHeadReturnsHeadersWithoutBody(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{
		RawPayload:    []byte("raw"),
		BrotliPayload: []byte("brotli"),
		ETag:          `W/"sha256-test"`,
	})

	request := httptest.NewRequest(http.MethodHead, "/api/servers", nil)
	response := httptest.NewRecorder()

	NewMux(store).ServeHTTP(response, request)

	result := response.Result()
	defer result.Body.Close()
	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if len(body) != 0 {
		t.Fatalf("body length = %d, want 0", len(body))
	}
	if result.ContentLength != 3 {
		t.Fatalf("Content-Length = %d, want 3", result.ContentLength)
	}
}

func TestCatalogReturnsJSONWhileInitializing(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/servers", nil)
	response := httptest.NewRecorder()

	NewMux(cache.New()).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if response.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", response.Header().Get("Content-Type"))
	}
	if response.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q", response.Header().Get("Access-Control-Allow-Origin"))
	}
	if response.Body.String() != "{\"error\":\"Initializing\"}\n" {
		t.Fatalf("body = %q", response.Body.String())
	}
}

func TestCatalogNegotiation(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{RawPayload: []byte("raw"), BrotliPayload: []byte("br"), GzipPayload: []byte("gzip"), ETag: `W/"current"`})
	mux := NewMux(store)
	for _, tc := range []struct {
		accept   []string
		status   int
		encoding string
	}{
		{[]string{"gzip"}, 200, "gzip"},
		{[]string{"br;q=0.2", "gzip"}, 200, "gzip"},
		{[]string{"gzip;q=0.2, identity;q=0.8"}, 200, ""},
		{[]string{"br;q=0, *;q=1"}, 200, "gzip"},
		{[]string{"br;q=NaN,gzip;q=2"}, 200, ""},
		{[]string{"*;q=0"}, 406, ""},
		{[]string{"br;q=1e0, gzip;q=0.1234"}, 200, ""},
		{[]string{"gzip;q=0.999,br;q=1.000"}, 200, "br"},
		{[]string{"br;q=1.001,gzip;q=0.001"}, 200, "gzip"},
		{[]string{"identity;q=0, deflate"}, 406, ""},
		{[]string{"*;q=0, BR"}, 200, "br"},
	} {
		req := httptest.NewRequest("GET", "/api/servers", nil)
		req.Header["Accept-Encoding"] = tc.accept
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.encoding || w.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("%v: %d %v", tc.accept, w.Code, w.Header())
		}
		if w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
			t.Fatalf("wrong content length for %v", tc.accept)
		}
		if tc.status == 200 && tc.encoding != "" && w.Body.String() != tc.encoding {
			t.Fatalf("wrong representation for %v", tc.accept)
		}
	}
	req := httptest.NewRequest("GET", "/api/servers", nil)
	req.Header.Add("If-None-Match", `"other,*,tag"`)
	req.Header.Add("If-None-Match", `"current"`)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 304 || matchesIfNoneMatch(`"other,*,tag"`, `"current"`) {
		t.Fatal("incorrect validator matching")
	}
}

func TestColdRoutes(t *testing.T) {
	mux := NewMux(cache.New())
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"HEAD", "/api/servers", 503, ""}, {"OPTIONS", "/api/servers", 204, ""}, {"GET", "/health", 200, "OK"}, {"HEAD", "/health", 200, ""},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Fatalf("%s %s: %d %q", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestRouteAdmission(t *testing.T) {
	store := cache.New()
	store.Set(&cache.Data{RawPayload: []byte("[]")})
	server := httptest.NewServer(NewMux(store))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, tc := range []struct {
		method, target string
		status         int
		allow, body    string
	}{
		{"GET", "/missing", 404, "", ""},
		{"POST", "/missing", 404, "", ""},
		{"GET", "/api//servers", 404, "", ""},
		{"GET", "/other/../health", 404, "", ""},
		{"GET", "/api/servers/", 404, "", ""},
		{"GET", "/api%2Fservers", 404, "", ""},
		{"GET", "/%61pi/servers", 404, "", ""},
		{"GET", "/Health", 404, "", ""},
		{"HEAD", "/", 404, "", ""},
		{"OPTIONS", "/health", 405, "GET, HEAD", ""},
		{"POST", "/api/servers", 405, "GET, HEAD, OPTIONS", ""},
		{"GET", "/health?probe=1", 200, "", "OK"},
		{"GET", "/api/servers?q=%2F", 200, "", "[]"},
		{"HEAD", "/api/servers", 200, "", ""},
		{"OPTIONS", "/api/servers", 204, "GET, HEAD, OPTIONS", ""},
	} {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, server.URL+tc.target, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || res.Header.Get("Allow") != tc.allow || string(body) != tc.body || res.Header.Get("Location") != "" {
				t.Fatalf("status %d, headers %v, body %q", res.StatusCode, res.Header, body)
			}
			if tc.status >= 400 && res.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("rejected route received catalog headers")
			}
		})
	}
}
