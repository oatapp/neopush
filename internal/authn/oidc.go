package authn

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/netguard"
)

// OIDCConfig holds OpenID Connect client settings (platform default or per-tenant).
type OIDCConfig struct {
	IssuerURL    string   `json:"issuer_url"`
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	RedirectURL  string   `json:"redirect_url"`
	Scopes       []string `json:"scopes,omitempty"`
}

// OIDCClaims represents verified identity claims extracted from an OIDC ID token.
type OIDCClaims struct {
	Issuer    string
	Subject   string
	Email     string
	Name      string
	Nonce     string
	ExpiresAt int64
}

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	fetchedAt             time.Time
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type cachedJWKS struct {
	keys      map[string]any // kid -> *rsa.PublicKey or *ecdsa.PublicKey
	fetchedAt time.Time
}

// OIDCClient performs OpenID Connect discovery, PKCE S256 authorization code exchange,
// and RS256/ES256 ID token verification using Go's standard library.
type OIDCClient struct {
	httpClient      *http.Client
	allowUnsafeHTTP bool
	mu              sync.RWMutex
	discoveryCache  map[string]oidcDiscovery
	jwksCache       map[string]cachedJWKS
	discoveryTTL    time.Duration
	jwksTTL         time.Duration
}

// NewOIDCClient creates an SSRF-hardened OIDCClient.
func NewOIDCClient() *OIDCClient {
	return &OIDCClient{
		httpClient:     netguard.NewSafeHTTPClient(10 * time.Second),
		discoveryCache: make(map[string]oidcDiscovery),
		jwksCache:      make(map[string]cachedJWKS),
		discoveryTTL:   30 * time.Minute,
		jwksTTL:        15 * time.Minute,
	}
}

