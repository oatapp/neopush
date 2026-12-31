package authn

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// NamespaceAdmin isolates platform administrator sessions from tenant portal sessions.
	NamespaceAdmin = "admin"
	// NamespacePortal isolates tenant portal user sessions from platform admin sessions.
	NamespacePortal = "portal"

	// AdminCookieName is the HTTP-only cookie carrying an Admin Dashboard session ID.
	AdminCookieName = "np_admin_sid"
	// PortalCookieName is the HTTP-only cookie carrying a Tenant Portal session ID.
	PortalCookieName = "np_portal_sid"

	maxMemorySessions = 50000
)

// ErrSessionNotFound indicates the session ID does not exist or has expired.
var ErrSessionNotFound = errors.New("authn: session not found")

// Session represents a server-side authenticated human session.
type Session struct {
	ID         string    `json:"id"`
	Namespace  string    `json:"namespace"` // admin | portal
	SubjectID  int64     `json:"subject_id"`
	Username   string    `json:"username,omitempty"`
	Email      string    `json:"email,omitempty"`
	Name       string    `json:"name,omitempty"`
	CSRFToken  string    `json:"csrf_token"`
	CreatedAt  time.Time `json:"created_at"`
	IdleUntil  time.Time `json:"idle_until"`
	AbsoluteAt time.Time `json:"absolute_at"`
}

// SessionStore persists namespaced server-side sessions in memory or Redis.
type SessionStore interface {
	Create(ctx context.Context, sess Session, idleTTL, absTTL time.Duration) (Session, error)
	Get(ctx context.Context, namespace, id string) (Session, error)
	Touch(ctx context.Context, namespace, id string, idleTTL time.Duration) error
	Delete(ctx context.Context, namespace, id string) error
}

// NewRandomToken generates n random bytes encoded as URL-safe base64.
func NewRandomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("authn: random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// MemorySessionStore is a thread-safe in-memory SessionStore for development and tests with expired-session sweeping.
type MemorySessionStore struct {
	mu        sync.RWMutex
	sessions  map[string]Session
	lastSweep time.Time
}

// NewMemorySessionStore initializes an empty MemorySessionStore.
func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{sessions: make(map[string]Session)}
}

func memSessionKey(ns, id string) string { return ns + ":" + id }

// Create stores a new session with fresh random ID and CSRF token.
func (m *MemorySessionStore) Create(_ context.Context, sess Session, idleTTL, absTTL time.Duration) (Session, error) {
	if idleTTL <= 0 {
		idleTTL = 30 * time.Minute
	}
	if absTTL <= 0 {
		absTTL = 8 * time.Hour
	}
	id, err := NewRandomToken(32)
	if err != nil {
		return Session{}, err
	}
	csrf, err := NewRandomToken(24)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC()
	sess.ID = id
	sess.CSRFToken = csrf
	sess.CreatedAt = now
	sess.IdleUntil = now.Add(idleTTL)
	sess.AbsoluteAt = now.Add(absTTL)

	m.mu.Lock()
	if len(m.sessions) > 1024 || m.lastSweep.IsZero() || now.Sub(m.lastSweep) >= 5*time.Minute {
		for k, s := range m.sessions {
			if !s.IdleUntil.After(now) || !s.AbsoluteAt.After(now) {
				delete(m.sessions, k)
			}
		}
		m.lastSweep = now
	}
	if len(m.sessions) >= maxMemorySessions {
		m.mu.Unlock()
		return Session{}, errors.New("authn: session store capacity reached")
	}
	m.sessions[memSessionKey(sess.Namespace, sess.ID)] = sess
	m.mu.Unlock()
	return sess, nil
}

// Get retrieves an unexpired session strictly matching namespace and id.
func (m *MemorySessionStore) Get(_ context.Context, namespace, id string) (Session, error) {
	now := time.Now().UTC()
	m.mu.RLock()
	sess, ok := m.sessions[memSessionKey(namespace, id)]
	m.mu.RUnlock()
	if !ok || sess.Namespace != namespace || !sess.IdleUntil.After(now) || !sess.AbsoluteAt.After(now) {
		return Session{}, ErrSessionNotFound
	}
	return sess, nil
}

// Touch slides the idle timeout up to AbsoluteAt.
func (m *MemorySessionStore) Touch(_ context.Context, namespace, id string, idleTTL time.Duration) error {
	now := time.Now().UTC()
	k := memSessionKey(namespace, id)
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[k]
	if !ok || !sess.AbsoluteAt.After(now) {
		return ErrSessionNotFound
	}
	nextIdle := now.Add(idleTTL)
	if nextIdle.After(sess.AbsoluteAt) {
		nextIdle = sess.AbsoluteAt
	}
	sess.IdleUntil = nextIdle
	m.sessions[k] = sess
	return nil
}

