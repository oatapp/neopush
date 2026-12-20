// Package gateway implements the NeoPush WebSocket binary long-connection gateway.
// It has zero direct database dependencies and communicates exclusively with router and backend interfaces.
package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidToken indicates a malformed, expired, or invalidly signed client JWT.
	ErrInvalidToken = errors.New("gateway: invalid auth token")
)

// ClientClaims represents the HS256 JWT payload issued to client SDKs for long-connection AUTH.
type ClientClaims struct {
	AppID    int64  `json:"app_id"`
	UserID   string `json:"sub"`
	DeviceID string `json:"dev"`
	Exp      int64  `json:"exp"`
	Iat      int64  `json:"iat"`
	KeyID    string `json:"kid,omitempty"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid,omitempty"`
}

// SignClientToken mints a short-lived HS256 JWT using appSecret so client SDKs never hold AppSecret.
func SignClientToken(claims ClientClaims, appSecret []byte) (string, error) {
	if len(appSecret) == 0 {
		return "", fmt.Errorf("%w: empty signing secret", ErrInvalidToken)
	}
	if claims.Iat == 0 {
		claims.Iat = time.Now().Unix()
	}
	if claims.Exp == 0 {
		claims.Exp = claims.Iat + 3600
	}

	hdrBytes, err := json.Marshal(jwtHeader{Alg: "HS256", Typ: "JWT", Kid: claims.KeyID})
	if err != nil {
		return "", fmt.Errorf("marshal jwt header: %w", err)
	}
	payBytes, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal jwt claims: %w", err)
	}

	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(hdrBytes) + "." + enc.EncodeToString(payBytes)
	mac := hmac.New(sha256.New, appSecret)
	mac.Write([]byte(signingInput))
	sig := enc.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

// VerifyClientToken verifies an HS256 JWT signature and expiration timestamp.
func VerifyClientToken(token string, appSecret []byte, now time.Time) (ClientClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ClientClaims{}, fmt.Errorf("%w: wrong segment count", ErrInvalidToken)
	}
	enc := base64.RawURLEncoding
	hdrRaw, err := enc.DecodeString(parts[0])
	if err != nil {
		return ClientClaims{}, fmt.Errorf("%w: decode header: %w", ErrInvalidToken, err)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil || hdr.Alg != "HS256" {
		return ClientClaims{}, fmt.Errorf("%w: unsupported alg %q", ErrInvalidToken, hdr.Alg)
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, appSecret)
	mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	gotSig, err := enc.DecodeString(parts[2])
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		return ClientClaims{}, fmt.Errorf("%w: signature mismatch", ErrInvalidToken)
	}

	payRaw, err := enc.DecodeString(parts[1])
	if err != nil {
		return ClientClaims{}, fmt.Errorf("%w: decode claims: %w", ErrInvalidToken, err)
	}
	var claims ClientClaims
	if err := json.Unmarshal(payRaw, &claims); err != nil {
		return ClientClaims{}, fmt.Errorf("%w: unmarshal claims: %w", ErrInvalidToken, err)
	}
	if claims.Exp <= now.Unix() {
		return ClientClaims{}, fmt.Errorf("%w: token expired", ErrInvalidToken)
	}
	return claims, nil
}

type cachedSecret struct {
	secret []byte
	exp    time.Time
}

// SecretCache caches decrypted app signing secrets locally with a short TTL for zero-DB gateway verification.
type SecretCache struct {
	mu      sync.RWMutex
	entries map[int64]cachedSecret
	ttl     time.Duration
	loader  func(ctx context.Context, appID int64) ([]byte, error)
}

// NewSecretCache creates a SecretCache backed by loader with cache duration ttl.
func NewSecretCache(ttl time.Duration, loader func(ctx context.Context, appID int64) ([]byte, error)) *SecretCache {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &SecretCache{
		entries: make(map[int64]cachedSecret),
		ttl:     ttl,
		loader:  loader,
	}
}

// Get returns the signing secret for appID from cache or reloads it via loader on miss/expiry.
func (c *SecretCache) Get(ctx context.Context, appID int64) ([]byte, error) {
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.entries[appID]
	c.mu.RUnlock()
	if ok && entry.exp.After(now) {
		return entry.secret, nil
	}

	secret, err := c.loader(ctx, appID)
	if err != nil {
		return nil, err
	}
	cp := append([]byte(nil), secret...)
	c.mu.Lock()
	c.entries[appID] = cachedSecret{secret: cp, exp: now.Add(c.ttl)}
	c.mu.Unlock()
	return cp, nil
}

// Invalidate removes appID from the local secret cache immediately (e.g., on key rotation pub/sub event).
func (c *SecretCache) Invalidate(appID int64) {
	c.mu.Lock()
	delete(c.entries, appID)
	c.mu.Unlock()
}
