package router

import (
	"context"
	"sync"
	"time"
)

type routeUserKey struct {
	appID  int64
	userID string
}

type ackKey struct {
	appID    int64
	userID   string
	deviceID string
}

// MemoryRouter is a thread-safe in-memory Router implementation with CAS route removal and TTL liveness.
type MemoryRouter struct {
	mu      sync.RWMutex
	routes  map[routeUserKey]map[string]Route
	gwAlive map[string]time.Time
	ackSeqs map[ackKey]int64
	nowFunc func() time.Time
}

// NewMemoryRouter creates an empty MemoryRouter.
func NewMemoryRouter() *MemoryRouter {
	return &MemoryRouter{
		routes:  make(map[routeUserKey]map[string]Route),
		gwAlive: make(map[string]time.Time),
		ackSeqs: make(map[ackKey]int64),
		nowFunc: time.Now,
	}
}

// SetRoute registers or replaces the route for (appID, userID, deviceID).
func (m *MemoryRouter) SetRoute(_ context.Context, appID int64, userID, deviceID string, route Route) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := routeUserKey{appID: appID, userID: userID}
	if m.routes[k] == nil {
		m.routes[k] = make(map[string]Route)
	}
	if route.Timestamp == 0 {
		route.Timestamp = m.nowFunc().UnixMilli()
	}
	m.routes[k][deviceID] = route
	return nil
}

// RemoveRouteCAS removes the route only if the stored conn_id matches expectedConnID.
func (m *MemoryRouter) RemoveRouteCAS(_ context.Context, appID int64, userID, deviceID, expectedConnID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := routeUserKey{appID: appID, userID: userID}
	devs := m.routes[k]
	if devs == nil {
		return false, nil
	}
	cur, ok := devs[deviceID]
	if !ok || cur.ConnID != expectedConnID {
		return false, nil
	}
	delete(devs, deviceID)
	if len(devs) == 0 {
		delete(m.routes, k)
	}
	return true, nil
}

// GetUserRoutes returns live routes for (appID, userID), lazily removing entries owned by dead gateways.
func (m *MemoryRouter) GetUserRoutes(_ context.Context, appID int64, userID string) (map[string]Route, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFunc()
	k := routeUserKey{appID: appID, userID: userID}
	devs := m.routes[k]
	out := make(map[string]Route, len(devs))
	for devID, r := range devs {
		if exp, tracked := m.gwAlive[r.GatewayID]; tracked && !exp.After(now) {
			delete(devs, devID)
			continue
		}
		out[devID] = r
	}
	if len(devs) == 0 {
		delete(m.routes, k)
	}
	return out, nil
}

// HeartbeatGateway updates the liveness deadline for gatewayID.
func (m *MemoryRouter) HeartbeatGateway(_ context.Context, gatewayID string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.gwAlive[gatewayID] = m.nowFunc().Add(ttl)
	return nil
}

// IsGatewayAlive reports whether gatewayID has an unexpired heartbeat.
func (m *MemoryRouter) IsGatewayAlive(_ context.Context, gatewayID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	exp, ok := m.gwAlive[gatewayID]
	if !ok {
		return false, nil
	}
	return exp.After(m.nowFunc()), nil
}

// UpdateDeviceAckSeq monotonically advances the confirmed inbox_seq for (appID, userID, deviceID).
func (m *MemoryRouter) UpdateDeviceAckSeq(_ context.Context, appID int64, userID, deviceID string, seq int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := ackKey{appID: appID, userID: userID, deviceID: deviceID}
	if seq > m.ackSeqs[k] {
		m.ackSeqs[k] = seq
	}
	return m.ackSeqs[k], nil
}

// GetDeviceAckSeq returns the confirmed inbox_seq for (appID, userID, deviceID).
func (m *MemoryRouter) GetDeviceAckSeq(_ context.Context, appID int64, userID, deviceID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.ackSeqs[ackKey{appID: appID, userID: userID, deviceID: deviceID}], nil
}
