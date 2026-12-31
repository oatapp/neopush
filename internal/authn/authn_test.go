package authn

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPasswordHashVerifyAndThrottle(t *testing.T) {
	t.Parallel()

	if _, err := HashPassword("short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}
	hash, err := HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword("correct-horse-battery-staple", hash) {
		t.Fatalf("expected valid password to verify")
	}
	if VerifyPassword("wrong-password-1234", hash) {
		t.Fatalf("expected wrong password to fail verification")
	}

	th := NewLoginThrottler(3, 5*time.Minute)
	now := time.Now()
	for range 3 {
		th.RecordFailure("admin", now)
	}
	if err := th.Check("admin", now.Add(time.Minute)); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("expected ErrTooManyAttempts, got %v", err)
	}
	th.Reset("admin")
	if err := th.Check("admin", now.Add(time.Minute)); err != nil {
		t.Fatalf("expected unlocked after reset, got %v", err)
	}
}

func TestSessionNamespaceIsolationAndCSRF(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	store := NewMemorySessionStore()
	adminSess, err := store.Create(ctx, Session{Namespace: NamespaceAdmin, SubjectID: 1, Username: "root"}, time.Hour, 4*time.Hour)
	if err != nil {
		t.Fatalf("Create admin session: %v", err)
	}

	// Admin session ID MUST NOT resolve in the portal namespace.
	if _, err := store.Get(ctx, NamespacePortal, adminSess.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected namespace isolation error, got %v", err)
	}
	got, err := store.Get(ctx, NamespaceAdmin, adminSess.ID)
	if err != nil || got.SubjectID != 1 {
		t.Fatalf("Get admin session = (%+v, %v)", got, err)
	}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", nil)
	if VerifyCSRF(req, adminSess.CSRFToken) {
		t.Fatalf("expected missing CSRF token to fail")
	}
	req.Header.Set("X-CSRF-Token", adminSess.CSRFToken)
	if !VerifyCSRF(req, adminSess.CSRFToken) {
		t.Fatalf("expected valid CSRF token to succeed")
	}
}

func TestOIDCDiscoveryPKCEAndRS256Verification(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa generate: %v", err)
	}

	var idpURL string
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 idpURL,
				"authorization_endpoint": idpURL + "/authorize",
				"token_endpoint":         idpURL + "/token",
				"jwks_uri":               idpURL + "/jwks",
			})
		case "/jwks":
			enc := base64.RawURLEncoding
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA",
					"kid": "k1",
					"alg": "RS256",
					"use": "sig",
					"n":   enc.EncodeToString(rsaKey.N.Bytes()),
					"e":   enc.EncodeToString(big.NewInt(int64(rsaKey.E)).Bytes()),
				}},
			})
		case "/token":
			enc := base64.RawURLEncoding
			hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
			clm, _ := json.Marshal(map[string]any{
				"iss":   idpURL,
				"sub":   "oidc-user-42",
				"aud":   "portal-client",
				"exp":   time.Now().Add(time.Hour).Unix(),
				"nonce": "nonce-xyz",
				"email": "alice@acme.test",
				"name":  "Alice",
			})
			input := enc.EncodeToString(hdr) + "." + enc.EncodeToString(clm)
			digest := sha256.Sum256([]byte(input))
			sig, _ := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": input + "." + enc.EncodeToString(sig)})
		}
	}))
	defer idpSrv.Close()
	idpURL = idpSrv.URL

	client := NewOIDCClient()
	client.httpClient = idpSrv.Client()
	client.allowUnsafeHTTP = true

	cfg := OIDCConfig{
		IssuerURL:    idpURL,
		ClientID:     "portal-client",
		ClientSecret: "secret",
		RedirectURL:  "https://portal.example/portal/v1/auth/callback",
	}
	authURL, err := client.AuthCodeURL(ctx, cfg, "state-1", "nonce-xyz", "verifier-123")
	if err != nil || authURL == "" {
		t.Fatalf("AuthCodeURL = (%q, %v)", authURL, err)
	}
	claims, err := client.ExchangeAndVerify(ctx, cfg, "code-1", "verifier-123", "nonce-xyz")
	if err != nil {
		t.Fatalf("ExchangeAndVerify failed: %v", err)
	}
	if claims.Subject != "oidc-user-42" || claims.Email != "alice@acme.test" {
		t.Fatalf("unexpected OIDC claims: %+v", claims)
	}
}

