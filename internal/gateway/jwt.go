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

const (
	maxTokenLen         = 4096
	maxClaimIDLen       = 128
	jwtClockSkewSec     = 60
	maxTokenLifetimeSec = 7 * 86400
	maxSecretCacheSize  = 50000
)

// ClientClaims represents the HS256 JWT payload issued to client SDKs for long-connection AUTH.
type ClientClaims struct {
	AppID    int64  `json:"app_id"`
	UserID   string `json:"sub"`
	DeviceID string `json:"dev"`
	Exp      int64  `json:"exp"`
	Iat      int64  `json:"iat"`
	Nbf      int64  `json:"nbf,omitempty"`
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

func validClaimID(s string) bool {
	if len(s) > maxClaimIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// VerifyClientToken verifies an HS256 JWT signature, lifetime, and claim constraints.
func VerifyClientToken(token string, appSecret []byte, now time.Time) (ClientClaims, error) {
	if len(appSecret) == 0 || token == "" || len(token) > maxTokenLen {
		return ClientClaims{}, fmt.Errorf("%w: invalid token length or secret", ErrInvalidToken)
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return ClientClaims{}, fmt.Errorf("%w: whitespace not allowed", ErrInvalidToken)
	}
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
	if hdr.Typ != "" && !strings.EqualFold(hdr.Typ, "JWT") {
		return ClientClaims{}, fmt.Errorf("%w: unsupported typ %q", ErrInvalidToken, hdr.Typ)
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
	if claims.AppID <= 0 {
		return ClientClaims{}, fmt.Errorf("%w: invalid app_id", ErrInvalidToken)
	}
	nowUnix := now.Unix()
	if claims.Exp <= nowUnix {
		return ClientClaims{}, fmt.Errorf("%w: token expired", ErrInvalidToken)
	}
	if claims.Nbf > 0 && claims.Nbf > nowUnix+jwtClockSkewSec {
		return ClientClaims{}, fmt.Errorf("%w: token not yet valid", ErrInvalidToken)
	}
	if claims.Iat > 0 && claims.Iat > nowUnix+jwtClockSkewSec {
		return ClientClaims{}, fmt.Errorf("%w: token issued in future", ErrInvalidToken)
	}
	if (claims.Iat > 0 && claims.Exp-claims.Iat > maxTokenLifetimeSec) || claims.Exp-nowUnix > maxTokenLifetimeSec {
		return ClientClaims{}, fmt.Errorf("%w: token lifetime exceeds maximum", ErrInvalidToken)
	}
	if !validClaimID(claims.UserID) || !validClaimID(claims.DeviceID) {
		return ClientClaims{}, fmt.Errorf("%w: invalid claim identifier", ErrInvalidToken)
	}
	return claims, nil
}

// VerifyClientTokenAny verifies token against one or more candidate secrets (supporting dual-secret rotation).
func VerifyClientTokenAny(token string, secrets [][]byte, now time.Time) (ClientClaims, error) {
	var lastErr error = ErrInvalidToken
	for _, sec := range secrets {
		claims, err := VerifyClientToken(token, sec, now)
		if err == nil {
			return claims, nil
		}
		lastErr = err
	}
	return ClientClaims{}, lastErr
}

type cachedSecret struct {
	secrets  [][]byte
	notFound bool
	exp      time.Time
}

// SecretCache caches decrypted app signing secrets locally with a short TTL and negative caching
// to protect Postgres from random app_id WebSocket handshake floods.
type SecretCache struct {
	mu          sync.RWMutex
	entries     map[int64]cachedSecret
	ttl         time.Duration
	negativeTTL time.Duration
	loader      func(ctx context.Context, appID int64) ([][]byte, error)
}

// NewSecretCache creates a SecretCache backed by a single-secret loader.
func NewSecretCache(ttl time.Duration, loader func(ctx context.Context, appID int64) ([]byte, error)) *SecretCache {
	return NewMultiSecretCache(ttl, func(ctx context.Context, appID int64) ([][]byte, error) {
		sec, err := loader(ctx, appID)
		if err != nil {
			return nil, err
		}
		return [][]byte{sec}, nil
	})
}

// NewMultiSecretCache creates a SecretCache supporting multiple active secrets per app during rotation.
func NewMultiSecretCache(ttl time.Duration, loader func(ctx context.Context, appID int64) ([][]byte, error)) *SecretCache {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &SecretCache{
		entries:     make(map[int64]cachedSecret),
		ttl:         ttl,
		negativeTTL: min(ttl, 15*time.Second),
		loader:      loader,
	}
}

// Get returns the primary signing secret for appID.
func (c *SecretCache) Get(ctx context.Context, appID int64) ([]byte, error) {
	secs, err := c.GetAll(ctx, appID)
	if err != nil || len(secs) == 0 {
		return nil, ErrInvalidToken
	}
	return secs[0], nil
}

// GetAll returns all currently valid signing secrets for appID from cache or reloads via loader.
func (c *SecretCache) GetAll(ctx context.Context, appID int64) ([][]byte, error) {
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.entries[appID]
	c.mu.RUnlock()
	if ok && entry.exp.After(now) {
		if entry.notFound {
			return nil, ErrInvalidToken
		}
		return entry.secrets, nil
	}

	secrets, err := c.loader(ctx, appID)
	if err != nil {
		// Negative cache to shield Postgres from unknown/disabled app_id floods.
		c.mu.Lock()
		if len(c.entries) > 10000 {
			for k, e := range c.entries {
				if !e.exp.After(now) {
					delete(c.entries, k)
				}
			}
		}
		if len(c.entries) < maxSecretCacheSize {
			c.entries[appID] = cachedSecret{notFound: true, exp: now.Add(c.negativeTTL)}
		}
		c.mu.Unlock()
		return nil, err
	}
	copied := make([][]byte, 0, len(secrets))
	for _, s := range secrets {
		copied = append(copied, append([]byte(nil), s...))
	}
	c.mu.Lock()
	c.entries[appID] = cachedSecret{secrets: copied, exp: now.Add(c.ttl)}
	c.mu.Unlock()
	return copied, nil
}

// Invalidate removes appID from the local secret cache immediately (e.g., on key rotation pub/sub event).
func (c *SecretCache) Invalidate(appID int64) {
	c.mu.Lock()
	delete(c.entries, appID)
	c.mu.Unlock()
}
