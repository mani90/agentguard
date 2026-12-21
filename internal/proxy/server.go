package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/control"
	"github.com/mani90/agentguard/internal/telemetry"
)

// Recorder is the storage sink for sanitized turn records.
type Recorder interface {
	Record(telemetry.TurnRecord) error
}

const (
	DefaultAnthropicURL = config.DefaultAnthropicUpstreamURL
	DefaultOpenAIURL    = config.DefaultOpenAIUpstreamURL
	DefaultMaxBodyBytes = 8 << 20
	shutdownGrace       = 10 * time.Second
)

// Options configures a Server. Zero values select production defaults.
type Options struct {
	AnthropicURL     string
	OpenAIURL        string
	MaxBodyBytes     int64
	Transport        http.RoundTripper
	Control          *control.Registry
	ControlToken     string
	AllowNonLoopback bool
	// AgentKey locates this capture inside its tree; recorded on every turn
	// so the monitor can rebuild parent/child relationships.
	AgentKey string
}

type bodyKey struct{}

type accKey struct{}

// Server is the Phase 0 localhost proxy.
type Server struct {
	addr             string
	recorder         Recorder
	verbose          bool
	maxBodyBytes     int64
	anthropic        *httputil.ReverseProxy
	openaiRP         *httputil.ReverseProxy
	httpSrv          *http.Server
	control          *control.Registry
	controlToken     string
	allowNonLoopback bool
	agentKey         string
	sessions         *sessionTracker
}

// NewServer builds a Server with production defaults.
func NewServer(addr string, rec Recorder, verbose bool) *Server {
	return NewServerWithOptions(addr, rec, verbose, Options{})
}

// NewServerWithOptions builds a Server, allowing tests to redirect upstreams.
func NewServerWithOptions(addr string, rec Recorder, verbose bool, opts Options) *Server {
	if opts.AnthropicURL == "" {
		opts.AnthropicURL = DefaultAnthropicURL
	}
	if opts.OpenAIURL == "" {
		opts.OpenAIURL = DefaultOpenAIURL
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if opts.Transport == nil {
		opts.Transport = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConnsPerHost: 32,
			ForceAttemptHTTP2:   true,
		}
	}
	if rec != nil {
		rec = &guardedRecorder{rec: rec}
	}
	s := &Server{
		addr:             addr,
		recorder:         rec,
		verbose:          verbose,
		maxBodyBytes:     opts.MaxBodyBytes,
		control:          opts.Control,
		controlToken:     opts.ControlToken,
		allowNonLoopback: opts.AllowNonLoopback,
		agentKey:         strings.TrimSpace(opts.AgentKey),
		sessions:         newSessionTracker(),
	}
	s.anthropic = newReverseProxy(opts.AnthropicURL, opts.Transport, verbose)
	s.openaiRP = newReverseProxy(opts.OpenAIURL, opts.Transport, verbose)
	return s
}

func newReverseProxy(target string, transport http.RoundTripper, verbose bool) *httputil.ReverseProxy {
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		u = &url.URL{Scheme: "http", Host: target}
	}
	p := httputil.NewSingleHostReverseProxy(u)
	p.Transport = transport
	p.FlushInterval = -1 // stream immediately; never buffer SSE
	original := p.Director
	p.Director = func(req *http.Request) {
		original(req)
		// Let Go's transport negotiate gzip and decompress transparently;
		// forwarding a client Accept-Encoding would reach us compressed.
		req.Header.Del("Accept-Encoding")
		if body, ok := req.Context().Value(bodyKey{}).([]byte); ok {
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
			req.TransferEncoding = nil
			req.Header.Del("Content-Length")
			req.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
	}
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if verbose {
			log.Printf("agentguard: proxy error %s %s: %v", r.Method, r.URL.Path, err)
		}
		http.Error(w, "upstream error", http.StatusBadGateway)
	}
	p.ModifyResponse = func(resp *http.Response) error {
		acc, _ := resp.Request.Context().Value(accKey{}).(turnAccumulator)
		if acc == nil {
			return nil
		}
		acc.OnResponseHeaders(resp.Header)
		ct := resp.Header.Get("Content-Type")
		switch {
		case strings.Contains(ct, "text/event-stream"):
			resp.Body = NewSSETee(resp.Body, acc.OnFrame)
		case strings.Contains(ct, "json"):
			return bufferJSON(resp, acc)
		}
		return nil
	}
	return p
}

func bufferJSON(resp *http.Response, acc turnAccumulator) error {
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	acc.OnJSON(b)
	resp.Body = io.NopCloser(bytes.NewReader(b))
	resp.ContentLength = int64(len(b))
	resp.Header.Set("Content-Length", strconv.Itoa(len(b)))
	return nil
}