// Delete removes a session immediately.
func (m *MemorySessionStore) Delete(_ context.Context, namespace, id string) error {
	m.mu.Lock()
	delete(m.sessions, memSessionKey(namespace, id))
	m.mu.Unlock()
	return nil
}

// RedisSessionStore persists namespaced sessions in Redis under np:sess:<namespace>:<id>.
type RedisSessionStore struct {
	client redis.UniversalClient
}

// NewRedisSessionStore creates a Redis-backed SessionStore (standalone, Sentinel, or Cluster).
func NewRedisSessionStore(client redis.UniversalClient) *RedisSessionStore {
	return &RedisSessionStore{client: client}
}

func redisSessionKey(ns, id string) string {
	return fmt.Sprintf("np:sess:%s:%s", ns, id)
}

// Create generates and stores a session in Redis with TTL bounded by idleTTL and absTTL.
func (r *RedisSessionStore) Create(ctx context.Context, sess Session, idleTTL, absTTL time.Duration) (Session, error) {
	if idleTTL <= 0 {
		idleTTL = 30 * time.Minute
	}
	if absTTL <= 0 {
		absTTL = 8 * time.Hour
	}
	id, err := NewRandomToken(32)
	if err != nil {
		return Session{}, err
	}
	csrf, err := NewRandomToken(24)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC()
	sess.ID = id
	sess.CSRFToken = csrf
	sess.CreatedAt = now
	sess.IdleUntil = now.Add(idleTTL)
	sess.AbsoluteAt = now.Add(absTTL)

	raw, err := json.Marshal(sess)
	if err != nil {
		return Session{}, err
	}
	ttl := min(idleTTL, absTTL)
	if err := r.client.Set(ctx, redisSessionKey(sess.Namespace, sess.ID), raw, ttl).Err(); err != nil {
		return Session{}, fmt.Errorf("authn: redis set session: %w", err)
	}
	return sess, nil
}

// Get fetches and validates a namespaced session from Redis.
func (r *RedisSessionStore) Get(ctx context.Context, namespace, id string) (Session, error) {
	raw, err := r.client.Get(ctx, redisSessionKey(namespace, id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("authn: redis get session: %w", err)
	}
	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return Session{}, ErrSessionNotFound
	}
	now := time.Now().UTC()
	if sess.Namespace != namespace || !sess.AbsoluteAt.After(now) {
		return Session{}, ErrSessionNotFound
	}
	return sess, nil
}

// Touch refreshes the Redis TTL up to the session's absolute deadline.
func (r *RedisSessionStore) Touch(ctx context.Context, namespace, id string, idleTTL time.Duration) error {
	sess, err := r.Get(ctx, namespace, id)
	if err != nil {
		return err
	}
	rem := time.Until(sess.AbsoluteAt)
	if rem <= 0 {
		return ErrSessionNotFound
	}
	ttl := min(idleTTL, rem)
	return r.client.Expire(ctx, redisSessionKey(namespace, id), ttl).Err()
}

// Delete revokes a session from Redis immediately.
func (r *RedisSessionStore) Delete(ctx context.Context, namespace, id string) error {
	return r.client.Del(ctx, redisSessionKey(namespace, id)).Err()
}

// SetSessionCookie writes an HttpOnly, SameSite=Lax session cookie scoped to "/".
func SetSessionCookie(w http.ResponseWriter, name, value string, maxAgeSec int, secure bool) {
	SetSessionCookieWithPath(w, name, value, "/", maxAgeSec, secure)
}

// SetSessionCookieWithPath writes an HttpOnly, SameSite=Lax session cookie scoped to path.
func SetSessionCookieWithPath(w http.ResponseWriter, name, value, path string, maxAgeSec int, secure bool) {
	if path == "" {
		path = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAgeSec,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie expires a session cookie scoped to "/" on the client.
func ClearSessionCookie(w http.ResponseWriter, name string, secure bool) {
	SetSessionCookieWithPath(w, name, "", "/", -1, secure)
}

// ClearSessionCookieWithPath expires a session cookie scoped to path on the client.
func ClearSessionCookieWithPath(w http.ResponseWriter, name, path string, secure bool) {
	SetSessionCookieWithPath(w, name, "", path, -1, secure)
}

// VerifyCSRF checks synchronizer token (X-CSRF-Token) and Sec-Fetch-Site on state-changing HTTP methods.
func VerifyCSRF(r *http.Request, expectedToken string) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	got := r.Header.Get("X-CSRF-Token")
	return got != "" && expectedToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expectedToken)) == 1
}
