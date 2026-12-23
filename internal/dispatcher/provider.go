// Package dispatcher adapts third-party push vendor channels (Web Push, APNs, FCM, HMS, MiPush)
// behind a unified Provider interface with standardized error classification and retry/token cleanup hooks.
package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/oatapp/neopush/internal/netguard"
)

// ErrorKind classifies vendor push failures into retryable, invalid token, or fatal errors.
type ErrorKind int

const (
	// ErrKindRetryable indicates a transient failure (rate limit, 5xx, network timeout) suitable for backoff retry.
	ErrKindRetryable ErrorKind = iota + 1
	// ErrKindInvalidToken indicates the target device token/subscription is permanently invalid and should be deactivated.
	ErrKindInvalidToken
	// ErrKindFatal indicates a permanent configuration or payload error that should not be retried.
	ErrKindFatal
)

// DispatchError standardizes errors returned by all Provider implementations.
type DispatchError struct {
	Kind       ErrorKind
	Vendor     string
	StatusCode int
	Code       string
	Message    string
	Err        error
}

// Error formats the DispatchError for diagnostics.
func (e *DispatchError) Error() string {
	return fmt.Sprintf("dispatcher[%s]: kind=%d status=%d code=%s msg=%s", e.Vendor, e.Kind, e.StatusCode, e.Code, e.Message)
}

// Unwrap returns the underlying error if present.
func (e *DispatchError) Unwrap() error { return e.Err }

// IsRetryable reports whether err is a Retryable DispatchError.
func IsRetryable(err error) bool {
	de, ok := errors.AsType[*DispatchError](err)
	return ok && de.Kind == ErrKindRetryable
}

// IsInvalidToken reports whether err is an InvalidToken DispatchError.
func IsInvalidToken(err error) bool {
	de, ok := errors.AsType[*DispatchError](err)
	return ok && de.Kind == ErrKindInvalidToken
}

// IsFatal reports whether err is a Fatal DispatchError.
func IsFatal(err error) bool {
	de, ok := errors.AsType[*DispatchError](err)
	return ok && de.Kind == ErrKindFatal
}

// VendorCredentials holds decrypted per-app vendor credentials stored in apps.vendor_configs_enc.
type VendorCredentials struct {
	WebPush *WebPushConfig `json:"webpush,omitempty"`
	APNs    *APNsConfig    `json:"apns,omitempty"`
	FCM     *FCMConfig     `json:"fcm,omitempty"`
	HMS     *HMSConfig     `json:"hms,omitempty"`
	Xiaomi  *XiaomiConfig  `json:"xiaomi,omitempty"`
}

// WebPushConfig holds VAPID subject and ECDSA P-256 keys (base64url raw bytes or PEM).
type WebPushConfig struct {
	Subject         string `json:"subject"`
	VAPIDPublicKey  string `json:"vapid_public_key"`
	VAPIDPrivateKey string `json:"vapid_private_key"`
}

// APNsConfig holds Apple Push Notification service credentials (.p8 ECDSA key).
type APNsConfig struct {
	KeyID      string `json:"key_id"`
	TeamID     string `json:"team_id"`
	BundleID   string `json:"bundle_id"`
	PrivateKey string `json:"private_key_pem"`
	Sandbox    bool   `json:"sandbox"`
	Endpoint   string `json:"endpoint,omitempty"` // Optional override for testing.
}

// FCMConfig holds Firebase Cloud Messaging HTTP v1 configuration.
// Production deployments should supply ServiceAccountJSON (or ClientEmail + PrivateKeyPEM)
// so OAuth2 access tokens are minted and refreshed automatically.
type FCMConfig struct {
	ProjectID          string `json:"project_id"`
	AccessToken        string `json:"access_token,omitempty"`
	ServiceAccountJSON string `json:"service_account_json,omitempty"`
	ClientEmail        string `json:"client_email,omitempty"`
	PrivateKeyPEM      string `json:"private_key_pem,omitempty"`
	TokenURL           string `json:"token_url,omitempty"`
	Endpoint           string `json:"endpoint,omitempty"`
}

