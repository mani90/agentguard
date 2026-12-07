package proxy

import (
	"bytes"
	"io"
	"os"
	"reflect"
	"testing"
)

type chunkReader struct {
	chunks [][]byte
	err    error
}

func (c *chunkReader) Read(p []byte) (int, error) {
	for len(c.chunks) > 0 && len(c.chunks[0]) == 0 {
		c.chunks = c.chunks[1:]
	}
	if len(c.chunks) == 0 {
		if c.err != nil {
			return 0, c.err
		}
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks[0] = c.chunks[0][n:]
	return n, nil
}

func (c *chunkReader) Close() error { return nil }

func runTee(t *testing.T, chunks [][]byte) (string, []SSEFrame) {
	t.Helper()
	var frames []SSEFrame
	tee := NewSSETee(&chunkReader{chunks: chunks}, func(f SSEFrame) { frames = append(frames, f) })
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, tee); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if err := tee.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return buf.String(), frames
}

func TestSSETeePreservesBytesAndFramesAcrossEverySplit(t *testing.T) {
	data, err := os.ReadFile("../../testdata/anthropic_stream.sse")
	if err != nil {
		t.Fatal(err)
	}
	wantOut, wantFrames := runTee(t, [][]byte{data})
	if len(wantFrames) != 6 {
		t.Fatalf("expected 6 frames, got %d", len(wantFrames))
	}
	if wantFrames[0].Event != "message_start" || wantFrames[5].Event != "message_stop" {
		t.Fatalf("unexpected frame ordering: %+v", wantFrames)
	}
	for i := 0; i <= len(data); i++ {
		out, frames := runTee(t, [][]byte{data[:i], data[i:]})
		if out != wantOut {
			t.Fatalf("split %d altered bytes", i)
		}
		if len(frames) != len(wantFrames) {
			t.Fatalf("split %d produced %d frames, want %d", i, len(frames), len(wantFrames))
		}
		for j := range frames {
			if !reflect.DeepEqual(frames[j], wantFrames[j]) {
				t.Fatalf("split %d frame %d mismatch: %+v vs %+v", i, j, frames[j], wantFrames[j])
			}
		}
	}
}

func TestSSETeeSingleByteReads(t *testing.T) {
	data, err := os.ReadFile("../../testdata/anthropic_stream.sse")
	if err != nil {
		t.Fatal(err)
	}
	chunks := make([][]byte, len(data))
	for i := range data {
		chunks[i] = data[i : i+1]
	}
	out, frames := runTee(t, chunks)
	if out != string(data) {
		t.Fatal("byte identity lost")
	}
	if len(frames) != 6 {
		t.Fatalf("expected 6 frames, got %d", len(frames))
	}
}

func TestSSETeeMultilineDataAndComments(t *testing.T) {
	in := []byte(": keepalive\ndata: a\ndata: b\n\nid: 7\nevent: ping\ndata: c\n\n")
	_, frames := runTee(t, [][]byte{in})
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames, got %d: %+v", len(frames), frames)
	}
	if frames[0].Data != "a\nb" {
		t.Fatalf("multiline data lost: %q", frames[0].Data)
	}
	if frames[1].Event != "ping" || frames[1].ID != "7" || frames[1].Data != "c" {
		t.Fatalf("unexpected frame: %+v", frames[1])
	}
}

func TestSSETeeFlushesTrailingFrame(t *testing.T) {
	_, frames := runTee(t, [][]byte{[]byte("data: tail")})
	if len(frames) != 1 || frames[0].Data != "tail" {
		t.Fatalf("trailing frame lost: %+v", frames)
	}
}
