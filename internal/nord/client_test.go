package nord

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type responseTransport func(*http.Request) (*http.Response, error)

func (transport responseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestFetchAndProcessValidatesResponse(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	body, err := json.Marshal([]RawServer{newRawServer("1.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard")})
	if err != nil {
		t.Fatal(err)
	}
	expected, err := Process([]RawServer{newRawServer("1.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard")})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name          string
		status        int
		body          string
		contentLength int64
		wantError     string
	}{
		{name: "valid", status: http.StatusOK, body: string(body), contentLength: int64(len(body))},
		{name: "missing fields after complete row", status: 200, body: string(body[:len(body)-1]) + `,{},null,{"locations":[{}],"technologies":[{"metadata":[{"name":"public_key"}]}]}]`},
		{name: "missing hostname after complete row", status: 200, body: string(body[:len(body)-1]) + "," + strings.Replace(string(body[1:]), `"hostname":"us100.nordvpn.com",`, "", 1), wantError: "invalid hostname"},
		{name: "whitespace", status: http.StatusOK, body: string(body) + " \n\t", contentLength: -1},
		{name: "status", status: http.StatusBadGateway, wantError: "HTTP 502"},
		{name: "declared size", status: http.StatusOK, body: string(body), contentLength: upstreamResponseMaxBytes + 1, wantError: "exceeds"},
		{name: "trailing JSON", status: http.StatusOK, body: string(body) + "[]", contentLength: -1, wantError: "trailing JSON"},
		{name: "trailing garbage", status: http.StatusOK, body: string(body) + "invalid", contentLength: -1, wantError: "decode upstream response"},
		{name: "truncated", status: http.StatusOK, body: string(body[:len(body)-1]), contentLength: -1, wantError: "decode upstream response"},
		{name: "wrong shape", status: 200, body: "{}", wantError: "expected a server array"},
		{name: "row limit", status: 200, body: "[" + strings.Repeat("null,", maxServers) + "null]", wantError: "server count exceeds"},
		{name: "missing load", status: 200, body: strings.Replace(string(body), `"load":10,`, "", 1), wantError: "invalid load"},
		{name: "null load", status: 200, body: strings.Replace(string(body), `"load":10`, `"load":null`, 1), wantError: "invalid load"},
		{name: "invalid load type", status: 200, body: `[{"load":"high"}]`, wantError: "decode upstream response"},
		{name: "empty catalog", status: http.StatusOK, body: "[]", contentLength: -1, wantError: "no usable servers"},
	} {
		t.Run(test.name, func(t *testing.T) {
			closed := false
			original := httpClient
			httpClient = &http.Client{Transport: responseTransport(func(request *http.Request) (*http.Response, error) {
				if request.Header.Get("Accept") != "application/json" || request.Header.Get("User-Agent") != "NordCache/1.0" {
					t.Fatal("upstream request headers are missing")
				}
				return &http.Response{
					StatusCode:    test.status,
					ContentLength: test.contentLength,
					Body:          &trackedBody{Reader: strings.NewReader(test.body), closed: &closed},
				}, nil
			})}
			t.Cleanup(func() { httpClient = original })
			payload, err := FetchAndProcess(context.Background())
			if !closed {
				t.Fatal("upstream body was not closed")
			}
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil || !bytes.Equal(payload, expected) {
				t.Fatalf("payload = %s, error = %v", payload, err)
			}
		})
	}
}

type trackedBody struct {
	io.Reader
	closed *bool
}

func (body *trackedBody) Close() error {
	*body.closed = true
	return nil
}

type whitespaceReader struct{}

func (whitespaceReader) Read(buffer []byte) (int, error) {
	for index := range buffer {
		buffer[index] = ' '
	}
	return len(buffer), nil
}

func TestFetchAndProcessEnforcesTotalResponseLimit(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	body, err := json.Marshal([]RawServer{newRawServer("1.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard")})
	if err != nil {
		t.Fatal(err)
	}
	for _, extraBytes := range []int64{0, 1} {
		t.Run(strconv.FormatInt(extraBytes, 10), func(t *testing.T) {
			original := httpClient
			httpClient = &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: -1,
					Body: io.NopCloser(io.MultiReader(
						bytes.NewReader(body),
						io.LimitReader(whitespaceReader{}, upstreamResponseMaxBytes-int64(len(body))+extraBytes),
					)),
				}, nil
			})}
			t.Cleanup(func() { httpClient = original })
			_, err := FetchAndProcess(context.Background())
			if extraBytes == 0 && err != nil {
				t.Fatalf("response at the size limit failed: %v", err)
			}
			if extraBytes > 0 && (err == nil || !strings.Contains(err.Error(), "exceeds")) {
				t.Fatalf("oversized response error = %v", err)
			}
		})
	}
}

func TestFetchAndProcessPropagatesCancellation(t *testing.T) {
	original := httpClient
	httpClient = &http.Client{Transport: responseTransport(func(request *http.Request) (*http.Response, error) {
		return nil, request.Context().Err()
	})}
	t.Cleanup(func() { httpClient = original })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchAndProcess(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context cancellation", err)
	}
}
