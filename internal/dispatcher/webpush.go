package dispatcher

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/oatapp/neopush/internal/netguard"
)

// WebPushSubscription mirrors the browser PushSubscription JSON object.
type WebPushSubscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// WebPushProvider delivers RFC 8291 encrypted Web Push notifications with VAPID ES256 authentication.
type WebPushProvider struct {
	client               *http.Client
	allowUnsafeEndpoints bool
}

// NewWebPushProvider creates a WebPushProvider using client.
func NewWebPushProvider(client *http.Client) *WebPushProvider {
	return &WebPushProvider{client: client}
}

// Name returns "webpush".
func (w *WebPushProvider) Name() string { return "webpush" }

// Send encrypts the JSON notification using RFC 8291 (aes128gcm) and POSTs it with a VAPID JWT header.
func (w *WebPushProvider) Send(ctx context.Context, req Request) (Result, error) {
	if req.Creds.WebPush == nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: w.Name(), Code: "missing_config", Message: "webpush config missing"}
	}
	var sub WebPushSubscription
	if err := json.Unmarshal(req.WebPushSub, &sub); err != nil || sub.Endpoint == "" {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: w.Name(), Code: "invalid_subscription", Message: "invalid web_push_sub json", Err: err}
	}
	if !w.allowUnsafeEndpoints {
		if _, err := netguard.ValidateHTTPSURL(sub.Endpoint); err != nil {
			return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: w.Name(), Code: "blocked_endpoint", Message: err.Error(), Err: err}
		}
	}

	payloadMap := map[string]any{
		"msg_id":       req.MsgID,
		"task_id":      req.TaskID,
		"title":        req.Title,
		"body":         req.Body,
		"deep_link":    req.DeepLink,
		"image_url":    req.ImageURL,
		"collapse_key": req.CollapseKey,
		"extra":        req.Extra,
	}
	if req.Source != "" {
		payloadMap["source"] = req.Source
	}
	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: w.Name(), Code: "marshal_failed", Message: err.Error(), Err: err}
	}

	// RFC 8188 single-record aes128gcm with rs=4096 allows at most 4096 - 1 (delimiter) - 16 (GCM tag) = 4079 plaintext bytes.
	if len(payloadBytes) > maxRFC8291PlaintextLen {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: w.Name(), Code: "payload_too_large", Message: fmt.Sprintf("webpush payload %d exceeds %d bytes", len(payloadBytes), maxRFC8291PlaintextLen)}
	}

	encrypted, err := EncryptRFC8291(payloadBytes, sub.Keys.P256dh, sub.Keys.Auth)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindInvalidToken, Vendor: w.Name(), Code: "encrypt_failed", Message: err.Error(), Err: err}
	}

	vapidHeader, err := BuildVAPIDAuthHeader(sub.Endpoint, req.Creds.WebPush.Subject, req.Creds.WebPush.VAPIDPublicKey, req.Creds.WebPush.VAPIDPrivateKey, time.Now())
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: w.Name(), Code: "vapid_sign_failed", Message: err.Error(), Err: err}
	}

	ttl := req.TTLSec
	if ttl <= 0 {
		ttl = 86400
	}
	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(encrypted))
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindFatal, Vendor: w.Name(), Code: "build_req_failed", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/octet-stream")
	httpReq.Header.Set("Content-Encoding", "aes128gcm")
	httpReq.Header.Set("TTL", strconv.Itoa(ttl))
	httpReq.Header.Set("Authorization", vapidHeader)
	if req.CollapseKey != "" {
		httpReq.Header.Set("Topic", req.CollapseKey)
	}

	resp, err := w.client.Do(httpReq)
	if err != nil {
		return Result{}, &DispatchError{Kind: ErrKindRetryable, Vendor: w.Name(), Code: "network_error", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()
	bodyResp, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return Result{
			VendorMsgID: resp.Header.Get("Location"),
			LatencyMS:   int(time.Since(start).Milliseconds()),
		}, nil
	}
	return Result{}, classifyWebPushStatus(resp.StatusCode, string(bodyResp), parseRetryAfter(resp.Header.Get("Retry-After")))
}

func classifyWebPushStatus(status int, body string, retryAfter time.Duration) error {
	switch {
	case status == http.StatusGone || status == http.StatusNotFound:
		return &DispatchError{Kind: ErrKindInvalidToken, Vendor: "webpush", StatusCode: status, Code: "unsubscribed", Message: body}
	case status == http.StatusTooManyRequests || status >= 500:
		return &DispatchError{Kind: ErrKindRetryable, Vendor: "webpush", StatusCode: status, Code: "transient", Message: body, RetryAfter: retryAfter}
	default:
		return &DispatchError{Kind: ErrKindFatal, Vendor: "webpush", StatusCode: status, Code: "rejected", Message: body}
	}
}

