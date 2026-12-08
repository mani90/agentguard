package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandlerRejectsMissingToken(t *testing.T) {
	reg := NewRegistry()
	srv := httptest.NewServer(Handler(reg, "secret"))
	defer srv.Close()

	resp, err := http.Get(srv.URL + ActivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestClientListsAndCancels(t *testing.T) {
	reg := NewRegistry()
	cancelled := 0
	reg.Add("sess-1", "claude-sonnet-4", func() { cancelled++ })
	srv := httptest.NewServer(Handler(reg, "secret"))
	defer srv.Close()

	client, err := NewClient(srv.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	active, err := client.Active(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].SessionID != "sess-1" {
		t.Fatalf("active = %+v", active)
	}
	n, err := client.Cancel(context.Background(), "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || cancelled != 1 {
		t.Fatalf("cancel = %d, calls = %d", n, cancelled)
	}
	if reg.Count() != 0 {
		t.Fatalf("registry count = %d", reg.Count())
	}
}

func TestCancelQueryAndMethod(t *testing.T) {
	reg := NewRegistry()
	cancelled := 0
	reg.Add("sess-1", "m", func() { cancelled++ })
	srv := httptest.NewServer(Handler(reg, "secret"))
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+CancelPath+"?session=sess-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Cancelled int `json:"cancelled"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || out.Cancelled != 1 || cancelled != 1 {
		t.Fatalf("status=%d out=%+v cancelled=%d", resp.StatusCode, out, cancelled)
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL+CancelPath, nil)
	req.Header.Set("X-Agentguard-Token", "secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET cancel status = %d", resp.StatusCode)
	}
}

func TestClientRejectsInvalidEndpoint(t *testing.T) {
	if _, err := NewClient("", "x"); err == nil {
		t.Fatal("empty endpoint accepted")
	}
	if _, err := NewClient("ftp://example.com", "x"); err == nil {
		t.Fatal("ftp endpoint accepted")
	}
	if _, err := NewClient("http://", "x"); err == nil {
		t.Fatal("hostless endpoint accepted")
	}
}
