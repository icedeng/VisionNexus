package ota

import (
	"io"
	"sync/atomic"
	"time"
)

type ProgressReader struct {
	Total   int64
	Current atomic.Int64
	io.Reader
	OnProgress func(int64, int64)
	quit       chan struct{}
}

func NewProgressReader(total int64, source io.Reader, callback func(int64, int64)) *ProgressReader {
	reader := &ProgressReader{Reader: source, OnProgress: callback, Total: total, quit: make(chan struct{})}
	if callback != nil {
		go reader.Start()
	}
	return reader
}
func (r *ProgressReader) Read(dst []byte) (n int, err error) {
	n, err = r.Reader.Read(dst)
	r.Current.Add(int64(n))
	return
}
func (r *ProgressReader) Close() { close(r.quit) }
func (r *ProgressReader) Start() {
	interval := time.NewTicker(time.Second / 10)
	defer interval.Stop()
	report := func() { r.OnProgress(r.Current.Load(), r.Total) }
	for {
		select {
		case <-r.quit:
			report()
			return
		case <-interval.C:
			report()
		}
	}
}
