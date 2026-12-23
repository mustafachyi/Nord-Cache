package worker

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"runtime"
	"strconv"
	"sync"
	"testing"

	"github.com/andybalholm/brotli"

	"nord-api/internal/cache"
)

func TestCreateETagUsesContent(t *testing.T) {
	first := createETag([]byte("catalog"))
	second := createETag([]byte("catalog"))
	changed := createETag([]byte("changed"))

	if first != second {
		t.Fatalf("equal content produced different ETags: %q and %q", first, second)
	}
	if first == changed {
		t.Fatalf("different content produced the same ETag: %q", first)
	}
	if len(first) < 4 || first[:3] != `W/"` {
		t.Fatalf("ETag = %q, want a weak quoted ETag", first)
	}
}

func TestCompressPreservesPayload(t *testing.T) {
	payload := bytes.Repeat([]byte(`["catalog",[["Country","cc",[["City",0,1,12810,16843009]]]]]]`), 256)
	compressed, err := compressBrotli(payload, brotli.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(brotli.NewReader(bytes.NewReader(compressed)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatal("compression changed the catalog payload")
	}
}

func TestPublishSnapshot(t *testing.T) {
	store := cache.New()
	payload := bytes.Repeat([]byte("catalog"), 1024)
	publish(t.Context(), store, payload)
	first := store.Get()
	if first == nil || first.ETag != createETag(payload) || !bytes.Equal(first.RawPayload, payload) {
		t.Fatal("invalid snapshot")
	}
	checkSnapshot(t, first)
	publish(t.Context(), store, bytes.Clone(payload))
	if first != store.Get() {
		t.Fatal("unchanged snapshot replaced")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	publish(ctx, store, []byte("changed"))
	if first != store.Get() {
		t.Fatal("canceled refresh replaced snapshot")
	}
	publish(t.Context(), store, []byte("changed"))
	if first == store.Get() || first.ETag == store.Get().ETag {
		t.Fatal("changed snapshot missing")
	}
}

func checkSnapshot(t *testing.T, data *cache.Data) {
	t.Helper()
	if data == nil || data.ETag != createETag(data.RawPayload) ||
		data.RawLength != strconv.Itoa(len(data.RawPayload)) ||
		data.GzipLength != strconv.Itoa(len(data.GzipPayload)) ||
		data.BrotliLength != strconv.Itoa(len(data.BrotliPayload)) {
		t.Error("inconsistent snapshot metadata")
		return
	}
	reader, err := gzip.NewReader(bytes.NewReader(data.GzipPayload))
	if err != nil {
		t.Error(err)
		return
	}
	defer reader.Close()
	for _, r := range []io.Reader{reader, brotli.NewReader(bytes.NewReader(data.BrotliPayload))} {
		decoded, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(decoded, data.RawPayload) {
			t.Errorf("invalid encoding: %v", err)
		}
	}
}

func TestConcurrentPublication(t *testing.T) {
	store := cache.New()
	publish(t.Context(), store, []byte("first"))
	var readers sync.WaitGroup
	ready := make(chan struct{}, 2)
	done := make(chan struct{})
	for range 2 {
		readers.Go(func() {
			previous := store.Get()
			ready <- struct{}{}
			checkSnapshot(t, previous)
			for {
				select {
				case <-done:
					checkSnapshot(t, store.Get())
					return
				default:
					data := store.Get()
					if data != previous {
						checkSnapshot(t, data)
						previous = data
					}
					runtime.Gosched()
				}
			}
		})
	}
	<-ready
	<-ready
	for i := range 5 {
		publish(t.Context(), store, bytes.Repeat([]byte{byte(i)}, 2048+i))
	}
	close(done)
	readers.Wait()
}