// PKCEChallenge computes the RFC 7636 S256 code_challenge for codeVerifier.
func PKCEChallenge(codeVerifier string) string {
	sum := sha256.Sum256([]byte(codeVerifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthCodeURL builds the OIDC authorization redirect URL with PKCE S256, state, and nonce.
func (c *OIDCClient) AuthCodeURL(ctx context.Context, cfg OIDCConfig, state, nonce, codeVerifier string) (string, error) {
	doc, err := c.discover(ctx, cfg.IssuerURL)
	if err != nil {
		return "", err
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", fmt.Errorf("authn: parse authorization_endpoint: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURL)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", PKCEChallenge(codeVerifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ExchangeAndVerify exchanges code at the OIDC token endpoint and verifies the returned ID token.
func (c *OIDCClient) ExchangeAndVerify(ctx context.Context, cfg OIDCConfig, code, codeVerifier, expectedNonce string) (OIDCClaims, error) {
	doc, err := c.discover(ctx, cfg.IssuerURL)
	if err != nil {
		return OIDCClaims{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", cfg.RedirectURL)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return OIDCClaims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("authn: exchange oidc code: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OIDCClaims{}, fmt.Errorf("authn: oidc token endpoint status %d", resp.StatusCode)
	}
	var tokResp struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.IDToken == "" {
		return OIDCClaims{}, errors.New("authn: missing id_token in oidc response")
	}
	return c.verifyIDToken(ctx, doc, cfg.ClientID, expectedNonce, tokResp.IDToken, time.Now())
}

func (c *OIDCClient) discover(ctx context.Context, issuerURL string) (oidcDiscovery, error) {
	issuer := strings.TrimRight(issuerURL, "/")
	if !c.allowUnsafeHTTP {
		if _, err := netguard.ValidateHTTPSURL(issuer); err != nil {
			return oidcDiscovery{}, err
		}
	}
	now := time.Now()
	c.mu.RLock()
	if cached, ok := c.discoveryCache[issuer]; ok && now.Sub(cached.fetchedAt) < c.discoveryTTL {
		c.mu.RUnlock()
		return cached, nil
	}
	c.mu.RUnlock()

	wellKnown := issuer + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return oidcDiscovery{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return oidcDiscovery{}, fmt.Errorf("authn: fetch oidc discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("authn: oidc discovery status %d", resp.StatusCode)
	}
	var doc oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&doc); err != nil {
		return oidcDiscovery{}, fmt.Errorf("authn: decode oidc discovery: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return oidcDiscovery{}, errors.New("authn: incomplete oidc discovery document")
	}
	if !c.allowUnsafeHTTP {
		for name, endpoint := range map[string]string{
			"authorization_endpoint": doc.AuthorizationEndpoint,
			"token_endpoint":         doc.TokenEndpoint,
			"jwks_uri":               doc.JWKSURI,
		} {
			if _, err := netguard.ValidateHTTPSURL(endpoint); err != nil {
				return oidcDiscovery{}, fmt.Errorf("authn: invalid %s: %w", name, err)
			}
		}
	}
	if doc.Issuer == "" {
		doc.Issuer = issuer
	}
	doc.fetchedAt = now

	c.mu.Lock()
	if len(c.discoveryCache) >= 1000 {
		for k, v := range c.discoveryCache {
			if now.Sub(v.fetchedAt) >= c.discoveryTTL {
				delete(c.discoveryCache, k)
			}
		}
	}
	if len(c.discoveryCache) < 1000 {
		c.discoveryCache[issuer] = doc
	}
	c.mu.Unlock()
	return doc, nil
}

func (c *OIDCClient) getJWKSKey(ctx context.Context, jwksURI, kid string) (any, error) {
	if !c.allowUnsafeHTTP {
		if _, err := netguard.ValidateHTTPSURL(jwksURI); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	c.mu.RLock()
	cached, ok := c.jwksCache[jwksURI]
	c.mu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < c.jwksTTL {
		if k, found := cached.keys[kid]; found {
			return k, nil
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("authn: fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("authn: jwks status %d", resp.StatusCode)
	}
	var raw struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<18)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("authn: decode jwks: %w", err)
	}
	keys := make(map[string]any, len(raw.Keys))
	for _, k := range raw.Keys {
		pub, err := parseJWK(k)
		if err != nil {
			continue
		}
		keys[k.Kid] = pub
		if len(keys) == 1 && k.Kid == "" {
			keys[""] = pub
		}
	}
	c.mu.Lock()
	if len(c.jwksCache) >= 1000 {
		for k, v := range c.jwksCache {
			if now.Sub(v.fetchedAt) >= c.jwksTTL {
				delete(c.jwksCache, k)
			}
		}
	}
	if len(c.jwksCache) < 1000 {
		c.jwksCache[jwksURI] = cachedJWKS{keys: keys, fetchedAt: now}
	}
	c.mu.Unlock()

	if pub, found := keys[kid]; found {
		return pub, nil
	}
	return nil, fmt.Errorf("authn: jwk kid %q not found", kid)
}

func parseJWK(k jwkKey) (any, error) {
	enc := base64.RawURLEncoding
	switch k.Kty {
	case "RSA":
		nBytes, err := enc.DecodeString(k.N)
		if err != nil {
			return nil, err
		}
		eBytes, err := enc.DecodeString(k.E)
		if err != nil {
			return nil, err
		}
		if len(eBytes) == 0 || len(eBytes) > 4 {
			return nil, errors.New("invalid rsa exponent")
		}
		e := 0
		for _, b := range eBytes {
			e = (e << 8) | int(b)
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < 2048 || e < 3 || e%2 == 0 {
			return nil, errors.New("weak or invalid rsa jwk")
		}
		return &rsa.PublicKey{N: n, E: e}, nil
	case "EC":
		if k.Crv != "P-256" {
			return nil, fmt.Errorf("unsupported curve %q", k.Crv)
		}
		xBytes, err := enc.DecodeString(k.X)
		if err != nil {
			return nil, err
		}
		yBytes, err := enc.DecodeString(k.Y)
		if err != nil {
			return nil, err
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		if !elliptic.P256().IsOnCurve(x, y) {
			return nil, errors.New("ec jwk point not on P-256 curve")
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     x,
			Y:     y,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported kty %q", k.Kty)
	}
}

func (c *OIDCClient) verifyIDToken(ctx context.Context, doc oidcDiscovery, clientID, expectedNonce, rawToken string, now time.Time) (OIDCClaims, error) {
	if len(rawToken) == 0 || len(rawToken) > 16384 {
		return OIDCClaims{}, errors.New("authn: invalid id_token length")
	}
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return OIDCClaims{}, errors.New("authn: malformed id_token")
	}
	enc := base64.RawURLEncoding
	hdrBytes, err := enc.DecodeString(parts[0])
	if err != nil {
		return OIDCClaims{}, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return OIDCClaims{}, err
	}

	pub, err := c.getJWKSKey(ctx, doc.JWKSURI, hdr.Kid)
	if err != nil {
		return OIDCClaims{}, err
	}
	sigBytes, err := enc.DecodeString(parts[2])
	if err != nil {
		return OIDCClaims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))

	switch hdr.Alg {
	case "RS256":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return OIDCClaims{}, errors.New("authn: jwk type mismatch for RS256")
		}
		if err := rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, digest[:], sigBytes); err != nil {
			return OIDCClaims{}, fmt.Errorf("authn: invalid RS256 id_token signature: %w", err)
		}
	case "ES256":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || len(sigBytes) != 64 {
			return OIDCClaims{}, errors.New("authn: jwk type or signature mismatch for ES256")
		}
		r := new(big.Int).SetBytes(sigBytes[:32])
		s := new(big.Int).SetBytes(sigBytes[32:])
		if !ecdsa.Verify(ecPub, digest[:], r, s) {
			return OIDCClaims{}, errors.New("authn: invalid ES256 id_token signature")
		}
	default:
		return OIDCClaims{}, fmt.Errorf("authn: unsupported id_token alg %q", hdr.Alg)
	}

	payBytes, err := enc.DecodeString(parts[1])
	if err != nil {
		return OIDCClaims{}, err
	}
	var rawClaims struct {
		Iss   string `json:"iss"`
		Sub   string `json:"sub"`
		Aud   any    `json:"aud"`
		Exp   int64  `json:"exp"`
		Iat   int64  `json:"iat"`
		Nbf   int64  `json:"nbf"`
		Nonce string `json:"nonce"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(payBytes, &rawClaims); err != nil {
		return OIDCClaims{}, err
	}
	if strings.TrimRight(rawClaims.Iss, "/") != strings.TrimRight(doc.Issuer, "/") {
		return OIDCClaims{}, fmt.Errorf("authn: issuer mismatch %q", rawClaims.Iss)
	}
	if !audienceMatches(rawClaims.Aud, clientID) {
		return OIDCClaims{}, errors.New("authn: audience mismatch")
	}
	nowUnix := now.Unix()
	if rawClaims.Exp <= nowUnix {
		return OIDCClaims{}, errors.New("authn: id_token expired")
	}
	if rawClaims.Nbf > 0 && rawClaims.Nbf > nowUnix+60 {
		return OIDCClaims{}, errors.New("authn: id_token not yet valid")
	}
	if rawClaims.Iat > 0 && rawClaims.Iat > nowUnix+60 {
		return OIDCClaims{}, errors.New("authn: id_token issued in future")
	}
	if expectedNonce != "" && rawClaims.Nonce != expectedNonce {
		return OIDCClaims{}, errors.New("authn: nonce mismatch")
	}
	if rawClaims.Sub == "" {
		return OIDCClaims{}, errors.New("authn: empty subject")
	}
	return OIDCClaims{
		Issuer:    rawClaims.Iss,
		Subject:   rawClaims.Sub,
		Email:     rawClaims.Email,
		Name:      rawClaims.Name,
		Nonce:     rawClaims.Nonce,
		ExpiresAt: rawClaims.Exp,
	}, nil
}

func audienceMatches(aud any, want string) bool {
	switch v := aud.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}
