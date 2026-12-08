package control

import (
	"testing"
)

func TestRegistryCancelsOnlyMatchingSession(t *testing.T) {
	reg := NewRegistry()
	first, second, other := 0, 0, 0
	reg.Add("session-a", "model-a", func() { first++ })
	reg.Add("session-a", "model-a", func() { second++ })
	reg.Add("session-b", "model-b", func() { other++ })

	if got := reg.Count(); got != 3 {
		t.Fatalf("count = %d, want 3", got)
	}
	if got := reg.Cancel("session-a"); got != 2 {
		t.Fatalf("cancelled = %d, want 2", got)
	}
	if first != 1 || second != 1 {
		t.Fatalf("matching cancels = %d,%d, want 1,1", first, second)
	}
	if other != 0 {
		t.Fatalf("other session cancelled %d times", other)
	}
	if got := reg.Count(); got != 1 {
		t.Fatalf("count after cancel = %d, want 1", got)
	}
	if got := reg.Cancel("session-a"); got != 0 {
		t.Fatalf("second cancel = %d, want 0", got)
	}
	active := reg.Active()
	if len(active) != 1 || active[0].SessionID != "session-b" {
		t.Fatalf("active = %+v", active)
	}
}

func TestRegistryCancelAllAndRemove(t *testing.T) {
	reg := NewRegistry()
	cancelled := 0
	reg.Add("a", "m", func() { cancelled++ })
	reg.Add("b", "m", func() { cancelled++ })
	if got := reg.CancelAll(); got != 2 || cancelled != 2 {
		t.Fatalf("cancel all = %d, calls = %d", got, cancelled)
	}
	if got := reg.Active(); len(got) != 0 {
		t.Fatalf("active after cancel all = %+v", got)
	}
	id := reg.Add("c", "m", nil)
	reg.Remove(id)
	if got := reg.Count(); got != 0 {
		t.Fatalf("count after remove = %d", got)
	}
}
