package control

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const tokenHeader = "X-Agentguard-Token"

// Handler returns the authenticated control API for a registry.
func Handler(registry *Registry, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(ActivePath, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token) {
			writeError(w, http.StatusUnauthorized, "invalid control token")
			return
		}
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		active := registry.Active()
		writeJSON(w, http.StatusOK, map[string]any{
			"active": active,
			"count":  len(active),
		})
	})
	mux.HandleFunc(CancelPath, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token) {
			writeError(w, http.StatusUnauthorized, "invalid control token")
			return
		}
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		session := strings.TrimSpace(r.URL.Query().Get("session"))
		if session == "" {
			var req struct {
				Session string `json:"session"`
			}
			body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			_ = json.Unmarshal(body, &req)
			session = strings.TrimSpace(req.Session)
		}
		if session == "" {
			writeError(w, http.StatusBadRequest, "session is required")
			return
		}
		cancelled := registry.Cancel(session)
		writeJSON(w, http.StatusOK, map[string]any{
			"session":   session,
			"cancelled": cancelled,
		})
	})
	return mux
}

// Authorized reports whether a request presents the configured control token.
func Authorized(r *http.Request, token string) bool {
	return authorized(r, token)
}

func authorized(r *http.Request, token string) bool {
	if token == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get(tokenHeader))
	if got == "" {
		if raw := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(raw, "Bearer ") {
			got = strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
		}
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
