package validate

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/epnmanikandan/agentguard/internal/telemetry"
)

func TestRecorderConcurrentDrainAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "validation.jsonl")
	rec, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}

	const n = 200
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := rec.Record(telemetry.TurnRecord{SessionID: fmt.Sprintf("s-%d", i), CostUSD: 0.01}); err != nil {
				t.Errorf("record %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if err := rec.Record(telemetry.TurnRecord{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("file perm: %o", perm)
	}
	dinfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := dinfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir perm: %o", perm)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	count := 0
	seen := map[string]bool{}
	for sc.Scan() {
		var tr telemetry.TurnRecord
		if err := json.Unmarshal(sc.Bytes(), &tr); err != nil {
			t.Fatalf("line %d: %v", count, err)
		}
		seen[tr.SessionID] = true
		count++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if count != n {
		t.Fatalf("expected %d records, got %d", n, count)
	}
	if len(seen) != n {
		t.Fatalf("expected %d unique sessions, got %d", n, len(seen))
	}
}

func TestNewRecorderRejectsEmptyPath(t *testing.T) {
	if _, err := NewRecorder(""); err == nil {
		t.Fatal("empty path must fail")
	}
}
