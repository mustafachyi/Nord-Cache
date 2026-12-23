package cache

import (
	"strconv"
	"sync/atomic"
)

type Data struct {
	RawPayload    []byte
	BrotliPayload []byte
	GzipPayload   []byte
	ETag          string
	RawLength     string
	BrotliLength  string
	GzipLength    string
}

type Store struct {
	data atomic.Pointer[Data]
}

func New() *Store {
	return &Store{}
}

func (s *Store) Get() *Data {
	return s.data.Load()
}

func (s *Store) Set(data *Data) {
	if data == nil {
		s.data.Store(nil)
		return
	}
	snapshot := *data
	snapshot.RawLength = strconv.Itoa(len(data.RawPayload))
	snapshot.BrotliLength = strconv.Itoa(len(data.BrotliPayload))
	snapshot.GzipLength = strconv.Itoa(len(data.GzipPayload))
	s.data.Store(&snapshot)
}
