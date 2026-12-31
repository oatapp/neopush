package gateway

import (
	"fmt"
	"hash/fnv"
	"sync"
	"sync/atomic"
)

const defaultShardCount = 64

type connShard struct {
	mu    sync.RWMutex
	conns map[string]*ClientConn
}

type userShard struct {
	mu    sync.RWMutex
	users map[string]map[string]*ClientConn // "appID:userID" -> connID -> conn
}

type topicShard struct {
	mu     sync.RWMutex
	topics map[string]map[string]*ClientConn // "appID:topic" -> connID -> conn
}

type deviceShard struct {
	mu      sync.RWMutex
	devices map[string]*ClientConn // "appID:deviceID" -> conn
}

// ConnManager maintains sharded in-memory indexes of active connections by conn_id, device_id, user_id, and topic.
type ConnManager struct {
	connShards   [defaultShardCount]connShard
	deviceShards [defaultShardCount]deviceShard
	userShards   [defaultShardCount]userShard
	topicShards  [defaultShardCount]topicShard
	totalConns   atomic.Int64
}

// NewConnManager creates a sharded ConnManager ready for concurrent use.
func NewConnManager() *ConnManager {
	m := &ConnManager{}
	for i := range defaultShardCount {
		m.connShards[i].conns = make(map[string]*ClientConn)
		m.deviceShards[i].devices = make(map[string]*ClientConn)
		m.userShards[i].users = make(map[string]map[string]*ClientConn)
		m.topicShards[i].topics = make(map[string]map[string]*ClientConn)
	}
	return m
}

func shardIdx(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return h.Sum32() % defaultShardCount
}

func deviceBucketKey(appID int64, deviceID string) string {
	return fmt.Sprintf("%d:%s", appID, deviceID)
}

func userBucketKey(appID int64, userID string) string {
	return fmt.Sprintf("%d:%s", appID, userID)
}

func topicBucketKey(appID int64, topic string) string {
	return fmt.Sprintf("%d:%s", appID, topic)
}

// Add registers conn in the conn_id, user_id, and optional initial topic indexes.
func (m *ConnManager) Add(conn *ClientConn, topics []string) {
	cs := &m.connShards[shardIdx(conn.ConnID)]
	cs.mu.Lock()
	cs.conns[conn.ConnID] = conn
	cs.mu.Unlock()
	m.totalConns.Add(1)

	if conn.DeviceID != "" {
		dk := deviceBucketKey(conn.AppID, conn.DeviceID)
		ds := &m.deviceShards[shardIdx(dk)]
		ds.mu.Lock()
		ds.devices[dk] = conn
		ds.mu.Unlock()
	}

	if conn.UserID != "" {
		uk := userBucketKey(conn.AppID, conn.UserID)
		us := &m.userShards[shardIdx(uk)]
		us.mu.Lock()
		if us.users[uk] == nil {
			us.users[uk] = make(map[string]*ClientConn)
		}
		us.users[uk][conn.ConnID] = conn
		us.mu.Unlock()
	}

	for _, t := range topics {
		m.Subscribe(conn, t)
	}
}

// Remove deletes conn from all conn_id, user_id, and topic indexes.
func (m *ConnManager) Remove(conn *ClientConn) {
	cs := &m.connShards[shardIdx(conn.ConnID)]
	cs.mu.Lock()
	_, existed := cs.conns[conn.ConnID]
	delete(cs.conns, conn.ConnID)
	cs.mu.Unlock()
	if existed {
		m.totalConns.Add(-1)
	}

	if conn.DeviceID != "" {
		dk := deviceBucketKey(conn.AppID, conn.DeviceID)
		ds := &m.deviceShards[shardIdx(dk)]
		ds.mu.Lock()
		if cur := ds.devices[dk]; cur == conn {
			delete(ds.devices, dk)
		}
		ds.mu.Unlock()
	}

	if conn.UserID != "" {
		uk := userBucketKey(conn.AppID, conn.UserID)
		us := &m.userShards[shardIdx(uk)]
		us.mu.Lock()
		if bucket := us.users[uk]; bucket != nil {
			delete(bucket, conn.ConnID)
			if len(bucket) == 0 {
				delete(us.users, uk)
			}
		}
		us.mu.Unlock()
	}

	for _, t := range conn.TopicsSnapshot() {
		m.Unsubscribe(conn, t)
	}
}