// Handler returns the proxy routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"status\":\"ok\",\"phase\":0}\n")
	})
	if s.control != nil && s.controlToken != "" {
		mux.Handle(control.Prefix+"/", control.Handler(s.control, s.controlToken))
	}
	mux.HandleFunc("/", s.handle)
	return mux
}

func (s *Server) validProxyHost(authority string) bool {
	host, port := authority, ""
	if parsedHost, parsedPort, err := net.SplitHostPort(authority); err == nil {
		host, port = parsedHost, parsedPort
	} else if strings.HasPrefix(authority, "[") && strings.HasSuffix(authority, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(authority, "["), "]")
	}
	if !isAllowedLoopbackHost(host) {
		return false
	}
	_, configuredPort, err := net.SplitHostPort(s.addr)
	if err == nil && configuredPort != "" && configuredPort != "0" && port != configuredPort {
		return false
	}
	return true
}

func validLoopbackOrigin(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	return isAllowedLoopbackHost(u.Hostname())
}

func isAllowedLoopbackHost(host string) bool {
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	provider, kind, ok := route(r.URL.Path)
	if !ok {
		http.Error(w, "unsupported path", http.StatusNotFound)
		return
	}
	if (!s.allowNonLoopback && !s.validProxyHost(r.Host)) || !validLoopbackOrigin(r.Header.Get("Origin")) {
		http.Error(w, "proxy requests must come from a loopback origin", http.StatusForbidden)
		return
	}
	if s.allowNonLoopback && !control.Authorized(r, s.controlToken) {
		http.Error(w, "proxy authentication required", http.StatusUnauthorized)
		return
	}
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}

	body, err := io.ReadAll(http.MaxBytesReader(sw, r.Body, s.maxBodyBytes))
	if err != nil {
		if s.verbose {
			log.Printf("agentguard: read body %s: %v", r.URL.Path, err)
		}
		http.Error(sw, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	_ = r.Body.Close()

	if kind == "chat" {
		if nb, changed := EnsureStreamOptions(body); changed {
			body = nb
		}
	}

	var acc turnAccumulator
	switch provider {
	case "anthropic":
		acc = newAnthropicAccumulatorWithTracker(body, s.sessions)
	case "openai":
		acc = newOpenAIAccumulatorWithTracker(body, kind == "responses", s.sessions)
	}

	if s.agentKey != "" && kind != "count_tokens" {
		setAgentKey(acc, s.agentKey)
	}
	ctx := context.WithValue(r.Context(), bodyKey{}, body)
	ctx = context.WithValue(ctx, accKey{}, acc)
	var cancel context.CancelFunc
	if s.control != nil && kind != "count_tokens" {
		sessionID, model := acc.Identity()
		ctx, cancel = context.WithCancel(ctx)
		controlID := s.control.Add(telemetry.NormalizeSessionID(sessionID), model, cancel)
		defer func() {
			cancel()
			s.control.Remove(controlID)
		}()
	}
	p := s.anthropic
	if provider == "openai" {
		p = s.openaiRP
	}
	p.ServeHTTP(sw, r.WithContext(ctx))

	if kind == "count_tokens" {
		return
	}
	rec := acc.Finish(sw.status, time.Since(start))
	if cancel != nil && ctx.Err() != nil {
		rec.ErrorSignatures = append(rec.ErrorSignatures, ErrUpstreamCancelled.Error())
	}
	if s.recorder != nil {
		if err := s.recorder.Record(rec); err != nil && s.verbose {
			log.Printf("agentguard: recorder: %v", err)
		}
	}
	if s.verbose {
		log.Printf("agentguard: %s model=%s status=%d stream=%t tokens(in=%d cache_r=%d cache_w=%d out=%d) cost=$%.6f",
			provider, rec.Model, rec.StatusCode, rec.Stream,
			rec.InputTokens, rec.CacheReadTokens, rec.CacheWriteTokens, rec.OutputTokens, rec.CostUSD)
	}
}

func route(path string) (provider, kind string, ok bool) {
	switch {
	case path == "/v1/messages" || strings.HasPrefix(path, "/v1/messages/"):
		if strings.HasSuffix(path, "/count_tokens") {
			return "anthropic", "count_tokens", true
		}
		return "anthropic", "messages", true
	case path == "/v1/chat/completions":
		return "openai", "chat", true
	case path == "/v1/responses":
		return "openai", "responses", true
	}
	return "", "", false
}

// Start blocks until the listener stops.
func (s *Server) Start() error {
	return s.Run(context.Background())
}

// Run serves until ctx is cancelled, then drains in-flight requests.
func (s *Server) Run(ctx context.Context) error {
	if s.allowNonLoopback && strings.TrimSpace(s.controlToken) == "" {
		return errors.New("allow_non_loopback requires a proxy authentication token")
	}
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.addr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.httpSrv = srv
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Addr returns the configured listen address.
func (s *Server) Addr() string { return s.addr }

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
