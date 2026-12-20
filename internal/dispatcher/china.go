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
	"time"
)

// HMSProvider delivers Android notifications via Huawei Mobile Services Push Kit v1.
type HMSProvider struct {
	client *http.Client
}

// NewHMSProvider creates an HMSProvider backed by client.
func NewHMSProvider(client *http.Client) *HMSProvider {
	return &HMSProvider{client: client}
}

// Name returns "hms".
func (h *HMSProvider) Name() string { return "hms" }

// Send delivers req to Huawei HMS Push Kit and classifies token/transient errors.
func (h *HMSProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.HMS
	if cfg == nil || cfg.AppID == "" || cfg.AccessToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), Code: "missing_config", Message: "hms config incomplete"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: h.Name(), Code: "empty_token", Message: "hms push_token is empty"}
	}

	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://push-api.cloud.huawei.com/v1/%s/messages:send", cfg.AppID)
	}

	payload := map[string]any{
		"message": map[string]any{
			"token": []string{req.PushToken},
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
	httpReq.Header.Set("Authorization", "Bearer "+cfg.AccessToken)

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
	_ = json.Unmarshal(body, &hmsResp)

	if resp.StatusCode == http.StatusOK && (hmsResp.Code == "80000000" || hmsResp.Code == "") {
		return Result{VendorMsgID: hmsResp.RequestID, LatencyMS: int(time.Since(start).Milliseconds())}, nil
	}
	switch {
	case hmsResp.Code == "80300007": // All tokens invalid.
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: hmsResp.Msg}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || hmsResp.Code == "80100000":
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: hmsResp.Msg}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: h.Name(), StatusCode: resp.StatusCode, Code: hmsResp.Code, Message: string(body)}
	}
}

// XiaomiProvider delivers Android notifications via Xiaomi MiPush v3 API.
type XiaomiProvider struct {
	client *http.Client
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
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: x.Name(), StatusCode: resp.StatusCode, Code: strconv.Itoa(miResp.Code), Message: miResp.Reason}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: x.Name(), StatusCode: resp.StatusCode, Code: strconv.Itoa(miResp.Code), Message: string(body)}
	}
}
