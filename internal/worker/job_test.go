package worker

import (
	"bytes"
	"io"
	"testing"

	"github.com/andybalholm/brotli"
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
	compressed, err := compress(payload)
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