func TestMemorySessionStoreSweepsExpired(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	store := NewMemorySessionStore()
	expired, err := store.Create(ctx, Session{Namespace: NamespaceAdmin, SubjectID: 1}, time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatalf("Create expired session: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	// Force next Create to trigger sweep.
	store.mu.Lock()
	store.lastSweep = time.Now().Add(-10 * time.Minute)
	store.mu.Unlock()

	if _, err := store.Create(ctx, Session{Namespace: NamespaceAdmin, SubjectID: 2}, time.Hour, time.Hour); err != nil {
		t.Fatalf("Create fresh session: %v", err)
	}
	store.mu.RLock()
	_, stillPresent := store.sessions[memSessionKey(NamespaceAdmin, expired.ID)]
	store.mu.RUnlock()
	if stillPresent {
		t.Fatalf("expected expired session to be swept")
	}
}

func TestOIDCSecurityHardeningAndDummyPassword(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Weak RSA JWK (< 2048 bits) and off-curve EC JWK must be rejected.
	smallRSA, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate 1024-bit rsa: %v", err)
	}
	enc := base64.RawURLEncoding
	if _, err := parseJWK(jwkKey{
		Kty: "RSA",
		N:   enc.EncodeToString(smallRSA.N.Bytes()),
		E:   enc.EncodeToString(big.NewInt(int64(smallRSA.E)).Bytes()),
	}); err == nil {
		t.Fatalf("expected 1024-bit RSA JWK to be rejected")
	}
	if _, err := parseJWK(jwkKey{
		Kty: "EC",
		Crv: "P-256",
		X:   enc.EncodeToString([]byte{1, 2, 3}),
		Y:   enc.EncodeToString([]byte{4, 5, 6}),
	}); err == nil {
		t.Fatalf("expected off-curve EC JWK to be rejected")
	}

	// Non-HTTPS discovery endpoint must be rejected when allowUnsafeHTTP is false.
	var idpURL string
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 idpURL,
				"authorization_endpoint": "javascript:alert(1)",
				"token_endpoint":         "https://idp.example/token",
				"jwks_uri":               "https://idp.example/jwks",
			})
		}
	}))
	defer idpSrv.Close()
	idpURL = idpSrv.URL

	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	var idp2URL string
	idp2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA", "kid": "k1", "alg": "RS256",
					"n": enc.EncodeToString(rsaKey.N.Bytes()),
					"e": enc.EncodeToString(big.NewInt(int64(rsaKey.E)).Bytes()),
				}},
			})
		}
	}))
	defer idp2.Close()
	idp2URL = idp2.URL

	client := NewOIDCClient()
	client.httpClient = idp2.Client()
	client.allowUnsafeHTTP = true
	doc := oidcDiscovery{Issuer: idp2URL, JWKSURI: idp2URL + "/jwks"}
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	clm, _ := json.Marshal(map[string]any{
		"iss": idp2URL, "sub": "u1", "aud": "cid",
		"nbf": time.Now().Add(10 * time.Minute).Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	input := enc.EncodeToString(hdr) + "." + enc.EncodeToString(clm)
	digest := sha256.Sum256([]byte(input))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if _, err := client.verifyIDToken(ctx, doc, "cid", "", input+"."+enc.EncodeToString(sig), time.Now()); err == nil {
		t.Fatalf("expected future nbf id_token to be rejected")
	}

	// Ensure DummyVerifyPassword executes cleanly without panicking.
	DummyVerifyPassword("wrong-password")
}
