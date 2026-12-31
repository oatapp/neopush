package dispatcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cachedAPNsToken struct {
	token    string
	issuedAt time.Time
}

// APNsProvider delivers iOS push notifications over HTTP/2 using Apple .p8 ES256 provider JWTs.
type APNsProvider struct {
	client              *http.Client
	allowCustomEndpoint bool
	mu                  sync.Mutex
	tokens              map[string]cachedAPNsToken
}

// NewAPNsProvider creates an APNsProvider backed by client.
func NewAPNsProvider(client *http.Client) *APNsProvider {
	return &APNsProvider{
		client: client,
		tokens: make(map[string]cachedAPNsToken),
	}
}

// Name returns "apns".
func (a *APNsProvider) Name() string { return "apns" }

// Send delivers req to Apple APNs and maps APNs error reasons to standardized ErrorKind values.
func (a *APNsProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.APNs
	if cfg == nil || cfg.PrivateKey == "" || cfg.KeyID == "" || cfg.TeamID == "" || cfg.BundleID == "" {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: a.Name(), Code: "missing_config", Message: "apns config incomplete"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: a.Name(), Code: "empty_token", Message: "device push_token is empty"}
	}

	jwtToken, err := a.getOrMintJWT(cfg)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: a.Name(), Code: "jwt_sign_failed", Message: err.Error(), Err: err}
	}

	baseURL := cfg.Endpoint
	if baseURL != "" && !a.allowCustomEndpoint {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: a.Name(), Code: "custom_endpoint_forbidden", Message: "custom vendor endpoint override is disabled"}
	}
	if baseURL == "" {
		if cfg.Sandbox {
			baseURL = "https://api.sandbox.push.apple.com"
		} else {
			baseURL = "https://api.push.apple.com"
		}
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/3/device/" + url.PathEscape(req.PushToken)

	apsBody := map[string]any{
		"aps": map[string]any{
			"alert": map[string]string{
				"title": req.Title,
				"body":  req.Body,
			},
			"sound":           "default",
			"mutable-content": 1,
		},
		"msg_id":    req.MsgID,
		"task_id":   req.TaskID,
		"deep_link": req.DeepLink,
		"extra":     req.Extra,
	}
	if req.Source != "" {
		apsBody["source"] = req.Source
	}
	rawBody, err := json.Marshal(apsBody)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: a.Name(), Code: "marshal_failed", Message: err.Error(), Err: err}
	}

	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: a.Name(), Code: "build_req_failed", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("Authorization", "bearer "+jwtToken)
	httpReq.Header.Set("apns-topic", cfg.BundleID)
	httpReq.Header.Set("apns-push-type", "alert")
	httpReq.Header.Set("apns-priority", "10")
	if req.CollapseKey != "" {
		httpReq.Header.Set("apns-collapse-id", req.CollapseKey)
	}
	if req.TTLSec > 0 {
		httpReq.Header.Set("apns-expiration", strconv.FormatInt(time.Now().Add(time.Duration(req.TTLSec)*time.Second).Unix(), 10))
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: a.Name(), Code: "network_error", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusOK {
		return Result{
			VendorMsgID: resp.Header.Get("apns-id"),
			LatencyMS:   int(time.Since(start).Milliseconds()),
		}, nil
	}

	var apnsErr struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(respBytes, &apnsErr)
	return Result{}, classifyAPNsError(resp.StatusCode, apnsErr.Reason, string(respBytes), parseRetryAfter(resp.Header.Get("Retry-After")))
}

func (a *APNsProvider) getOrMintJWT(cfg *APNsConfig) (string, error) {
	cacheKey := cfg.TeamID + ":" + cfg.KeyID
	now := time.Now()

	a.mu.Lock()
	if cached, ok := a.tokens[cacheKey]; ok && now.Sub(cached.issuedAt) < 45*time.Minute {
		a.mu.Unlock()
		return cached.token, nil
	}
	a.mu.Unlock()

	priv, err := parseP256PrivateKey(cfg.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("parse apns p8 key: %w", err)
	}
	tok, err := signES256JWT(
		map[string]any{"alg": "ES256", "kid": cfg.KeyID},
		map[string]any{"iss": cfg.TeamID, "iat": now.Unix()},
		priv,
	)
	if err != nil {
		return "", err
	}

	a.mu.Lock()
	if len(a.tokens) > 1000 {
		for k, v := range a.tokens {
			if now.Sub(v.issuedAt) >= 45*time.Minute {
				delete(a.tokens, k)
			}
		}
	}
	a.tokens[cacheKey] = cachedAPNsToken{token: tok, issuedAt: now}
	a.mu.Unlock()
	return tok, nil
}

func classifyAPNsError(status int, reason, raw string, retryAfter time.Duration) error {
	switch {
	case status == http.StatusGone || reason == "Unregistered" || reason == "BadDeviceToken" || reason == "DeviceTokenNotForTopic":
		return &DispatchError{Kind: ErrKindInvalidToken, Vendor: "apns", StatusCode: status, Code: reason, Message: raw}
	case status == http.StatusTooManyRequests || status >= 500:
		return &DispatchError{Kind: ErrKindRetryable, Vendor: "apns", StatusCode: status, Code: reason, Message: raw, RetryAfter: retryAfter}
	default:
		return &DispatchError{Kind: ErrKindFatal, Vendor: "apns", StatusCode: status, Code: reason, Message: raw}
	}
}
