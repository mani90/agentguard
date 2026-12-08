package monitor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func appendTrace(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTailerReadsAppendedAndPartialLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	line1 := `{"timestamp":"2026-12-07T12:00:00Z","session_id":"a","cost_usd":0.1}` + "\n"
	line2 := `{"timestamp":"2026-12-07T12:00:01Z","session_id":"b","cost_usd":0.2}` + "\n"
	line3 := `{"timestamp":"2026-12-07T12:00:02Z","session_id":"c","cost_usd":0.3}` + "\n"
	if err := os.WriteFile(path, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}

	tailer, err := OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tailer.Close()
	now := time.Now()
	if got := tailer.Snapshot(now); got.Turns != 1 {
		t.Fatalf("initial turns = %d", got.Turns)
	}

	appendTrace(t, path, line2)
	if n, err := tailer.Refresh(); err != nil || n != 1 {
		t.Fatalf("refresh = %d, %v", n, err)
	}
	if got := tailer.Snapshot(now); got.Turns != 2 {
		t.Fatalf("turns after append = %d", got.Turns)
	}

	half := len(line3) / 2
	appendTrace(t, path, line3[:half])
	if n, err := tailer.Refresh(); err != nil || n != 0 {
		t.Fatalf("partial refresh = %d, %v", n, err)
	}
	if got := tailer.Snapshot(now); got.Turns != 2 {
		t.Fatalf("partial line changed turns to %d", got.Turns)
	}
	appendTrace(t, path, line3[half:])
	if n, err := tailer.Refresh(); err != nil || n != 1 {
		t.Fatalf("completed line refresh = %d, %v", n, err)
	}
	if got := tailer.Snapshot(now); got.Turns != 3 {
		t.Fatalf("turns after completed line = %d", got.Turns)
	}
}

func TestTailerResetsAfterTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	line := `{"timestamp":"2026-12-07T12:00:00Z","session_id":"a","cost_usd":0.1}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	tailer, err := OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tailer.Close()
	if got := tailer.Snapshot(time.Now()).Turns; got != 1 {
		t.Fatalf("initial turns = %d", got)
	}
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := tailer.Refresh(); err != nil || n != 1 {
		t.Fatalf("refresh = %d, %v", n, err)
	}
	if got := tailer.Snapshot(time.Now()).Turns; got != 1 {
		t.Fatalf("turns after truncate = %d", got)
	}
}