const maxRFC8291PlaintextLen = 4096 - 1 - 16

// EncryptRFC8291 encrypts plaintext into the RFC 8291 / RFC 8188 aes128gcm content coding format.
func EncryptRFC8291(plaintext []byte, p256dhB64, authB64 string) ([]byte, error) {
	if len(plaintext) > maxRFC8291PlaintextLen {
		return nil, fmt.Errorf("webpush plaintext len %d exceeds single-record limit %d", len(plaintext), maxRFC8291PlaintextLen)
	}
	uaPubBytes, err := decodeBase64Flexible(p256dhB64)
	if err != nil {
		return nil, fmt.Errorf("decode p256dh: %w", err)
	}
	authSecret, err := decodeBase64Flexible(authB64)
	if err != nil || len(authSecret) != 16 {
		return nil, fmt.Errorf("invalid auth secret len %d", len(authSecret))
	}

	curve := ecdh.P256()
	uaPub, err := curve.NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, fmt.Errorf("parse ua public key: %w", err)
	}

	asPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral p256 key: %w", err)
	}
	asPubBytes := asPriv.PublicKey().Bytes()

	ecdhSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, fmt.Errorf("ecdh derive: %w", err)
	}

	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}

	// RFC 8291 §3.3: IKM = HKDF(salt=auth_secret, ikm=ecdh_secret, info="WebPush: info\x00" || ua_public || as_public, L=32)
	keyInfo := make([]byte, 0, 14+len(uaPubBytes)+len(asPubBytes))
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPubBytes...)
	keyInfo = append(keyInfo, asPubBytes...)

	ikm, err := hkdf.Key(sha256.New, ecdhSecret, authSecret, string(keyInfo), 32)
	if err != nil {
		return nil, fmt.Errorf("hkdf ikm: %w", err)
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, fmt.Errorf("hkdf cek: %w", err)
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, fmt.Errorf("hkdf nonce: %w", err)
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes gcm: %w", err)
	}

	// RFC 8188 single final record: plaintext || 0x02 delimiter.
	padded := make([]byte, len(plaintext)+1)
	copy(padded, plaintext)
	padded[len(plaintext)] = 0x02
	ciphertext := gcm.Seal(nil, nonce, padded, nil)

	// Content-Coding Header: salt(16) || rs(4, 4096) || idlen(1, 65) || keyid(65) || ciphertext.
	out := make([]byte, 0, 16+4+1+len(asPubBytes)+len(ciphertext))
	out = append(out, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], 4096)
	out = append(out, rs[:]...)
	out = append(out, byte(len(asPubBytes)))
	out = append(out, asPubBytes...)
	out = append(out, ciphertext...)
	return out, nil
}

// BuildVAPIDAuthHeader constructs the RFC 8292 "vapid t=<jwt>, k=<pubkey>" Authorization header.
func BuildVAPIDAuthHeader(endpoint, subject, pubKeyB64, privKeySpec string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid push endpoint %q", endpoint)
	}
	aud := u.Scheme + "://" + u.Host

	priv, err := parseP256PrivateKey(privKeySpec)
	if err != nil {
		return "", err
	}

	jwtToken, err := signES256JWT(
		map[string]any{"typ": "JWT", "alg": "ES256"},
		map[string]any{"aud": aud, "exp": now.Add(12 * time.Hour).Unix(), "sub": subject},
		priv,
	)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("vapid t=%s, k=%s", jwtToken, pubKeyB64), nil
}

func parseP256PrivateKey(spec string) (*ecdsa.PrivateKey, error) {
	if block, _ := pem.Decode([]byte(spec)); block != nil {
		if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if ecdsaKey, ok := k.(*ecdsa.PrivateKey); ok {
				return ecdsaKey, nil
			}
		}
		if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			return k, nil
		}
		return nil, fmt.Errorf("unsupported pem private key format")
	}
	raw, err := decodeBase64Flexible(spec)
	if err != nil {
		return nil, fmt.Errorf("decode raw p256 private key: %w", err)
	}
	ecdhKey, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse raw p256 private key: %w", err)
	}
	pubBytes := ecdhKey.PublicKey().Bytes()
	if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, fmt.Errorf("unexpected uncompressed p256 pubkey len %d", len(pubBytes))
	}
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(pubBytes[1:33]),
			Y:     new(big.Int).SetBytes(pubBytes[33:65]),
		},
		D: new(big.Int).SetBytes(raw),
	}, nil
}

func signES256JWT(header, claims map[string]any, priv *ecdsa.PrivateKey) (string, error) {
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
	hash := sha256.Sum256([]byte(input))

	r, s, err := ecdsa.Sign(rand.Reader, priv, hash[:])
	if err != nil {
		return "", err
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + enc.EncodeToString(sig[:]), nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.StdEncoding.DecodeString(s)
}