// HMSConfig holds Huawei Mobile Services Push Kit configuration.
// Production deployments should supply ClientID and ClientSecret for automatic OAuth2 token refresh.
type HMSConfig struct {
	AppID        string `json:"app_id"`
	AccessToken  string `json:"access_token,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
}

// XiaomiConfig holds Xiaomi MiPush configuration.
type XiaomiConfig struct {
	AppSecret   string `json:"app_secret"`
	PackageName string `json:"package_name"`
	Endpoint    string `json:"endpoint,omitempty"`
}

// Request carries all data needed to deliver an offline push notification via a vendor channel.
type Request struct {
	AppID       int64
	TaskID      int64
	MsgID       int64
	UserID      string
	DeviceID    string
	Vendor      string
	PushToken   string
	WebPushSub  json.RawMessage
	Title       string
	Body        string
	CollapseKey string
	DeepLink    string
	ImageURL    string
	TTLSec      int
	Extra       map[string]string
	Creds       VendorCredentials
}

// Result summarizes a successful vendor push call.
type Result struct {
	VendorMsgID string
	LatencyMS   int
	DryRun      bool
}

// Provider is implemented by every offline vendor adapter.
type Provider interface {
	Name() string
	Send(ctx context.Context, req Request) (Result, error)
}

// Hooks defines optional callbacks invoked on invalid token/device or retryable failures.
type Hooks struct {
	OnInvalidToken  func(ctx context.Context, appID int64, vendor, token string)
	OnInvalidDevice func(ctx context.Context, appID int64, deviceID, vendor string)
	OnRetryable     func(ctx context.Context, req Request, attempt int, delay time.Duration)
}

// Dispatcher routes offline push requests to registered vendor Providers with DryRun and retry support.
type Dispatcher struct {
	mu          sync.RWMutex
	providers   map[string]Provider
	dryRun      bool
	maxRetries  int
	baseBackoff time.Duration
	hooks       Hooks
}

// Options configures Dispatcher behavior, custom HTTP transport, and endpoint guardrails.
type Options struct {
	DryRun               bool
	AllowCustomEndpoints bool
	HTTPClient           *http.Client
	Hooks                Hooks
}

// NewDispatcher creates a Dispatcher pre-populated with Web Push, APNs, FCM, HMS, and Xiaomi providers
// using an SSRF-hardened HTTP client with custom vendor endpoint overrides disabled by default.
func NewDispatcher(dryRun bool, hooks Hooks) *Dispatcher {
	return NewDispatcherWithOptions(Options{
		DryRun: dryRun,
		Hooks:  hooks,
	})
}

// NewDispatcherWithOptions creates a Dispatcher using explicit Options.
func NewDispatcherWithOptions(opts Options) *Dispatcher {
	client := opts.HTTPClient
	if client == nil {
		client = netguard.NewSafeHTTPClient(10 * time.Second)
	}
	d := &Dispatcher{
		providers:   make(map[string]Provider),
		dryRun:      opts.DryRun,
		maxRetries:  3,
		baseBackoff: 100 * time.Millisecond,
		hooks:       opts.Hooks,
	}
	wp := NewWebPushProvider(client)
	wp.allowUnsafeEndpoints = opts.AllowCustomEndpoints
	apns := NewAPNsProvider(client)
	apns.allowCustomEndpoint = opts.AllowCustomEndpoints
	fcm := NewFCMProvider(client)
	fcm.allowCustomEndpoint = opts.AllowCustomEndpoints
	hms := NewHMSProvider(client)
	hms.allowCustomEndpoint = opts.AllowCustomEndpoints
	mi := NewXiaomiProvider(client)
	mi.allowCustomEndpoint = opts.AllowCustomEndpoints

	d.Register(wp)
	d.Register(apns)
	d.Register(fcm)
	d.Register(hms)
	d.Register(mi)
	return d
}

// Register adds or replaces a vendor Provider by its Name().
func (d *Dispatcher) Register(p Provider) {
	d.mu.Lock()
	d.providers[p.Name()] = p
	d.mu.Unlock()
}

// SupportedVendors reports whether vendor is registered.
func (d *Dispatcher) Supported(vendor string) bool {
	d.mu.RLock()
	_, ok := d.providers[vendor]
	d.mu.RUnlock()
	return ok
}

// Dispatch delivers req via its configured vendor Provider, handling DryRun, InvalidToken cleanup, and retry backoff.
func (d *Dispatcher) Dispatch(ctx context.Context, req Request) (Result, error) {
	if d.dryRun && !hasVendorCreds(req.Vendor, req.Creds) {
		return Result{VendorMsgID: fmt.Sprintf("dryrun-%s-%d", req.Vendor, req.MsgID), LatencyMS: 1, DryRun: true}, nil
	}

	d.mu.RLock()
	provider, ok := d.providers[req.Vendor]
	d.mu.RUnlock()
	if !ok {
		return Result{}, &DispatchError{
			Kind:    ErrKindFatal,
			Vendor:  req.Vendor,
			Code:    "unsupported_vendor",
			Message: fmt.Sprintf("vendor %q is not registered", req.Vendor),
		}
	}

	var lastErr error
	backoff := d.baseBackoff
	for attempt := 1; attempt <= d.maxRetries; attempt++ {
		res, err := provider.Send(ctx, req)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if IsInvalidToken(err) {
			if d.hooks.OnInvalidDevice != nil && req.DeviceID != "" {
				d.hooks.OnInvalidDevice(ctx, req.AppID, req.DeviceID, req.Vendor)
			}
			if d.hooks.OnInvalidToken != nil && req.PushToken != "" {
				d.hooks.OnInvalidToken(ctx, req.AppID, req.Vendor, req.PushToken)
			}
			return Result{}, err
		}
		if !IsRetryable(err) {
			return Result{}, err
		}
		if attempt < d.maxRetries {
			if d.hooks.OnRetryable != nil {
				d.hooks.OnRetryable(ctx, req, attempt, backoff)
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return Result{}, ctx.Err()
			case <-timer.C:
			}
			backoff *= 2
		}
	}
	return Result{}, lastErr
}

func hasVendorCreds(vendor string, c VendorCredentials) bool {
	switch vendor {
	case "webpush":
		return c.WebPush != nil && c.WebPush.VAPIDPrivateKey != ""
	case "apns":
		return c.APNs != nil && c.APNs.PrivateKey != ""
	case "fcm":
		return c.FCM != nil && (c.FCM.ProjectID != "" || c.FCM.ServiceAccountJSON != "")
	case "hms":
		return c.HMS != nil && c.HMS.AppID != "" && (c.HMS.AccessToken != "" || (c.HMS.ClientID != "" && c.HMS.ClientSecret != ""))
	case "xiaomi":
		return c.Xiaomi != nil && c.Xiaomi.AppSecret != ""
	default:
		return false
	}
}
