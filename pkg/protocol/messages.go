package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"google.golang.org/protobuf/encoding/protowire"
)

// flexInt64 marshals 64-bit Snowflake IDs as JSON strings (preventing IEEE-754 precision loss
// in JavaScript/TypeScript clients where Number.MAX_SAFE_INTEGER is 2^53-1) and accepts either
// JSON strings or JSON integers when unmarshaling.
type flexInt64 int64

func (f flexInt64) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatInt(int64(f), 10))
}

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("protocol: parse int64 string %q: %w", s, err)
		}
		*f = flexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*f = flexInt64(v)
	return nil
}

// AuthReq is sent by clients to authenticate a newly established connection.
type AuthReq struct {
	AppID          int64             `json:"app_id"`
	Token          string            `json:"token"`
	DeviceID       string            `json:"device_id"`
	Platform       string            `json:"platform"`
	LastInboxSeq   int64             `json:"last_inbox_seq"`
	Locale         string            `json:"locale,omitempty"`
	Timezone       string            `json:"timezone,omitempty"`
	AppVersion     string            `json:"app_version,omitempty"`
	OSName         string            `json:"os_name,omitempty"`
	OSVersion      string            `json:"os_version,omitempty"`
	BrowserName    string            `json:"browser_name,omitempty"`
	BrowserVersion string            `json:"browser_version,omitempty"`
	DeviceModel    string            `json:"device_model,omitempty"`
	SDKVersion     string            `json:"sdk_version,omitempty"`
	UserAgent      string            `json:"user_agent,omitempty"`
	EnvMeta        map[string]string `json:"env_meta,omitempty"`
	Vendor         string            `json:"vendor,omitempty"`
	PushToken      string            `json:"push_token,omitempty"`
	WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
}

func normalizeRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

// MarshalJSON encodes AppID as a JSON string to preserve 64-bit precision in JS clients.
func (a AuthReq) MarshalJSON() ([]byte, error) {
	type wire struct {
		AppID          flexInt64         `json:"app_id"`
		Token          string            `json:"token"`
		DeviceID       string            `json:"device_id"`
		Platform       string            `json:"platform"`
		LastInboxSeq   int64             `json:"last_inbox_seq"`
		Locale         string            `json:"locale,omitempty"`
		Timezone       string            `json:"timezone,omitempty"`
		AppVersion     string            `json:"app_version,omitempty"`
		OSName         string            `json:"os_name,omitempty"`
		OSVersion      string            `json:"os_version,omitempty"`
		BrowserName    string            `json:"browser_name,omitempty"`
		BrowserVersion string            `json:"browser_version,omitempty"`
		DeviceModel    string            `json:"device_model,omitempty"`
		SDKVersion     string            `json:"sdk_version,omitempty"`
		UserAgent      string            `json:"user_agent,omitempty"`
		EnvMeta        map[string]string `json:"env_meta,omitempty"`
		Vendor         string            `json:"vendor,omitempty"`
		PushToken      string            `json:"push_token,omitempty"`
		WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
	}
	return json.Marshal(wire{
		AppID:          flexInt64(a.AppID),
		Token:          a.Token,
		DeviceID:       a.DeviceID,
		Platform:       a.Platform,
		LastInboxSeq:   a.LastInboxSeq,
		Locale:         a.Locale,
		Timezone:       a.Timezone,
		AppVersion:     a.AppVersion,
		OSName:         a.OSName,
		OSVersion:      a.OSVersion,
		BrowserName:    a.BrowserName,
		BrowserVersion: a.BrowserVersion,
		DeviceModel:    a.DeviceModel,
		SDKVersion:     a.SDKVersion,
		UserAgent:      a.UserAgent,
		EnvMeta:        a.EnvMeta,
		Vendor:         a.Vendor,
		PushToken:      a.PushToken,
		WebPushSub:     normalizeRawJSON(a.WebPushSub),
	})
}

