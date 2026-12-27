// Package bus provides a priority-isolated internal message bus (realtime vs batch vs analytics)
// with in-memory, Redis Streams, and Kafka implementations.
package bus

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Lane separates high-priority interactive pushes from bulk/broadcast and analytics workloads.
type Lane string

const (
	// LaneRealtime carries latency-sensitive single-user pushes and revocations.
	LaneRealtime Lane = "realtime"
	// LaneBatch carries bulk, topic, tag, and global broadcast fan-out work.
	LaneBatch Lane = "batch"
	// LaneAnalytics carries delivery telemetry events for durable persistence and webhook dispatch.
	LaneAnalytics Lane = "analytics"
)

// ErrBusBackpressure indicates a bus lane has exceeded its configured unconsumed lag ceiling.
var ErrBusBackpressure = errors.New("bus: pending lag limit exceeded")

// GatewayLane returns the dedicated bus lane targeted at a specific gateway instance.
func GatewayLane(gatewayID string) Lane {
	return Lane("gw:" + gatewayID)
}

// Envelope is the transport-agnostic message unit routed across NeoPush modules.
type Envelope struct {
	ID        string          `json:"id,omitempty"`
	Kind      string          `json:"kind"` // online_push | vendor_push | revoke | analytics_event
	AppID     int64           `json:"app_id"`
	TaskID    int64           `json:"task_id"`
	MsgID     int64           `json:"msg_id"`
	UserID    string          `json:"user_id,omitempty"`
	DeviceID  string          `json:"device_id,omitempty"`
	GatewayID string          `json:"gateway_id,omitempty"`
	Topic     string          `json:"topic,omitempty"`
	Vendor    string          `json:"vendor,omitempty"`
	QoS       int16           `json:"qos,omitempty"`
	Attempt   int             `json:"attempt,omitempty"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// Handler processes a single Envelope from a bus lane. Returning an error leaves it unacked for retry.
type Handler func(ctx context.Context, env Envelope) error

// Queue is the pluggable internal message bus abstraction (Memory, Redis Streams, Kafka).
type Queue interface {
	Publish(ctx context.Context, lane Lane, env Envelope) error
	Consume(ctx context.Context, lane Lane, group string, handler Handler) error
	Close() error
}

// HealthChecker is optionally implemented by Queue backends that support readiness probes.
type HealthChecker interface {
	Ping(ctx context.Context) error
}
