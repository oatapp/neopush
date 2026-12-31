// Package server exposes NeoPush's versioned /v1 REST API, S2S HMAC-SHA256 authentication,
// WebSocket gateway endpoint, Prometheus /metrics, and embedded management console.
package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/redis/go-redis/v9"
)

const (
	maxRequestBodyBytes = 1 << 20 // 1 MiB
	maxNonceCacheSize   = 100000
)

var (
	validAppKeyRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
	validNonceRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

func isHexString(s string) bool {
	if len(s)%2 != 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

type ctxKeyApp struct{}

// AppFromContext extracts the authenticated storage.App attached by HMAC auth middleware.
func AppFromContext(ctx context.Context) (storage.App, bool) {
	app, ok := ctx.Value(ctxKeyApp{}).(storage.App)
	return app, ok
}

// ComputeHMACSignature calculates the canonical S2S HMAC-SHA256 signature over
// "<method>\n<request_uri>\n<timestamp>\n<nonce>\n<sha256(body)>".
// requestURI should include the query string when present (e.g. "/v1/devices?user_id=u1").
func ComputeHMACSignature(secret []byte, method, requestURI, timestamp, nonce string, body []byte) string {
	bodyHash := sha256.Sum256(body)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(method))
	mac.Write([]byte("\n"))
	mac.Write([]byte(requestURI))
	mac.Write([]byte("\n"))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("\n"))
	mac.Write([]byte(nonce))
	mac.Write([]byte("\n"))
	mac.Write([]byte(hex.EncodeToString(bodyHash[:])))
	return hex.EncodeToString(mac.Sum(nil))
}

// NonceStore tracks recently seen request nonces to block HMAC replay attacks across single or multiple replicas.
type NonceStore interface {
	CheckAndMark(ctx context.Context, key string, now time.Time) (bool, error)
}

// NonceCache tracks recently seen request nonces in memory with periodic expiration sweeps.
type NonceCache struct {
	mu        sync.Mutex
	entries   map[string]time.Time
	window    time.Duration
	nextSweep time.Time
}

// NewNonceCache initializes an in-memory replay cache with expiration window.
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
func (n *NonceCache) CheckAndMark(_ context.Context, key string, now time.Time) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	if len(n.entries) > 10000 || !now.Before(n.nextSweep) {
		for k, exp := range n.entries {
			if !exp.After(now) {
				delete(n.entries, k)
			}
		}
		n.nextSweep = now.Add(time.Minute)
	}
	if exp, exists := n.entries[key]; exists && exp.After(now) {
		return false, nil
	}
	if len(n.entries) >= maxNonceCacheSize {
		return false, fmt.Errorf("server: nonce cache capacity reached")
	}
	n.entries[key] = now.Add(n.window)
	return true, nil
}

// RedisNonceStore enforces cross-replica HMAC replay protection using Redis SET NX EX.
type RedisNonceStore struct {
	client redis.UniversalClient
	ttl    time.Duration
}

// NewRedisNonceStore creates a Redis-backed NonceStore with key TTL ttl (defaults to 10m).
func NewRedisNonceStore(client redis.UniversalClient, ttl time.Duration) *RedisNonceStore {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &RedisNonceStore{client: client, ttl: ttl}
}

// CheckAndMark atomically marks key in Redis and returns false if it already existed.
func (r *RedisNonceStore) CheckAndMark(ctx context.Context, key string, _ time.Time) (bool, error) {
	ok, err := r.client.SetNX(ctx, "np:nonce:"+key, "1", r.ttl).Result()
	if err != nil {
		return false, fmt.Errorf("server: redis nonce check: %w", err)
	}
	return ok, nil
}

func (s *Server) requireAdminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.adminToken == "" {
			writeJSONError(w, http.StatusNotFound, "admin endpoints disabled")
			return
		}
		authz := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(authz, "Bearer ")
		if !ok || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.adminToken)) != 1 {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized admin request")
			return
		}
		next(w, r)
	}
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
		if len(appKey) > 128 || strings.ContainsAny(appKey, " \t\r\n:") || !validNonceRe.MatchString(nonce) || len(sig) != 64 || !isHexString(sig) {
			writeJSONError(w, http.StatusUnauthorized, "malformed HMAC auth headers")
			return
		}
		now := time.Now()
		clientIP := netguard.ClientIP(r, s.trustedProxies)
		if s.authThrottler != nil {
			if err := s.authThrottler.Check("hmac:"+clientIP, now); err != nil {
				w.Header().Set("Retry-After", "60")
				writeJSONError(w, http.StatusTooManyRequests, "too many authentication failures")
				return
			}
		}

		tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "invalid X-Timestamp")
			return
		}
		skew := now.Sub(time.Unix(tsUnix, 0))
		if skew < -5*time.Minute || skew > 5*time.Minute {
			writeJSONError(w, http.StatusUnauthorized, "timestamp outside replay window")
			return
		}

		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read request body")
			return
		}
		if len(bodyBytes) > maxRequestBodyBytes {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body exceeds 1 MiB limit")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		app, secrets, err := s.engine.GetAppByKeyWithSecrets(r.Context(), appKey)
		if err != nil {
			if s.authThrottler != nil {
				s.authThrottler.RecordFailure("hmac:"+clientIP, now)
			}
			writeJSONError(w, http.StatusUnauthorized, "unknown or disabled app_key")
			return
		}

		matched := false
		for _, sec := range secrets {
			expected := ComputeHMACSignature(sec, r.Method, r.URL.RequestURI(), tsStr, nonce, bodyBytes)
			if hmac.Equal([]byte(sig), []byte(expected)) {
				matched = true
				break
			}
		}
		if !matched {
			if s.authThrottler != nil {
				s.authThrottler.RecordFailure("hmac:"+clientIP, now)
			}
			writeJSONError(w, http.StatusUnauthorized, "invalid signature")
			return
		}
		if s.authThrottler != nil {
			s.authThrottler.Reset("hmac:" + clientIP)
		}
		fresh, err := s.nonces.CheckAndMark(r.Context(), appKey+":"+nonce, now)
		if err != nil {
			slog.ErrorContext(r.Context(), "nonce store check failed", "error", err)
			writeJSONError(w, http.StatusServiceUnavailable, "replay protection temporarily unavailable")
			return
		}
		if !fresh {
			writeJSONError(w, http.StatusUnauthorized, "replayed nonce")
			return
		}

		if s.qpsLimiter != nil && app.QPSLimit > 0 {
			allowed, qErr := s.qpsLimiter.Allow(r.Context(), app.AppID, app.QPSLimit)
			if qErr != nil {
				slog.WarnContext(r.Context(), "qps limiter error (failing open)", "app_id", app.AppID, "error", qErr)
			} else if !allowed {
				w.Header().Set("Retry-After", "1")
				writeJSONError(w, http.StatusTooManyRequests, "app qps limit exceeded")
				return
			}
		}

		ctx := context.WithValue(r.Context(), ctxKeyApp{}, app)
		next(w, r.WithContext(ctx))
	}
}
