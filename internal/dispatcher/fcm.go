package dispatcher

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultGoogleTokenURL = "https://oauth2.googleapis.com/token"

var validVendorIDRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)

type cachedOAuthToken struct {
	token     string
	expiresAt time.Time
}

// FCMProvider delivers Android push notifications via Firebase Cloud Messaging HTTP v1 API
// with automatic Google OAuth2 service-account token minting and refresh.
type FCMProvider struct {
	client              *http.Client
	allowCustomEndpoint bool
	mu                  sync.Mutex
	tokens              map[string]cachedOAuthToken
}

// NewFCMProvider creates an FCMProvider using client.
func NewFCMProvider(client *http.Client) *FCMProvider {
	return &FCMProvider{
		client: client,
		tokens: make(map[string]cachedOAuthToken),
	}
}

// Name returns "fcm".
func (f *FCMProvider) Name() string { return "fcm" }

type fcmServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func resolveFCMServiceAccount(cfg *FCMConfig) (projectID, clientEmail, privPEM, tokenURL string, hasOAuth bool, err error) {
	projectID = cfg.ProjectID
	clientEmail = cfg.ClientEmail
	privPEM = cfg.PrivateKeyPEM
	tokenURL = cfg.TokenURL

	if cfg.ServiceAccountJSON != "" {
		var sa fcmServiceAccount
		if err := json.Unmarshal([]byte(cfg.ServiceAccountJSON), &sa); err != nil {
			return "", "", "", "", false, fmt.Errorf("parse service_account_json: %w", err)
		}
		if projectID == "" {
			projectID = sa.ProjectID
		}
		if clientEmail == "" {
			clientEmail = sa.ClientEmail
		}
		if privPEM == "" {
			privPEM = sa.PrivateKey
		}
		if tokenURL == "" {
			tokenURL = sa.TokenURI
		}
	}
	hasOAuth = clientEmail != "" && privPEM != ""
	return projectID, clientEmail, privPEM, tokenURL, hasOAuth, nil
}

// Send posts a message to FCM HTTP v1 and classifies UNREGISTERED/transient/auth-refresh responses.
func (f *FCMProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.FCM
	if cfg == nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "missing_config", Message: "fcm config incomplete"}
	}
	projectID, clientEmail, privPEM, tokenURL, hasOAuth, err := resolveFCMServiceAccount(cfg)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "invalid_service_account", Message: err.Error(), Err: err}
	}
	if projectID == "" || (!hasOAuth && cfg.AccessToken == "") {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "missing_config", Message: "fcm config incomplete"}
	}
	if !validVendorIDRe.MatchString(projectID) {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "invalid_config", Message: "fcm project_id contains invalid characters"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: f.Name(), Code: "empty_token", Message: "fcm push_token is empty"}
	}

	endpoint := cfg.Endpoint
	if endpoint != "" && !f.allowCustomEndpoint {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "custom_endpoint_forbidden", Message: "custom vendor endpoint override is disabled"}
	}
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://fcm.googleapis.com/v1/projects/%s/messages:send", url.PathEscape(projectID))
	}

	accessToken := cfg.AccessToken
	cacheKey := projectID + ":" + clientEmail
	if hasOAuth {
		if tokenURL != "" && tokenURL != defaultGoogleTokenURL && !f.allowCustomEndpoint {
			return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "custom_endpoint_forbidden", Message: "custom fcm token_url override is disabled"}
		}
		if tokenURL == "" {
			tokenURL = defaultGoogleTokenURL
		}
		accessToken, err = f.getOrMintAccessToken(ctx, cacheKey, clientEmail, privPEM, tokenURL)
		if err != nil {
			return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: f.Name(), Code: "oauth_mint_failed", Message: err.Error(), Err: err}
		}
	}

	data := make(map[string]string, len(req.Extra)+4)
	for k, v := range req.Extra {
		data[k] = v
	}
	data["msg_id"] = strconv.FormatInt(req.MsgID, 10)
	data["task_id"] = strconv.FormatInt(req.TaskID, 10)
	if req.DeepLink != "" {
		data["deep_link"] = req.DeepLink
	}
	if req.Source != "" {
		data["source"] = req.Source
	}

	androidCfg := map[string]any{"priority": "HIGH"}
	if req.CollapseKey != "" {
		androidCfg["collapse_key"] = req.CollapseKey
	}
	if req.TTLSec > 0 {
		androidCfg["ttl"] = fmt.Sprintf("%ds", req.TTLSec)
	}

	payload := map[string]any{
		"message": map[string]any{
			"token": req.PushToken,
			"notification": map[string]string{
				"title": req.Title,
				"body":  req.Body,
				"image": req.ImageURL,
			},
			"data":    data,
			"android": androidCfg,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "marshal_failed", Message: err.Error(), Err: err}
	}

	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "build_req_failed", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := f.client.Do(httpReq)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: f.Name(), Code: "network_error", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var okResp struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(body, &okResp)
		return Result{
			VendorMsgID: okResp.Name,
			LatencyMS:   int(time.Since(start).Milliseconds()),
		}, nil
	}

	bodyStr := string(body)
	switch {
	case resp.StatusCode == http.StatusUnauthorized && hasOAuth:
		// Evict expired token and signal retry so the next attempt mints a fresh OAuth2 token.
		f.invalidateToken(cacheKey)
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "token_expired", Message: bodyStr}
	case resp.StatusCode == http.StatusNotFound || strings.Contains(bodyStr, "UNREGISTERED"):
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "UNREGISTERED", Message: bodyStr}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "transient", Message: bodyStr, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "rejected", Message: bodyStr}
	}
}

