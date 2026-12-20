// Package server exposes NeoPush's versioned /v1 REST API, S2S HMAC-SHA256 authentication,
// WebSocket gateway endpoint, Prometheus /metrics, and embedded management console.
package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/storage"
)

type ctxKeyApp struct{}

// AppFromContext extracts the authenticated storage.App attached by HMAC auth middleware.
func AppFromContext(ctx context.Context) (storage.App, bool) {
	app, ok := ctx.Value(ctxKeyApp{}).(storage.App)
	return app, ok
}

// ComputeHMACSignature calculates the canonical S2S HMAC-SHA256 signature over
// "<method>\n<path>\n<timestamp>\n<nonce>\n<sha256(body)>".
func ComputeHMACSignature(secret []byte, method, path, timestamp, nonce string, body []byte) string {
	bodyHash := sha256.Sum256(body)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(method))
	mac.Write([]byte("\n"))
	mac.Write([]byte(path))
	mac.Write([]byte("\n"))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("\n"))
	mac.Write([]byte(nonce))
	mac.Write([]byte("\n"))
	mac.Write([]byte(hex.EncodeToString(bodyHash[:])))
	return hex.EncodeToString(mac.Sum(nil))
}

// NonceCache tracks recently seen request nonces to block HMAC replay attacks.
type NonceCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
	window  time.Duration
}

// NewNonceCache initializes a replay cache with expiration window.
func NewNonceCache(window time.Duration) *NonceCache {
	if window <= 0 {
		window = 5 * time.Minute
	}
	return &NonceCache{
		entries: make(map[string]time.Time),
		window:  window,
	}
}

// CheckAndMark returns false if nonce was already seen within the replay window.
func (n *NonceCache) CheckAndMark(key string, now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	if len(n.entries) > 10000 {
		for k, exp := range n.entries {
			if !exp.After(now) {
				delete(n.entries, k)
			}
		}
	}
	if exp, exists := n.entries[key]; exists && exp.After(now) {
		return false
	}
	n.entries[key] = now.Add(n.window)
	return true
}

func (s *Server) requireHMACAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appKey := r.Header.Get("X-App-Key")
		tsStr := r.Header.Get("X-Timestamp")
		nonce := r.Header.Get("X-Nonce")
		sig := r.Header.Get("X-Signature")
		if appKey == "" || tsStr == "" || nonce == "" || sig == "" {
			writeJSONError(w, http.StatusUnauthorized, "missing HMAC auth headers (X-App-Key, X-Timestamp, X-Nonce, X-Signature)")
			return
		}

		tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "invalid X-Timestamp")
			return
		}
		now := time.Now()
		skew := now.Sub(time.Unix(tsUnix, 0))
		if skew < -5*time.Minute || skew > 5*time.Minute {
			writeJSONError(w, http.StatusUnauthorized, "timestamp outside replay window")
			return
		}

		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read request body")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		app, secret, err := s.engine.GetAppByKeyWithSecret(r.Context(), appKey)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "unknown or disabled app_key")
			return
		}

		expected := ComputeHMACSignature(secret, r.Method, r.URL.Path, tsStr, nonce, bodyBytes)
		if !hmac.Equal([]byte(sig), []byte(expected)) {
			writeJSONError(w, http.StatusUnauthorized, "invalid signature")
			return
		}
		if !s.nonces.CheckAndMark(appKey+":"+nonce, now) {
			writeJSONError(w, http.StatusUnauthorized, "replayed nonce")
			return
		}

		ctx := context.WithValue(r.Context(), ctxKeyApp{}, app)
		next(w, r.WithContext(ctx))
	}
}