// UnmarshalJSON decodes AppID from either a JSON string or integer.
func (a *AuthReq) UnmarshalJSON(data []byte) error {
	type wire struct {
		AppID          flexInt64         `json:"app_id"`
		Token          string            `json:"token"`
		DeviceID       string            `json:"device_id"`
		Platform       string            `json:"platform"`
		LastInboxSeq   int64             `json:"last_inbox_seq"`
		Locale         string            `json:"locale,omitempty"`
		Timezone       string            `json:"timezone,omitempty"`
		AppVersion     string            `json:"app_version,omitempty"`
		OSName         string            `json:"os_name,omitempty"`
		OSVersion      string            `json:"os_version,omitempty"`
		BrowserName    string            `json:"browser_name,omitempty"`
		BrowserVersion string            `json:"browser_version,omitempty"`
		DeviceModel    string            `json:"device_model,omitempty"`
		SDKVersion     string            `json:"sdk_version,omitempty"`
		UserAgent      string            `json:"user_agent,omitempty"`
		EnvMeta        map[string]string `json:"env_meta,omitempty"`
		Vendor         string            `json:"vendor,omitempty"`
		PushToken      string            `json:"push_token,omitempty"`
		WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	a.AppID = int64(w.AppID)
	a.Token = w.Token
	a.DeviceID = w.DeviceID
	a.Platform = w.Platform
	a.LastInboxSeq = w.LastInboxSeq
	a.Locale = w.Locale
	a.Timezone = w.Timezone
	a.AppVersion = w.AppVersion
	a.OSName = w.OSName
	a.OSVersion = w.OSVersion
	a.BrowserName = w.BrowserName
	a.BrowserVersion = w.BrowserVersion
	a.DeviceModel = w.DeviceModel
	a.SDKVersion = w.SDKVersion
	a.UserAgent = w.UserAgent
	a.EnvMeta = w.EnvMeta
	a.Vendor = w.Vendor
	a.PushToken = w.PushToken
	a.WebPushSub = normalizeRawJSON(w.WebPushSub)
	return nil
}

// AuthResp is returned by the gateway after verifying AuthReq.
type AuthResp struct {
	OK             bool   `json:"ok"`
	ConnID         string `json:"conn_id,omitempty"`
	LatestInboxSeq int64  `json:"latest_inbox_seq"`
	HeartbeatSec   int32  `json:"heartbeat_sec"`
	Error          string `json:"error,omitempty"`
	VAPIDPublicKey string `json:"vapid_public_key,omitempty"`
}

// DeviceUpdateReq updates offline push channel, environment metadata, or DND over an authenticated session.
type DeviceUpdateReq struct {
	Platform       string            `json:"platform,omitempty"`
	Vendor         string            `json:"vendor,omitempty"`
	PushToken      string            `json:"push_token,omitempty"`
	WebPushSub     json.RawMessage   `json:"web_push_sub,omitempty"`
	Locale         string            `json:"locale,omitempty"`
	Timezone       string            `json:"timezone,omitempty"`
	AppVersion     string            `json:"app_version,omitempty"`
	OSName         string            `json:"os_name,omitempty"`
	OSVersion      string            `json:"os_version,omitempty"`
	BrowserName    string            `json:"browser_name,omitempty"`
	BrowserVersion string            `json:"browser_version,omitempty"`
	DeviceModel    string            `json:"device_model,omitempty"`
	SDKVersion     string            `json:"sdk_version,omitempty"`
	UserAgent      string            `json:"user_agent,omitempty"`
	EnvMeta        map[string]string `json:"env_meta,omitempty"`
	DNDStartMin    *int16            `json:"dnd_start_min,omitempty"`
	DNDEndMin      *int16            `json:"dnd_end_min,omitempty"`
	ClearPushToken bool              `json:"clear_push_token,omitempty"`
	ClearDND       bool              `json:"clear_dnd,omitempty"`
}

// DeviceUpdateResp acknowledges a DeviceUpdateReq.
type DeviceUpdateResp struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// PushMessage carries a notification payload from server to client.
type PushMessage struct {
	MsgID       int64             `json:"msg_id"`
	TaskID      int64             `json:"task_id"`
	InboxSeq    int64             `json:"inbox_seq"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	CollapseKey string            `json:"collapse_key,omitempty"`
	DeepLink    string            `json:"deep_link,omitempty"`
	ImageURL    string            `json:"image_url,omitempty"`
	Extra       map[string]string `json:"extra,omitempty"`
	CreatedAtMS int64             `json:"created_at_ms"`
	ExpireAtMS  int64             `json:"expire_at_ms"`
	Source      string            `json:"source,omitempty"`
}

// MarshalJSON encodes MsgID and TaskID as JSON strings to preserve 64-bit precision in JS clients.
func (m PushMessage) MarshalJSON() ([]byte, error) {
	type wire struct {
		MsgID       flexInt64         `json:"msg_id"`
		TaskID      flexInt64         `json:"task_id"`
		InboxSeq    int64             `json:"inbox_seq"`
		Title       string            `json:"title"`
		Body        string            `json:"body"`
		CollapseKey string            `json:"collapse_key,omitempty"`
		DeepLink    string            `json:"deep_link,omitempty"`
		ImageURL    string            `json:"image_url,omitempty"`
		Extra       map[string]string `json:"extra,omitempty"`
		CreatedAtMS int64             `json:"created_at_ms"`
		ExpireAtMS  int64             `json:"expire_at_ms"`
		Source      string            `json:"source,omitempty"`
	}
	return json.Marshal(wire{
		MsgID:       flexInt64(m.MsgID),
		TaskID:      flexInt64(m.TaskID),
		InboxSeq:    m.InboxSeq,
		Title:       m.Title,
		Body:        m.Body,
		CollapseKey: m.CollapseKey,
		DeepLink:    m.DeepLink,
		ImageURL:    m.ImageURL,
		Extra:       m.Extra,
		CreatedAtMS: m.CreatedAtMS,
		ExpireAtMS:  m.ExpireAtMS,
		Source:      m.Source,
	})
}

// UnmarshalJSON decodes MsgID and TaskID from either JSON strings or integers.
func (m *PushMessage) UnmarshalJSON(data []byte) error {
	type wire struct {
		MsgID       flexInt64         `json:"msg_id"`
		TaskID      flexInt64         `json:"task_id"`
		InboxSeq    int64             `json:"inbox_seq"`
		Title       string            `json:"title"`
		Body        string            `json:"body"`
		CollapseKey string            `json:"collapse_key,omitempty"`
		DeepLink    string            `json:"deep_link,omitempty"`
		ImageURL    string            `json:"image_url,omitempty"`
		Extra       map[string]string `json:"extra,omitempty"`
		CreatedAtMS int64             `json:"created_at_ms"`
		ExpireAtMS  int64             `json:"expire_at_ms"`
		Source      string            `json:"source,omitempty"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	m.MsgID = int64(w.MsgID)
	m.TaskID = int64(w.TaskID)
	m.InboxSeq = w.InboxSeq
	m.Title = w.Title
	m.Body = w.Body
	m.CollapseKey = w.CollapseKey
	m.DeepLink = w.DeepLink
	m.ImageURL = w.ImageURL
	m.Extra = w.Extra
	m.CreatedAtMS = w.CreatedAtMS
	m.ExpireAtMS = w.ExpireAtMS
	m.Source = w.Source
	return nil
}

// PushAck batches acknowledgements for delivered messages and advances the device ACK cursor.
type PushAck struct {
	MsgIDs      []int64 `json:"msg_ids"`
	MaxInboxSeq int64   `json:"max_inbox_seq"`
}

// MarshalJSON encodes MsgIDs as JSON strings to preserve 64-bit precision in JS clients.
func (a PushAck) MarshalJSON() ([]byte, error) {
	type wire struct {
		MsgIDs      []flexInt64 `json:"msg_ids"`
		MaxInboxSeq int64       `json:"max_inbox_seq"`
	}
	ids := make([]flexInt64, len(a.MsgIDs))
	for i, id := range a.MsgIDs {
		ids[i] = flexInt64(id)
	}
	return json.Marshal(wire{MsgIDs: ids, MaxInboxSeq: a.MaxInboxSeq})
}

// UnmarshalJSON decodes MsgIDs from either JSON strings or integers.
func (a *PushAck) UnmarshalJSON(data []byte) error {
	type wire struct {
		MsgIDs      []flexInt64 `json:"msg_ids"`
		MaxInboxSeq int64       `json:"max_inbox_seq"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	a.MaxInboxSeq = w.MaxInboxSeq
	if w.MsgIDs != nil {
		a.MsgIDs = make([]int64, len(w.MsgIDs))
		for i, id := range w.MsgIDs {
			a.MsgIDs[i] = int64(id)
		}
	}
	return nil
}

// SyncReq asks the server for missed QoS 1 messages after LastInboxSeq.
type SyncReq struct {
	LastInboxSeq int64 `json:"last_inbox_seq"`
	Limit        int32 `json:"limit"`
}

// SyncResp returns a page of missed QoS 1 messages.
type SyncResp struct {
	Messages       []PushMessage `json:"messages"`
	HasMore        bool          `json:"has_more"`
	LatestInboxSeq int64         `json:"latest_inbox_seq"`
}

// SubReq subscribes or unsubscribes the authenticated user to/from topics.
type SubReq struct {
	Action string   `json:"action"` // subscribe | unsubscribe
	Topics []string `json:"topics"`
}

// SubResp confirms a topic subscription operation.
type SubResp struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// ReconnectNotice tells a client to gracefully reconnect with jitter.
type ReconnectNotice struct {
	Reason     string `json:"reason"`
	DelayMS    int32  `json:"delay_ms"`
	TargetAddr string `json:"target_addr,omitempty"`
}

// KickNotice notifies a client before forcefully closing the connection.
type KickNotice struct {
	Reason string `json:"reason"`
}

// RevokeNotice instructs a client to retract a previously delivered notification.
type RevokeNotice struct {
	MsgID  int64  `json:"msg_id"`
	Reason string `json:"reason,omitempty"`
}

// MarshalJSON encodes MsgID as a JSON string to preserve 64-bit precision in JS clients.
func (r RevokeNotice) MarshalJSON() ([]byte, error) {
	type wire struct {
		MsgID  flexInt64 `json:"msg_id"`
		Reason string    `json:"reason,omitempty"`
	}
	return json.Marshal(wire{MsgID: flexInt64(r.MsgID), Reason: r.Reason})
}

// UnmarshalJSON decodes MsgID from either a JSON string or integer.
func (r *RevokeNotice) UnmarshalJSON(data []byte) error {
	type wire struct {
		MsgID  flexInt64 `json:"msg_id"`
		Reason string    `json:"reason,omitempty"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.MsgID = int64(w.MsgID)
	r.Reason = w.Reason
	return nil
}

// ReceiptReport reports displayed or clicked client funnel events.
type ReceiptReport struct {
	MsgID       int64  `json:"msg_id"`
	TaskID      int64  `json:"task_id"`
	EventType   string `json:"event_type"` // displayed | clicked
	TimestampMS int64  `json:"timestamp_ms"`
}

// MarshalJSON encodes MsgID and TaskID as JSON strings to preserve 64-bit precision in JS clients.
func (r ReceiptReport) MarshalJSON() ([]byte, error) {
	type wire struct {
		MsgID       flexInt64 `json:"msg_id"`
		TaskID      flexInt64 `json:"task_id"`
		EventType   string    `json:"event_type"`
		TimestampMS int64     `json:"timestamp_ms"`
	}
	return json.Marshal(wire{
		MsgID:       flexInt64(r.MsgID),
		TaskID:      flexInt64(r.TaskID),
		EventType:   r.EventType,
		TimestampMS: r.TimestampMS,
	})
}

// UnmarshalJSON decodes MsgID and TaskID from either JSON strings or integers.
func (r *ReceiptReport) UnmarshalJSON(data []byte) error {
	type wire struct {
		MsgID       flexInt64 `json:"msg_id"`
		TaskID      flexInt64 `json:"task_id"`
		EventType   string    `json:"event_type"`
		TimestampMS int64     `json:"timestamp_ms"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.MsgID = int64(w.MsgID)
	r.TaskID = int64(w.TaskID)
	r.EventType = w.EventType
	r.TimestampMS = w.TimestampMS
	return nil
}

// ErrorFrame reports standardized protocol or server-side errors.
type ErrorFrame struct {
	Code     int32  `json:"code"`
	Message  string `json:"message"`
	RefSeqID uint64 `json:"ref_seq_id"`
}

// MarshalPayload encodes msg using the specified wire Codec (Proto3 or JSON).
func MarshalPayload(codec Codec, msg any) ([]byte, error) {
	switch codec {
	case CodecJSON:
		return json.Marshal(msg)
	case CodecProto:
		return marshalProto(msg)
	default:
		return nil, fmt.Errorf("%w: codec=%d", ErrInvalidFlags, codec)
	}
}

// UnmarshalPayload decodes raw bytes into dst using the specified wire Codec (Proto3 or JSON).
func UnmarshalPayload(codec Codec, raw []byte, dst any) error {
	switch codec {
	case CodecJSON:
		return json.Unmarshal(raw, dst)
	case CodecProto:
		return unmarshalProto(raw, dst)
	default:
		return fmt.Errorf("%w: codec=%d", ErrInvalidFlags, codec)
	}
}

func marshalProto(msg any) ([]byte, error) {
	var b []byte
	switch m := msg.(type) {
	case *AuthReq:
		return marshalProto(*m)
	case AuthReq:
		b = appendInt64(b, 1, m.AppID)
		b = appendString(b, 2, m.Token)
		b = appendString(b, 3, m.DeviceID)
		b = appendString(b, 4, m.Platform)
		b = appendInt64(b, 5, m.LastInboxSeq)
		b = appendString(b, 6, m.Locale)
		b = appendString(b, 7, m.Timezone)
		b = appendString(b, 8, m.AppVersion)
		b = appendString(b, 9, m.OSName)
		b = appendString(b, 10, m.OSVersion)
		b = appendString(b, 11, m.BrowserName)
		b = appendString(b, 12, m.BrowserVersion)
		b = appendString(b, 13, m.DeviceModel)
		b = appendString(b, 14, m.SDKVersion)
		b = appendString(b, 15, m.UserAgent)
		b = appendStringMap(b, 16, m.EnvMeta)
		b = appendString(b, 17, m.Vendor)
		b = appendString(b, 18, m.PushToken)
		b = appendBytes(b, 19, normalizeRawJSON(m.WebPushSub))
		return b, nil
	case *AuthResp:
		return marshalProto(*m)
	case AuthResp:
		b = appendBool(b, 1, m.OK)
		b = appendString(b, 2, m.ConnID)
		b = appendInt64(b, 3, m.LatestInboxSeq)
		b = appendInt32(b, 4, m.HeartbeatSec)
		b = appendString(b, 5, m.Error)
		b = appendString(b, 6, m.VAPIDPublicKey)
		return b, nil
	case *DeviceUpdateReq:
		return marshalProto(*m)
	case DeviceUpdateReq:
		b = appendString(b, 1, m.Platform)
		b = appendString(b, 2, m.Vendor)
		b = appendString(b, 3, m.PushToken)
		b = appendBytes(b, 4, normalizeRawJSON(m.WebPushSub))
		b = appendString(b, 5, m.Locale)
		b = appendString(b, 6, m.Timezone)
		b = appendString(b, 7, m.AppVersion)
		b = appendString(b, 8, m.OSName)
		b = appendString(b, 9, m.OSVersion)
		b = appendString(b, 10, m.BrowserName)
		b = appendString(b, 11, m.BrowserVersion)
		b = appendString(b, 12, m.DeviceModel)
		b = appendString(b, 13, m.SDKVersion)
		b = appendString(b, 14, m.UserAgent)
		b = appendStringMap(b, 15, m.EnvMeta)
		if m.DNDStartMin != nil {
			b = protowire.AppendTag(b, 16, protowire.VarintType)
			b = protowire.AppendVarint(b, uint64(int32(*m.DNDStartMin)))
		}
		if m.DNDEndMin != nil {
			b = protowire.AppendTag(b, 17, protowire.VarintType)
			b = protowire.AppendVarint(b, uint64(int32(*m.DNDEndMin)))
		}
		b = appendBool(b, 18, m.ClearPushToken)
		b = appendBool(b, 19, m.ClearDND)
		return b, nil
	case *DeviceUpdateResp:
		return marshalProto(*m)
	case DeviceUpdateResp:
		b = appendBool(b, 1, m.OK)
		b = appendString(b, 2, m.Error)
		return b, nil
	case *PushMessage:
		return marshalProto(*m)
	case PushMessage:
		return appendPushMessage(nil, m), nil
	case *PushAck:
		return marshalProto(*m)
	case PushAck:
		for _, id := range m.MsgIDs {
			b = protowire.AppendTag(b, 1, protowire.VarintType)
			b = protowire.AppendVarint(b, uint64(id))
		}
		b = appendInt64(b, 2, m.MaxInboxSeq)
		return b, nil
	case *SyncReq:
		return marshalProto(*m)
	case SyncReq:
		b = appendInt64(b, 1, m.LastInboxSeq)
		b = appendInt32(b, 2, m.Limit)
		return b, nil
	case *SyncResp:
		return marshalProto(*m)
	case SyncResp:
		for _, pm := range m.Messages {
			encoded := appendPushMessage(nil, pm)
			b = protowire.AppendTag(b, 1, protowire.BytesType)
			b = protowire.AppendBytes(b, encoded)
		}
		b = appendBool(b, 2, m.HasMore)
		b = appendInt64(b, 3, m.LatestInboxSeq)
		return b, nil
	case *SubReq:
		return marshalProto(*m)
	case SubReq:
		b = appendString(b, 1, m.Action)
		for _, t := range m.Topics {
			b = protowire.AppendTag(b, 2, protowire.BytesType)
			b = protowire.AppendString(b, t)
		}
		return b, nil
	case *SubResp:
		return marshalProto(*m)
	case SubResp:
		b = appendBool(b, 1, m.OK)
		b = appendString(b, 2, m.Error)
		return b, nil
	case *ReconnectNotice:
		return marshalProto(*m)
	case ReconnectNotice:
		b = appendString(b, 1, m.Reason)
		b = appendInt32(b, 2, m.DelayMS)
		b = appendString(b, 3, m.TargetAddr)
		return b, nil
	case *KickNotice:
		return marshalProto(*m)
	case KickNotice:
		b = appendString(b, 1, m.Reason)
		return b, nil
	case *RevokeNotice:
		return marshalProto(*m)
	case RevokeNotice:
		b = appendInt64(b, 1, m.MsgID)
		b = appendString(b, 2, m.Reason)
		return b, nil
	case *ReceiptReport:
		return marshalProto(*m)
	case ReceiptReport:
		b = appendInt64(b, 1, m.MsgID)
		b = appendInt64(b, 2, m.TaskID)
		b = appendString(b, 3, m.EventType)
		b = appendInt64(b, 4, m.TimestampMS)
		return b, nil
	case *ErrorFrame:
		return marshalProto(*m)
	case ErrorFrame:
		b = appendInt32(b, 1, m.Code)
		b = appendString(b, 2, m.Message)
		b = appendUint64(b, 3, m.RefSeqID)
		return b, nil
	default:
		return nil, fmt.Errorf("protocol: unsupported proto type %T", msg)
	}
}

func appendPushMessage(b []byte, m PushMessage) []byte {
	b = appendInt64(b, 1, m.MsgID)
	b = appendInt64(b, 2, m.TaskID)
	b = appendInt64(b, 3, m.InboxSeq)
	b = appendString(b, 4, m.Title)
	b = appendString(b, 5, m.Body)
	b = appendString(b, 6, m.CollapseKey)
	b = appendString(b, 7, m.DeepLink)
	b = appendString(b, 8, m.ImageURL)
	b = appendStringMap(b, 9, m.Extra)
	b = appendInt64(b, 10, m.CreatedAtMS)
	b = appendInt64(b, 11, m.ExpireAtMS)
	b = appendString(b, 12, m.Source)
	return b
}

func unmarshalProto(raw []byte, dst any) error {
	switch m := dst.(type) {
	case *AuthReq:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.AppID = int64(v)
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Token = s
				return err
			case 3:
				s, err := consumeString(typ, val)
				m.DeviceID = s
				return err
			case 4:
				s, err := consumeString(typ, val)
				m.Platform = s
				return err
			case 5:
				v, err := consumeVarint(typ, val)
				m.LastInboxSeq = int64(v)
				return err
			case 6:
				s, err := consumeString(typ, val)
				m.Locale = s
				return err
			case 7:
				s, err := consumeString(typ, val)
				m.Timezone = s
				return err
			case 8:
				s, err := consumeString(typ, val)
				m.AppVersion = s
				return err
			case 9:
				s, err := consumeString(typ, val)
				m.OSName = s
				return err
			case 10:
				s, err := consumeString(typ, val)
				m.OSVersion = s
				return err
			case 11:
				s, err := consumeString(typ, val)
				m.BrowserName = s
				return err
			case 12:
				s, err := consumeString(typ, val)
				m.BrowserVersion = s
				return err
			case 13:
				s, err := consumeString(typ, val)
				m.DeviceModel = s
				return err
			case 14:
				s, err := consumeString(typ, val)
				m.SDKVersion = s
				return err
			case 15:
				s, err := consumeString(typ, val)
				m.UserAgent = s
				return err
			case 16:
				return unmarshalStringMapEntry(typ, val, &m.EnvMeta)
			case 17:
				s, err := consumeString(typ, val)
				m.Vendor = s
				return err
			case 18:
				s, err := consumeString(typ, val)
				m.PushToken = s
				return err
			case 19:
				raw, err := consumeBytes(typ, val)
				if err != nil {
					return err
				}
				m.WebPushSub = normalizeRawJSON(append([]byte(nil), raw...))
				return nil
			}
			return nil
		})
	case *AuthResp:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.OK = v != 0
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.ConnID = s
				return err
			case 3:
				v, err := consumeVarint(typ, val)
				m.LatestInboxSeq = int64(v)
				return err
			case 4:
				v, err := consumeVarint(typ, val)
				m.HeartbeatSec = int32(v)
				return err
			case 5:
				s, err := consumeString(typ, val)
				m.Error = s
				return err
			case 6:
				s, err := consumeString(typ, val)
				m.VAPIDPublicKey = s
				return err
			}
			return nil
		})
	case *DeviceUpdateReq:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				s, err := consumeString(typ, val)
				m.Platform = s
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Vendor = s
				return err
			case 3:
				s, err := consumeString(typ, val)
				m.PushToken = s
				return err
			case 4:
				raw, err := consumeBytes(typ, val)
				if err != nil {
					return err
				}
				m.WebPushSub = normalizeRawJSON(append([]byte(nil), raw...))
				return nil
			case 5:
				s, err := consumeString(typ, val)
				m.Locale = s
				return err
			case 6:
				s, err := consumeString(typ, val)
				m.Timezone = s
				return err
			case 7:
				s, err := consumeString(typ, val)
				m.AppVersion = s
				return err
			case 8:
				s, err := consumeString(typ, val)
				m.OSName = s
				return err
			case 9:
				s, err := consumeString(typ, val)
				m.OSVersion = s
				return err
			case 10:
				s, err := consumeString(typ, val)
				m.BrowserName = s
				return err
			case 11:
				s, err := consumeString(typ, val)
				m.BrowserVersion = s
				return err
			case 12:
				s, err := consumeString(typ, val)
				m.DeviceModel = s
				return err
			case 13:
				s, err := consumeString(typ, val)
				m.SDKVersion = s
				return err
			case 14:
				s, err := consumeString(typ, val)
				m.UserAgent = s
				return err
			case 15:
				return unmarshalStringMapEntry(typ, val, &m.EnvMeta)
			case 16:
				v, err := consumeVarint(typ, val)
				if err != nil {
					return err
				}
				iv := int16(int32(v))
				m.DNDStartMin = &iv
				return nil
			case 17:
				v, err := consumeVarint(typ, val)
				if err != nil {
					return err
				}
				iv := int16(int32(v))
				m.DNDEndMin = &iv
				return nil
			case 18:
				v, err := consumeVarint(typ, val)
				m.ClearPushToken = v != 0
				return err
			case 19:
				v, err := consumeVarint(typ, val)
				m.ClearDND = v != 0
				return err
			}
			return nil
		})
	case *DeviceUpdateResp:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.OK = v != 0
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Error = s
				return err
			}
			return nil
		})
	case *PushMessage:
		return unmarshalPushMessage(raw, m)
	case *PushAck:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				if typ == protowire.BytesType {
					// Packed repeated int64 per Proto3 spec.
					packed, err := consumeBytes(typ, val)
					if err != nil {
						return err
					}
					for len(packed) > 0 {
						v, n := protowire.ConsumeVarint(packed)
						if n < 0 {
							return protowire.ParseError(n)
						}
						m.MsgIDs = append(m.MsgIDs, int64(v))
						packed = packed[n:]
					}
					return nil
				}
				v, err := consumeVarint(typ, val)
				if err != nil {
					return err
				}
				m.MsgIDs = append(m.MsgIDs, int64(v))
				return nil
			case 2:
				v, err := consumeVarint(typ, val)
				m.MaxInboxSeq = int64(v)
				return err
			}
			return nil
		})
	case *SyncReq:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.LastInboxSeq = int64(v)
				return err
			case 2:
				v, err := consumeVarint(typ, val)
				m.Limit = int32(v)
				return err
			}
			return nil
		})
	case *SyncResp:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				data, err := consumeBytes(typ, val)
				if err != nil {
					return err
				}
				var pm PushMessage
				if err := unmarshalPushMessage(data, &pm); err != nil {
					return err
				}
				m.Messages = append(m.Messages, pm)
				return nil
			case 2:
				v, err := consumeVarint(typ, val)
				m.HasMore = v != 0
				return err
			case 3:
				v, err := consumeVarint(typ, val)
				m.LatestInboxSeq = int64(v)
				return err
			}
			return nil
		})
	case *SubReq:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				s, err := consumeString(typ, val)
				m.Action = s
				return err
			case 2:
				s, err := consumeString(typ, val)
				if err != nil {
					return err
				}
				m.Topics = append(m.Topics, s)
				return nil
			}
			return nil
		})
	case *SubResp:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.OK = v != 0
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Error = s
				return err
			}
			return nil
		})
	case *ReconnectNotice:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				s, err := consumeString(typ, val)
				m.Reason = s
				return err
			case 2:
				v, err := consumeVarint(typ, val)
				m.DelayMS = int32(v)
				return err
			case 3:
				s, err := consumeString(typ, val)
				m.TargetAddr = s
				return err
			}
			return nil
		})
	case *KickNotice:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			if num == 1 {
				s, err := consumeString(typ, val)
				m.Reason = s
				return err
			}
			return nil
		})
	case *RevokeNotice:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.MsgID = int64(v)
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Reason = s
				return err
			}
			return nil
		})
	case *ReceiptReport:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.MsgID = int64(v)
				return err
			case 2:
				v, err := consumeVarint(typ, val)
				m.TaskID = int64(v)
				return err
			case 3:
				s, err := consumeString(typ, val)
				m.EventType = s
				return err
			case 4:
				v, err := consumeVarint(typ, val)
				m.TimestampMS = int64(v)
				return err
			}
			return nil
		})
	case *ErrorFrame:
		return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
			switch num {
			case 1:
				v, err := consumeVarint(typ, val)
				m.Code = int32(v)
				return err
			case 2:
				s, err := consumeString(typ, val)
				m.Message = s
				return err
			case 3:
				v, err := consumeVarint(typ, val)
				m.RefSeqID = v
				return err
			}
			return nil
		})
	default:
		return fmt.Errorf("protocol: unsupported proto destination %T", dst)
	}
}

func unmarshalPushMessage(raw []byte, m *PushMessage) error {
	return parseFields(raw, func(num protowire.Number, typ protowire.Type, val []byte) error {
		switch num {
		case 1:
			v, err := consumeVarint(typ, val)
			m.MsgID = int64(v)
			return err
		case 2:
			v, err := consumeVarint(typ, val)
			m.TaskID = int64(v)
			return err
		case 3:
			v, err := consumeVarint(typ, val)
			m.InboxSeq = int64(v)
			return err
		case 4:
			s, err := consumeString(typ, val)
			m.Title = s
			return err
		case 5:
			s, err := consumeString(typ, val)
			m.Body = s
			return err
		case 6:
			s, err := consumeString(typ, val)
			m.CollapseKey = s
			return err
		case 7:
			s, err := consumeString(typ, val)
			m.DeepLink = s
			return err
		case 8:
			s, err := consumeString(typ, val)
			m.ImageURL = s
			return err
		case 9:
			return unmarshalStringMapEntry(typ, val, &m.Extra)
		case 10:
			v, err := consumeVarint(typ, val)
			m.CreatedAtMS = int64(v)
			return err
		case 11:
			v, err := consumeVarint(typ, val)
			m.ExpireAtMS = int64(v)
			return err
		case 12:
			s, err := consumeString(typ, val)
			m.Source = s
			return err
		}
		return nil
	})
}

func parseFields(raw []byte, fn func(num protowire.Number, typ protowire.Type, val []byte) error) error {
	for len(raw) > 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return fmt.Errorf("protocol: parse proto tag: %w", protowire.ParseError(n))
		}
		raw = raw[n:]
		m := protowire.ConsumeFieldValue(num, typ, raw)
		if m < 0 {
			return fmt.Errorf("protocol: parse proto field %d: %w", num, protowire.ParseError(m))
		}
		if err := fn(num, typ, raw[:m]); err != nil {
			return err
		}
		raw = raw[m:]
	}
	return nil
}

func consumeVarint(typ protowire.Type, val []byte) (uint64, error) {
	if typ != protowire.VarintType {
		return 0, fmt.Errorf("protocol: expected varint wire type, got %d", typ)
	}
	v, n := protowire.ConsumeVarint(val)
	if n < 0 {
		return 0, protowire.ParseError(n)
	}
	return v, nil
}

func consumeBytes(typ protowire.Type, val []byte) ([]byte, error) {
	if typ != protowire.BytesType {
		return nil, fmt.Errorf("protocol: expected bytes wire type, got %d", typ)
	}
	b, n := protowire.ConsumeBytes(val)
	if n < 0 {
		return nil, protowire.ParseError(n)
	}
	return b, nil
}

func consumeString(typ protowire.Type, val []byte) (string, error) {
	b, err := consumeBytes(typ, val)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func appendInt64(b []byte, num protowire.Number, v int64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, uint64(v))
}

func appendUint64(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func appendInt32(b []byte, num protowire.Number, v int32) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, uint64(v))
}

func appendBool(b []byte, num protowire.Number, v bool) []byte {
	if !v {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, 1)
}

func appendString(b []byte, num protowire.Number, s string) []byte {
	if s == "" {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendBytes(b []byte, num protowire.Number, data []byte) []byte {
	if len(data) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, data)
}

func appendStringMap(b []byte, num protowire.Number, m map[string]string) []byte {
	if len(m) == 0 {
		return b
	}
	keys := slices.Sorted(maps.Keys(m))
	for _, k := range keys {
		var entry []byte
		entry = protowire.AppendTag(entry, 1, protowire.BytesType)
		entry = protowire.AppendString(entry, k)
		entry = protowire.AppendTag(entry, 2, protowire.BytesType)
		entry = protowire.AppendString(entry, m[k])
		b = protowire.AppendTag(b, num, protowire.BytesType)
		b = protowire.AppendBytes(b, entry)
	}
	return b
}

func unmarshalStringMapEntry(typ protowire.Type, val []byte, dst *map[string]string) error {
	entry, err := consumeBytes(typ, val)
	if err != nil {
		return err
	}
	var k, v string
	if err := parseFields(entry, func(enum protowire.Number, etyp protowire.Type, eval []byte) error {
		switch enum {
		case 1:
			var e error
			k, e = consumeString(etyp, eval)
			return e
		case 2:
			var e error
			v, e = consumeString(etyp, eval)
			return e
		}
		return nil
	}); err != nil {
		return err
	}
	if *dst == nil {
		*dst = make(map[string]string)
	}
	(*dst)[k] = v
	return nil
}
