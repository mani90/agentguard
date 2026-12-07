package proxy

import (
	"bytes"
	"io"
	"strings"
	"sync"
)

// SSEFrame is a single server-sent event block.
type SSEFrame struct {
	Event    string
	Data     string
	ID       string
	Retry    string
	Comments []string
}

// SSETee wraps a streaming body and parses events as bytes flow to the
// client. It never buffers the whole stream and preserves every byte it
// returns, so the agent sees exactly what the upstream sent.
//
// The parser is stateful across Read calls: a frame split across TCP reads
// (or even across single bytes) is reassembled before onFrame is invoked.
type SSETee struct {
	src     io.ReadCloser
	onFrame func(SSEFrame)

	mu      sync.Mutex
	closed  bool
	line    []byte
	frame   SSEFrame
	hasData bool
}

func NewSSETee(src io.ReadCloser, onFrame func(SSEFrame)) *SSETee {
	return &SSETee{src: src, onFrame: onFrame}
}

func (t *SSETee) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, io.EOF
	}
	n, err := t.src.Read(p)
	if n > 0 {
		t.feed(p[:n])
	}
	if err != nil {
		t.flush()
	}
	return n, err
}

func (t *SSETee) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.flush()
	t.closed = true
	return t.src.Close()
}

func (t *SSETee) feed(data []byte) {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			t.line = append(t.line, data...)
			return
		}
		t.line = append(t.line, data[:i]...)
		t.processLine(t.line)
		t.line = t.line[:0]
		data = data[i+1:]
	}
}

func (t *SSETee) flush() {
	if len(t.line) > 0 {
		t.processLine(t.line)
		t.line = t.line[:0]
	}
	t.emit()
}

func (t *SSETee) processLine(raw []byte) {
	line := bytes.TrimRight(raw, "\r")
	if len(line) == 0 {
		t.emit()
		return
	}
	switch {
	case bytes.HasPrefix(line, []byte("event:")):
		t.frame.Event = string(bytes.TrimSpace(line[len("event:"):]))
	case bytes.HasPrefix(line, []byte("data:")):
		v := string(bytes.TrimSpace(line[len("data:"):]))
		if t.frame.Data == "" {
			t.frame.Data = v
		} else {
			t.frame.Data += "\n" + v
		}
	case bytes.HasPrefix(line, []byte("id:")):
		t.frame.ID = string(bytes.TrimSpace(line[len("id:"):]))
	case bytes.HasPrefix(line, []byte("retry:")):
		t.frame.Retry = string(bytes.TrimSpace(line[len("retry:"):]))
	default:
		if line[0] == ':' {
			comment := strings.TrimSpace(string(line[1:]))
			if strings.HasPrefix(strings.ToLower(comment), "x-omniroute-") {
				t.frame.Comments = append(t.frame.Comments, comment)
				t.hasData = true
			}
			return // ignore ordinary keepalive comments; surface OmniRoute telemetry
		}
	}
	t.hasData = true
}

func (t *SSETee) emit() {
	if !t.hasData {
		return
	}
	f := t.frame
	t.frame = SSEFrame{}
	t.hasData = false
	if t.onFrame != nil {
		t.onFrame(f)
	}
}
