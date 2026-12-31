// Package authn implements isolated authentication primitives for NeoPush's Admin Dashboard
// (local username/password with PBKDF2-SHA256 + throttling) and Tenant Portal (OIDC PKCE SSO),
// backed by namespaced server-side sessions and CSRF verification.
package authn

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iterations = 600000
	pbkdf2SaltLen    = 16
	pbkdf2KeyLen     = 32
	minPasswordLen   = 10
	maxThrottleKeys  = 50000
)

var (
	dummyHashOnce sync.Once
	dummyHashVal  string
)

// DummyVerifyPassword runs a PBKDF2 verification against a fixed valid hash so
// login endpoints equalize timing when a username does not exist or is disabled.
func DummyVerifyPassword(plain string) {
	dummyHashOnce.Do(func() {
		h, err := HashPassword("neopush-dummy-timing-equalizer")
		if err == nil {
			dummyHashVal = h
		}
	})
	if dummyHashVal != "" {
		_ = VerifyPassword(plain, dummyHashVal)
	}
}

var (
	// ErrWeakPassword indicates a password shorter than the minimum policy length.
	ErrWeakPassword = errors.New("authn: password must be at least 10 characters")
	// ErrTooManyAttempts indicates login is temporarily locked due to repeated failures.
	ErrTooManyAttempts = errors.New("authn: too many failed login attempts, try again later")
)

// HashPassword derives a salted PBKDF2-HMAC-SHA256 password hash using Go's standard library.
// Format: "pbkdf2-sha256$<iterations>$<salt_b64>$<dk_b64>".
func HashPassword(plain string) (string, error) {
	if len(plain) < minPasswordLen {
		return "", ErrWeakPassword
	}
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("authn: generate salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, plain, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", fmt.Errorf("authn: derive pbkdf2 key: %w", err)
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iterations, enc.EncodeToString(salt), enc.EncodeToString(dk)), nil
}

// VerifyPassword verifies plain against an encoded PBKDF2-HMAC-SHA256 hash in constant time.
func VerifyPassword(plain, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 100000 || iter > 5000000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	wantDK, err := enc.DecodeString(parts[3])
	if err != nil || len(wantDK) == 0 {
		return false
	}
	gotDK, err := pbkdf2.Key(sha256.New, plain, salt, iter, len(wantDK))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(gotDK, wantDK) == 1
}

type throttleEntry struct {
	failures    int
	lockedUntil time.Time
	lastSeen    time.Time
}

// LoginThrottler protects password login endpoints from brute-force attacks via temporary lockout.
type LoginThrottler struct {
	mu          sync.Mutex
	maxFailures int
	lockWindow  time.Duration
	entries     map[string]*throttleEntry
}

// NewLoginThrottler creates a LoginThrottler locking keys for lockWindow after maxFailures consecutive failures.
func NewLoginThrottler(maxFailures int, lockWindow time.Duration) *LoginThrottler {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if lockWindow <= 0 {
		lockWindow = 15 * time.Minute
	}
	return &LoginThrottler{
		maxFailures: maxFailures,
		lockWindow:  lockWindow,
		entries:     make(map[string]*throttleEntry),
	}
}

// Check returns ErrTooManyAttempts if key is currently locked out.
func (t *LoginThrottler) Check(key string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.entries[key]; ok && e.lockedUntil.After(now) {
		return ErrTooManyAttempts
	}
	return nil
}

// RecordFailure increments the failure count for key and locks it when maxFailures is reached.
func (t *LoginThrottler) RecordFailure(key string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.entries) > 10000 {
		for k, e := range t.entries {
			if now.Sub(e.lastSeen) > t.lockWindow*2 && !e.lockedUntil.After(now) {
				delete(t.entries, k)
			}
		}
	}
	e, ok := t.entries[key]
	if !ok {
		if len(t.entries) >= maxThrottleKeys {
			return
		}
		e = &throttleEntry{}
		t.entries[key] = e
	} else if now.Sub(e.lastSeen) > t.lockWindow {
		e = &throttleEntry{}
		t.entries[key] = e
	}
	e.failures++
	e.lastSeen = now
	if e.failures >= t.maxFailures {
		e.lockedUntil = now.Add(t.lockWindow)
	}
}

// Reset clears failure tracking for key after a successful login.
func (t *LoginThrottler) Reset(key string) {
	t.mu.Lock()
	delete(t.entries, key)
	t.mu.Unlock()
}
