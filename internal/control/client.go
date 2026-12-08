package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to a running proxy's local control plane.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient validates an endpoint and returns a control client.
// An address such as 127.0.0.1:4000 gets an http:// prefix.
func NewClient(endpoint, token string) (*Client, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("control endpoint is empty")
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid control endpoint %q", endpoint)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return &Client{
		baseURL: u.String(),
		token:   strings.TrimSpace(token),
		http:    &http.Client{Timeout: 2 * time.Second},
	}, nil
}

// Active returns the current in-flight requests.
func (c *Client) Active(ctx context.Context) ([]ActiveRequest, error) {
	var out struct {
		Active []ActiveRequest `json:"active"`
		Count  int             `json:"count"`
	}
	if err := c.do(ctx, http.MethodGet, ActivePath, nil, &out); err != nil {
		return nil, err
	}
	if out.Active == nil {
		out.Active = []ActiveRequest{}
	}
	return out.Active, nil
}

// Cancel asks the proxy to cancel every active request for a session.
func (c *Client) Cancel(ctx context.Context, sessionID string) (int, error) {
	body, _ := json.Marshal(map[string]string{"session": sessionID})
	var out struct {
		Cancelled int `json:"cancelled"`
	}
	if err := c.do(ctx, http.MethodPost, CancelPath, body, &out); err != nil {
		return 0, err
	}
	return out.Cancelled, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set(tokenHeader, c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("control %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
