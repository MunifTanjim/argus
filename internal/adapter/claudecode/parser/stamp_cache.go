package parser

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"
)

// fileStamp identifies a file's content cheaply: a rewrite changes its size
// or modification time. The zero stamp is a missing file.
type fileStamp struct {
	exists bool
	size   int64
	mod    time.Time
}

func stampOf(path string) (fileStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{exists: true, size: info.Size(), mod: info.ModTime()}, nil
}

// stampSettleTime bounds filesystem timestamp granularity: a change within
// it of the last one can keep the same modification time (and a directory
// keeps its size), leaving the stamp unchanged.
const stampSettleTime = 2 * time.Second

// settled reports whether a later change is sure to alter the stamp.
func (s fileStamp) settled() bool {
	return !s.exists || time.Since(s.mod) > stampSettleTime
}

// stampPair stamps a value read from two files.
type stampPair [2]fileStamp

func (p stampPair) settled() bool { return p[0].settled() && p[1].settled() }

// stamp is what a stampCache keys its values on.
type stamp interface {
	comparable
	settled() bool
}

// stampCacheMax bounds each stamp cache. A full cache is emptied, not
// trimmed: entries are cheap to rebuild.
const stampCacheMax = 512

// stampCache keeps a value per key while the files behind it are unchanged.
// Safe for concurrent use.
type stampCache[S stamp, V any] struct {
	mu  sync.Mutex
	max int
	m   map[string]stampEntry[S, V]
}

type stampEntry[S stamp, V any] struct {
	stamp S
	value V
}

func newStampCache[S stamp, V any](max int) *stampCache[S, V] {
	return &stampCache[S, V]{max: max, m: map[string]stampEntry[S, V]{}}
}

func (c *stampCache[S, V]) get(key string, stamp S) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || e.stamp != stamp {
		var zero V
		return zero, false
	}
	return e.value, true
}

// put caches value only under a settled stamp: under an unsettled one, a later
// change could keep the same stamp and serve the stale value.
func (c *stampCache[S, V]) put(key string, stamp S, value V) {
	if !stamp.settled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; !ok && len(c.m) >= c.max {
		clear(c.m)
	}
	c.m[key] = stampEntry[S, V]{stamp: stamp, value: value}
}
