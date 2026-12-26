package tools

import (
	"bytes"
	"sync"
)

const maxForegroundOutputBytes = 1 * 1024 * 1024 // 1 MB per stream

// boundedBuffer keeps at most limit bytes in memory. It is used for foreground
// exec output so a chatty command cannot grow the process without bound. A stopped command
// may still write while the buffer is read.
type boundedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newBoundedBuffer(limit int) *boundedBuffer {
	if limit <= 0 {
		limit = maxForegroundOutputBytes
	}
	return &boundedBuffer{limit: limit}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(p)
	if b.buf.Len() < b.limit {
		remaining := b.limit - b.buf.Len()
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buf.Write(p)
	}
	if b.buf.Len() >= b.limit {
		b.truncated = true
	}
	return written, nil
}

func (b *boundedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	output := b.buf.String()
	if b.truncated {
		output += outputTruncateMarker
	}
	return output
}
