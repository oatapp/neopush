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

const defaultHMSTokenURL = "https://oauth-login.cloud.huawei.com/oauth2/v3/token"

// HMSProvider delivers Android notifications via Huawei Mobile Services Push Kit v1
// with automatic OAuth2 client_credentials token minting and refresh.
type HMSProvider struct {
	client              *http.Client
	allowCustomEndpoint bool
	mu                  sync.Mutex
	tokens              map[string]cachedOAuthToken
}

// NewHMSProvider creates an HMSProvider backed by client.
func NewHMSProvider(client *http.Client) *HMSProvider {
	return &HMSProvider{
		client: client,
		tokens: make(map[string]cachedOAuthToken),
	}
}

// Name returns "hms".
func (h *HMSProvider) Name() string { return "hms" }

// Send delivers req to Huawei HMS Push Kit and classifies token/transient/auth-refresh errors.
func (h *HMSProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.HMS
	hasOAuth := cfg != nil && cfg.ClientID != "" && cfg.ClientSecret != ""
	if cfg == nil || cfg.AppID == "" || (!hasOAuth && cfg.AccessToken == "") {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "missing_config", Message: "hms config incomplete"}
	}
	if !validVendorIDRe.MatchString(cfg.AppID) {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "invalid_config", Message: "hms app_id contains invalid characters"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: h.Name(), Code: "empty_token", Message: "hms push_token is empty"}
	}

	endpoint := cfg.Endpoint
	if endpoint != "" && !h.allowCustomEndpoint {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "custom_endpoint_forbidden", Message: "custom vendor endpoint override is disabled"}
	}
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://push-api.cloud.huawei.com/v1/%s/messages:send", url.PathEscape(cfg.AppID))
	}

	accessToken := cfg.AccessToken
	cacheKey := cfg.AppID + ":" + cfg.ClientID
	if hasOAuth {
		tokenURL := cfg.TokenURL
		if tokenURL != "" && tokenURL != defaultHMSTokenURL && !h.allowCustomEndpoint {
			return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "custom_endpoint_forbidden", Message: "custom hms token_url override is disabled"}
		}
		if tokenURL == "" {
			tokenURL = defaultHMSTokenURL
		}
		var err error
		accessToken, err = h.getOrMintAccessToken(ctx, cacheKey, cfg.ClientID, cfg.ClientSecret, tokenURL)
		if err != nil {
			return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: h.Name(), Code: "oauth_mint_failed", Message: err.Error(), Err: err}
		}
	}

	dataMap := make(map[string]string, len(req.Extra)+4)
	for k, v := range req.Extra {
		dataMap[k] = v
	}
	dataMap["msg_id"] = strconv.FormatInt(req.MsgID, 10)
	dataMap["task_id"] = strconv.FormatInt(req.TaskID, 10)
	if req.DeepLink != "" {
		dataMap["deep_link"] = req.DeepLink
	}
	if req.Source != "" {
		dataMap["source"] = req.Source
	}
	dataJSON, _ := json.Marshal(dataMap)

	payload := map[string]any{
		"message": map[string]any{
			"token": []string{req.PushToken},
			"data":  string(dataJSON),
			"notification": map[string]string{
				"title": req.Title,
				"body":  req.Body,
			},
			"android": map[string]any{
				"collapse_key": -1,
				"ttl":          fmt.Sprintf("%ds", max(60, req.TTLSec)),
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "marshal_failed", Message: err.Error(), Err: err}
	}

	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "build_req_failed", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := h.client.Do(httpReq)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: h.Name(), Code: "network_error", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var hmsResp struct {
		Code      string `json:"code"`
		Msg       string `json:"msg"`
		RequestID string `json:"requestId"`
	}
	unmarshalErr := json.Unmarshal(body, &hmsResp)

	if resp.StatusCode == http.StatusOK && unmarshalErr == nil && hmsResp.Code == "80000000" {
		return Result{VendorMsgID: hmsResp.RequestID, LatencyMS: int(time.Since(start).Milliseconds())}, nil
	}
	switch {
	case (resp.StatusCode == http.StatusUnauthorized || hmsResp.Code == "80200001" || hmsResp.Code == "80200003") && hasOAuth:
		h.invalidateToken(cacheKey)
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: hmsResp.Msg}
	case hmsResp.Code == "80300007": // All tokens invalid.
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: hmsResp.Msg}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || hmsResp.Code == "80100000":
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: hmsResp.Msg, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: string(body)}
	}
}

