package nord

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

func BenchmarkCatalog(b *testing.B) {
	path := os.Getenv("NORD_BENCH_CATALOG")
	if path == "" {
		b.Skip("set NORD_BENCH_CATALOG to a local upstream JSON response")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	var servers []RawServer
	if err := json.Unmarshal(body, &servers); err != nil {
		b.Fatal(err)
	}
	expected, err := Process(servers)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Process", func(b *testing.B) {
		for b.Loop() {
			if _, err := Process(servers); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Refresh", func(b *testing.B) {
		original := httpClient
		b.Cleanup(func() { httpClient = original })
		httpClient = &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(bytes.NewReader(body))}, nil
		})}
		var result []byte
		for b.Loop() {
			result, err = FetchAndProcess(b.Context())
			if err != nil {
				b.Fatal(err)
			}
		}
		if !bytes.Equal(result, expected) {
			b.Fatal("catalog mismatch")
		}
	})
}
