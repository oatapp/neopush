package dispatcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// FCMProvider delivers Android push notifications via Firebase Cloud Messaging HTTP v1 API.
type FCMProvider struct {
	client *http.Client
}

// NewFCMProvider creates an FCMProvider using client.
func NewFCMProvider(client *http.Client) *FCMProvider {
	return &FCMProvider{client: client}
}

// Name returns "fcm".
func (f *FCMProvider) Name() string { return "fcm" }

// Send posts a message to FCM HTTP v1 and classifies UNREGISTERED/transient responses.
func (f *FCMProvider) Send(ctx context.Context, req Request) (Result, error) {
	cfg := req.Creds.FCM
	if cfg == nil || cfg.ProjectID == "" || cfg.AccessToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), Code: "missing_config", Message: "fcm config incomplete"}
	}
	if req.PushToken == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: f.Name(), Code: "empty_token", Message: "fcm push_token is empty"}
	}

	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://fcm.googleapis.com/v1/projects/%s/messages:send", cfg.ProjectID)
	}

	data := make(map[string]string, len(req.Extra)+3)
	for k, v := range req.Extra {
		data[k] = v
	}
	data["msg_id"] = strconv.FormatInt(req.MsgID, 10)
	data["task_id"] = strconv.FormatInt(req.TaskID, 10)
	if req.DeepLink != "" {
		data["deep_link"] = req.DeepLink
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
	httpReq.Header.Set("Authorization", "Bearer "+cfg.AccessToken)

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
	case resp.StatusCode == http.StatusNotFound || strings.Contains(bodyStr, "UNREGISTERED"):
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "UNREGISTERED", Message: bodyStr}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "transient", Message: bodyStr}
	default:
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: f.Name(), StatusCode: resp.StatusCode, Code: "rejected", Message: bodyStr}
	}
}