func (h *HMSProvider) invalidateToken(cacheKey string) {
	h.mu.Lock()
	delete(h.tokens, cacheKey)
	h.mu.Unlock()
}

func (h *HMSProvider) getOrMintAccessToken(ctx context.Context, cacheKey, clientID, clientSecret, tokenURL string) (string, error) {
	now := time.Now()
	h.mu.Lock()
	if cached, ok := h.tokens[cacheKey]; ok && cached.expiresAt.After(now.Add(5*time.Minute)) {
		h.mu.Unlock()
		return cached.token, nil
	}
	h.mu.Unlock()

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := h.client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("request hms oauth token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("hms oauth status %d: %s", resp.StatusCode, string(body))
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || tokResp.AccessToken == "" {
		return "", fmt.Errorf("invalid hms oauth response: %s", string(body))
	}
	ttl := time.Duration(tokResp.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}

	h.mu.Lock()
	if len(h.tokens) > 1000 {
		for k, v := range h.tokens {
			if !v.expiresAt.After(now) {
				delete(h.tokens, k)
			}
		}
	}
	h.tokens[cacheKey] = cachedOAuthToken{token: tokResp.AccessToken, expiresAt: now.Add(ttl)}
	h.mu.Unlock()
	return tokResp.AccessToken, nil
}

// XiaomiProvider delivers Android notifications via Xiaomi MiPush v3 API.
type XiaomiProvider struct {
	client              *http.Client
	allowCustomEndpoint bool
}

// NewXiaomiProvider creates a XiaomiProvider backed by client.
func NewXiaomiProvider(client *http.Client) *XiaomiProvider {
	return &XiaomiProvider{client: client}
}

// Name returns "xiaomi".
func (x *XiaomiProvider) Name() string { return "xiaomi" }

// Send posts a form-encoded MiPush notification and maps MiPush result codes.
func (x *XiaomiProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.Xiaomi
	if cfg == nil || cfg.AppSecret == "" || cfg.PackageName == "" {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: x.Name(), Code: "missing_config", Message: "xiaomi config incomplete"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: x.Name(), Code: "empty_token", Message: "xiaomi regid is empty"}
	}

	endpoint := cfg.Endpoint
	if endpoint != "" && !x.allowCustomEndpoint {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: x.Name(), Code: "custom_endpoint_forbidden", Message: "custom vendor endpoint override is disabled"}
	}
	if endpoint == "" {
		endpoint = "https://api.xmpush.xiaomi.com/v3/message/regid"
	}

	form := url.Values{}
	form.Set("registration_id", req.PushToken)
	form.Set("restricted_package_name", cfg.PackageName)
	form.Set("title", req.Title)
	form.Set("description", req.Body)
	form.Set("pass_through", "0")
	form.Set("notify_type", "-1")
	form.Set("extra.msg_id", strconv.FormatInt(req.MsgID, 10))
	if req.Source != "" {
		form.Set("extra.source", req.Source)
	}
	if req.TTLSec > 0 {
		form.Set("time_to_live", strconv.Itoa(req.TTLSec*1000))
	}

	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: x.Name(), Code: "build_req_failed", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Authorization", "key="+cfg.AppSecret)

	resp, err := x.client.Do(httpReq)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: x.Name(), Code: "network_error", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var miResp struct {
		Code        int    `json:"code"`
		Reason      string `json:"reason"`
		Description string `json:"description"`
		Data        struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &miResp)

	if resp.StatusCode == http.StatusOK && miResp.Code == 0 {
		return Result{VendorMsgID: miResp.Data.ID, LatencyMS: int(time.Since(start).Milliseconds())}, nil
	}
	switch {
	case miResp.Code == 20301: // Invalid target regid.
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: x.Name(), StatusCode: resp.StatusCode, Code: strconv.Itoa(miResp.Code), Message: miResp.Reason}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: x.Name(), StatusCode: resp.StatusCode, Code: strconv.Itoa(miResp.Code), Message: miResp.Reason, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: x.Name(), StatusCode: resp.StatusCode, Code: strconv.Itoa(miResp.Code), Message: string(body)}
	}
}
