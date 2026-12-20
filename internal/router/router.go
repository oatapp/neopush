// Package router maintains online user/device routing state with CAS-protected cleanup and gateway liveness tracking.
package router

import (
	"context"
	"time"
)

// Route describes an active long connection for a device on a specific gateway node.
type Route struct {
	GatewayID string `json:"gw_id"`
	ConnID    string `json:"conn_id"`
	Platform  string `json:"platform"`
	Timestamp int64  `json:"ts"`
}

// Router manages online device routes, gateway heartbeats, and per-device ACK cursors.
type Router interface {
	// SetRoute registers or overwrites the active route for (appID, userID, deviceID).
	SetRoute(ctx context.Context, appID int64, userID, deviceID string, route Route) error
	// RemoveRouteCAS removes the route only if its current conn_id equals expectedConnID.
	RemoveRouteCAS(ctx context.Context, appID int64, userID, deviceID, expectedConnID string) (bool, error)
	// GetUserRoutes returns all live routes keyed by deviceID for (appID, userID), lazily cleaning dead-gateway routes.
	GetUserRoutes(ctx context.Context, appID int64, userID string) (map[string]Route, error)
	// HeartbeatGateway refreshes the liveness TTL of gatewayID.
	HeartbeatGateway(ctx context.Context, gatewayID string, ttl time.Duration) error
	// IsGatewayAlive reports whether gatewayID has an unexpired heartbeat.
	IsGatewayAlive(ctx context.Context, gatewayID string) (bool, error)
	// UpdateDeviceAckSeq monotonically advances the confirmed inbox_seq cursor for a specific device.
	UpdateDeviceAckSeq(ctx context.Context, appID int64, userID, deviceID string, seq int64) (int64, error)
	// GetDeviceAckSeq returns the confirmed inbox_seq cursor for a specific device.
	GetDeviceAckSeq(ctx context.Context, appID int64, userID, deviceID string) (int64, error)
}
