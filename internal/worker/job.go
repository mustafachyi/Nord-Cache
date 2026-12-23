package worker

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log"
	"sync"
	"time"

	"github.com/andybalholm/brotli"

	"nord-api/internal/cache"
	"nord-api/internal/nord"
)

func Start(ctx context.Context, store *cache.Store, interval time.Duration) {
	execute(ctx, store)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			execute(ctx, store)
		}
	}
}

func execute(ctx context.Context, store *cache.Store) {
	payload, err := nord.FetchAndProcess(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("catalog refresh failed: %v", err)
		}
		return
	}

	publish(ctx, store, payload)
}

func publish(ctx context.Context, store *cache.Store, payload []byte) {
	if ctx.Err() != nil {
		return
	}
	current := store.Get()
	if current != nil && bytes.Equal(current.RawPayload, payload) {
		return
	}
	quality := brotli.BestCompression
	if current == nil {
		quality = 4
	}
	var gzipPayload []byte
	var gzipErr error
	var wg sync.WaitGroup
	wg.Go(func() { gzipPayload, gzipErr = compressGzip(payload) })
	compressed, err := compressBrotli(payload, quality)
	wg.Wait()
	if err != nil {
		log.Printf("catalog compression failed: %v", err)
		return
	}
	if gzipErr != nil {
		log.Printf("catalog gzip compression failed: %v", gzipErr)
		return
	}
	if ctx.Err() != nil {
		return
	}
	snapshot := cache.Data{GzipPayload: gzipPayload, RawPayload: payload, BrotliPayload: compressed, ETag: createETag(payload)}
	store.Set(&snapshot)
	if current != nil {
		return
	}

	compact, err := compressBrotli(payload, brotli.BestCompression)
	if err != nil {
		log.Printf("catalog compression failed: %v", err)
		return
	}
	if ctx.Err() != nil || len(compact) >= len(compressed) {
		return
	}
	final := snapshot
	final.BrotliPayload = compact
	store.Set(&final)
}

func createETag(data []byte) string {
	digest := sha256.Sum256(data)
	return `W/"sha256-` + base64.RawURLEncoding.EncodeToString(digest[:]) + `"`
}

func compressBrotli(data []byte, level int) ([]byte, error) {
	var buffer bytes.Buffer
	options := brotli.WriterOptions{Quality: level}
	if len(data) <= 1<<19 {
		options.LGWin = 20
	}
	return encode(&buffer, brotli.NewWriterOptions(&buffer, options), data)
}

func compressGzip(data []byte) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.Grow(len(data) * 2 / 3)
	writer, err := gzip.NewWriterLevel(&buffer, 8)
	if err != nil {
		return nil, err
	}
	return encode(&buffer, writer, data)
}

func encode(buffer *bytes.Buffer, writer io.WriteCloser, data []byte) ([]byte, error) {
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	return buffer.Bytes(), nil
}