// Subscribe attaches conn to a topic index bucket.
func (m *ConnManager) Subscribe(conn *ClientConn, topic string) {
	conn.addTopic(topic)
	tk := topicBucketKey(conn.AppID, topic)
	ts := &m.topicShards[shardIdx(tk)]
	ts.mu.Lock()
	if ts.topics[tk] == nil {
		ts.topics[tk] = make(map[string]*ClientConn)
	}
	ts.topics[tk][conn.ConnID] = conn
	ts.mu.Unlock()
}

// Unsubscribe detaches conn from a topic index bucket.
func (m *ConnManager) Unsubscribe(conn *ClientConn, topic string) {
	conn.removeTopic(topic)
	tk := topicBucketKey(conn.AppID, topic)
	ts := &m.topicShards[shardIdx(tk)]
	ts.mu.Lock()
	if bucket := ts.topics[tk]; bucket != nil {
		delete(bucket, conn.ConnID)
		if len(bucket) == 0 {
			delete(ts.topics, tk)
		}
	}
	ts.mu.Unlock()
}

// GetByConnID returns a connection by connID.
func (m *ConnManager) GetByConnID(connID string) (*ClientConn, bool) {
	cs := &m.connShards[shardIdx(connID)]
	cs.mu.RLock()
	c, ok := cs.conns[connID]
	cs.mu.RUnlock()
	return c, ok
}

// GetByDevice returns the active connection registered for (appID, deviceID), if any.
func (m *ConnManager) GetByDevice(appID int64, deviceID string) (*ClientConn, bool) {
	dk := deviceBucketKey(appID, deviceID)
	ds := &m.deviceShards[shardIdx(dk)]
	ds.mu.RLock()
	c, ok := ds.devices[dk]
	ds.mu.RUnlock()
	return c, ok
}

// GetByUser returns all active connections for (appID, userID).
func (m *ConnManager) GetByUser(appID int64, userID string) []*ClientConn {
	uk := userBucketKey(appID, userID)
	us := &m.userShards[shardIdx(uk)]
	us.mu.RLock()
	bucket := us.users[uk]
	out := make([]*ClientConn, 0, len(bucket))
	for _, c := range bucket {
		out = append(out, c)
	}
	us.mu.RUnlock()
	return out
}

// GetByTopic returns all active connections subscribed to (appID, topic).
func (m *ConnManager) GetByTopic(appID int64, topic string) []*ClientConn {
	tk := topicBucketKey(appID, topic)
	ts := &m.topicShards[shardIdx(tk)]
	ts.mu.RLock()
	bucket := ts.topics[tk]
	out := make([]*ClientConn, 0, len(bucket))
	for _, c := range bucket {
		out = append(out, c)
	}
	ts.mu.RUnlock()
	return out
}

// GetByApp returns all active connections belonging to appID.
func (m *ConnManager) GetByApp(appID int64) []*ClientConn {
	var out []*ClientConn
	for i := range defaultShardCount {
		cs := &m.connShards[i]
		cs.mu.RLock()
		for _, c := range cs.conns {
			if c.AppID == appID {
				out = append(out, c)
			}
		}
		cs.mu.RUnlock()
	}
	return out
}

// ForEach iterates every active connection shard-by-shard so callers avoid allocating
// a single snapshot slice across all 64 shards during periodic scans.
func (m *ConnManager) ForEach(fn func(*ClientConn)) {
	var buf []*ClientConn
	for i := range defaultShardCount {
		cs := &m.connShards[i]
		cs.mu.RLock()
		if len(cs.conns) == 0 {
			cs.mu.RUnlock()
			continue
		}
		buf = buf[:0]
		for _, c := range cs.conns {
			buf = append(buf, c)
		}
		cs.mu.RUnlock()
		for _, c := range buf {
			fn(c)
		}
	}
}

// All returns a snapshot of every active connection across all shards.
func (m *ConnManager) All() []*ClientConn {
	out := make([]*ClientConn, 0, max(0, m.totalConns.Load()))
	for i := range defaultShardCount {
		cs := &m.connShards[i]
		cs.mu.RLock()
		for _, c := range cs.conns {
			out = append(out, c)
		}
		cs.mu.RUnlock()
	}
	return out
}

// Count returns the current number of active connections.
func (m *ConnManager) Count() int64 {
	return m.totalConns.Load()
}