func (f *FCMProvider) invalidateToken(cacheKey string) {
	f.mu.Lock()
	delete(f.tokens, cacheKey)
	f.mu.Unlock()
}

func (f *FCMProvider) getOrMintAccessToken(ctx context.Context, cacheKey, clientEmail, privPEM, tokenURL string) (string, error) {
	now := time.Now()
	f.mu.Lock()
	if cached, ok := f.tokens[cacheKey]; ok && cached.expiresAt.After(now.Add(5*time.Minute)) {
		f.mu.Unlock()
		return cached.token, nil
	}
	f.mu.Unlock()

	priv, err := parseRSAPrivateKey(privPEM)
	if err != nil {
		return "", fmt.Errorf("parse fcm private key: %w", err)
	}
	assertion, err := signRS256JWT(
		map[string]any{"alg": "RS256", "typ": "JWT"},
		map[string]any{
			"iss":   clientEmail,
			"scope": "https://www.googleapis.com/auth/firebase.messaging",
			"aud":   tokenURL,
			"iat":   now.Unix(),
			"exp":   now.Add(time.Hour).Unix(),
		},
		priv,
	)
	if err != nil {
		return "", fmt.Errorf("sign fcm jwt assertion: %w", err)
	}

	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := f.client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("request google oauth token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("google oauth status %d: %s", resp.StatusCode, string(body))
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.AccessToken == "" {
		return "", fmt.Errorf("invalid google oauth response: %s", string(body))
	}
	ttl := time.Duration(tokResp.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}

	f.mu.Lock()
	if len(f.tokens) > 1000 {
		for k, v := range f.tokens {
			if !v.expiresAt.After(now) {
				delete(f.tokens, k)
			}
		}
	}
	f.tokens[cacheKey] = cachedOAuthToken{token: tokResp.AccessToken, expiresAt: now.Add(ttl)}
	f.mu.Unlock()
	return tokResp.AccessToken, nil
}

func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("invalid pem block")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := k.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
		return nil, fmt.Errorf("pkcs8 key is not rsa")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	return nil, fmt.Errorf("unsupported rsa private key format")
}

func signRS256JWT(header, claims map[string]any, priv *rsa.PrivateKey) (string, error) {
	hdrBytes, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	clmBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	input := enc.EncodeToString(hdrBytes) + "." + enc.EncodeToString(clmBytes)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return input + "." + enc.EncodeToString(sig), nil
}
