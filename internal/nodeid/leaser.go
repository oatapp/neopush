// Package nodeid provides distributed lease management for unique Snowflake node IDs (0..1023).
package nodeid

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// MaxNodeID is the maximum valid 10-bit Snowflake node ID (inclusive).
	MaxNodeID = 1023
	// TotalNodeIDs is the number of valid 10-bit Snowflake node IDs (0..1023).
	TotalNodeIDs = 1024

	defaultTTL           = 60 * time.Second
	defaultRenewInterval = 20 * time.Second
)

var (
	// ErrNodeIDInUse indicates the requested fixed node ID is currently leased by another owner.
	ErrNodeIDInUse = errors.New("nodeid: node id already leased")
	// ErrNoNodeIDAvailable indicates all 1024 Snowflake node IDs are currently leased.
	ErrNoNodeIDAvailable = errors.New("nodeid: no available node id in [0, 1023]")
	// ErrLeaseLost indicates the node ID lease could not be renewed or was overtaken.
	ErrLeaseLost = errors.New("nodeid: lease lost")
)

var luaRenewCAS = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], tonumber(ARGV[2]))
end
return 0
`)

var luaReleaseCAS = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// Leaser acquires, renews, and releases unique Snowflake node ID leases.
type Leaser interface {
	AcquireFixed(ctx context.Context, nodeID int64, owner string) (*Lease, error)
	AcquireAuto(ctx context.Context, owner string) (*Lease, error)
}

type leaseBackend interface {
	renew(ctx context.Context, nodeID int64, owner string, ttl time.Duration) (bool, error)
	release(ctx context.Context, nodeID int64, owner string) error
}

// Lease represents an active claim on a Snowflake node ID.
type Lease struct {
	NodeID int64
	Owner  string

	backend       leaseBackend
	ttl           time.Duration
	renewInterval time.Duration
	healthy       atomic.Bool
	lostOnce      sync.Once
	stopOnce      sync.Once
	cancel        context.CancelFunc
	wg            sync.WaitGroup
}

// Healthy reports whether the lease is currently considered valid.
func (l *Lease) Healthy() bool {
	return l.healthy.Load()
}

// StartRenew spawns a background goroutine that periodically extends the lease via CAS.
// If the lease is lost (CAS returns false or repeated failures outlast TTL), Healthy becomes false
// and onLost is invoked once.
func (l *Lease) StartRenew(ctx context.Context, onLost func(error)) {
	runCtx, cancel := context.WithCancel(ctx)
	l.cancel = cancel

	l.wg.Go(func() {
		ticker := time.NewTicker(l.renewInterval)
		defer ticker.Stop()

		lastOK := time.Now()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				rCtx, rCancel := context.WithTimeout(runCtx, min(l.renewInterval, 5*time.Second))
				ok, err := l.backend.renew(rCtx, l.NodeID, l.Owner, l.ttl)
				rCancel()
				if err == nil && ok {
					lastOK = time.Now()
					continue
				}
				if err == nil && !ok {
					l.markLost(ErrLeaseLost, onLost)
					return
				}
				if runCtx.Err() != nil {
					return
				}
				slog.WarnContext(runCtx, "snowflake node id lease renew error", "node_id", l.NodeID, "owner", l.Owner, "error", err)
				if time.Since(lastOK) >= l.ttl {
					l.markLost(fmt.Errorf("%w: %w", ErrLeaseLost, err), onLost)
					return
				}
			}
		}
	})
}

func (l *Lease) markLost(err error, onLost func(error)) {
	l.healthy.Store(false)
	l.lostOnce.Do(func() {
		if onLost != nil {
			onLost(err)
		}
	})
}

// Release stops background renewal and releases the lease via CAS if still owned.
func (l *Lease) Release(ctx context.Context) error {
	var err error
	l.stopOnce.Do(func() {
		if l.cancel != nil {
			l.cancel()
		}
		l.wg.Wait()
		l.healthy.Store(false)
		err = l.backend.release(ctx, l.NodeID, l.Owner)
	})
	return err
}

func nodeKey(nodeID int64) string {
	return fmt.Sprintf("np:snowflake:node:%d", nodeID)
}

func startOffset(owner string) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(owner))
	return int64(h.Sum32() % TotalNodeIDs)
}

// RedisLeaser manages Snowflake node ID leases in Redis using SET NX PX and Lua CAS renew/release.
type RedisLeaser struct {
	client        redis.UniversalClient
	ttl           time.Duration
	renewInterval time.Duration
}

// RedisOptions customizes RedisLeaser timing.
type RedisOptions struct {
	TTL           time.Duration
	RenewInterval time.Duration
}

// NewRedisLeaser constructs a RedisLeaser with default 60s TTL and 20s renew interval.
func NewRedisLeaser(client redis.UniversalClient) *RedisLeaser {
	return NewRedisLeaserWithOptions(client, RedisOptions{})
}

// NewRedisLeaserWithOptions constructs a RedisLeaser with explicit options.
func NewRedisLeaserWithOptions(client redis.UniversalClient, opts RedisOptions) *RedisLeaser {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	renew := opts.RenewInterval
	if renew <= 0 {
		renew = ttl / 3
		if renew <= 0 {
			renew = defaultRenewInterval
		}
	}
	return &RedisLeaser{
		client:        client,
		ttl:           ttl,
		renewInterval: renew,
	}
}

// AcquireFixed leases the explicit nodeID for owner, failing with ErrNodeIDInUse if taken by another owner.
func (r *RedisLeaser) AcquireFixed(ctx context.Context, nodeID int64, owner string) (*Lease, error) {
	if nodeID < 0 || nodeID > MaxNodeID {
		return nil, fmt.Errorf("nodeid: %d out of range [0, %d]", nodeID, MaxNodeID)
	}
	if owner == "" {
		return nil, errors.New("nodeid: owner must not be empty")
	}
	ok, err := r.tryAcquire(ctx, nodeID, owner)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: %d", ErrNodeIDInUse, nodeID)
	}
	return r.newLease(nodeID, owner), nil
}

// AcquireAuto scans all 1024 node IDs starting from a hash of owner and leases the first free slot.
func (r *RedisLeaser) AcquireAuto(ctx context.Context, owner string) (*Lease, error) {
	if owner == "" {
		return nil, errors.New("nodeid: owner must not be empty")
	}
	start := startOffset(owner)
	for i := range int64(TotalNodeIDs) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		candidate := (start + i) % TotalNodeIDs
		ok, err := r.tryAcquire(ctx, candidate, owner)
		if err != nil {
			return nil, err
		}
		if ok {
			return r.newLease(candidate, owner), nil
		}
	}
	return nil, ErrNoNodeIDAvailable
}

func (r *RedisLeaser) tryAcquire(ctx context.Context, nodeID int64, owner string) (bool, error) {
	ok, err := r.client.SetNX(ctx, nodeKey(nodeID), owner, r.ttl).Result()
	if err != nil {
		return false, fmt.Errorf("nodeid: setnx %d: %w", nodeID, err)
	}
	if ok {
		return true, nil
	}
	// Allow immediate re-acquire by the exact same owner (e.g. fast pod restart with same name).
	renewed, rErr := r.renew(ctx, nodeID, owner, r.ttl)
	if rErr != nil {
		return false, rErr
	}
	return renewed, nil
}

func (r *RedisLeaser) renew(ctx context.Context, nodeID int64, owner string, ttl time.Duration) (bool, error) {
	res, err := luaRenewCAS.Run(ctx, r.client, []string{nodeKey(nodeID)}, owner, ttl.Milliseconds()).Int()
	if err != nil {
		return false, fmt.Errorf("nodeid: lua renew %d: %w", nodeID, err)
	}
	return res == 1, nil
}

func (r *RedisLeaser) release(ctx context.Context, nodeID int64, owner string) error {
	if err := luaReleaseCAS.Run(ctx, r.client, []string{nodeKey(nodeID)}, owner).Err(); err != nil {
		return fmt.Errorf("nodeid: lua release %d: %w", nodeID, err)
	}
	return nil
}

func (r *RedisLeaser) newLease(nodeID int64, owner string) *Lease {
	l := &Lease{
		NodeID:        nodeID,
		Owner:         owner,
		backend:       r,
		ttl:           r.ttl,
		renewInterval: r.renewInterval,
	}
	l.healthy.Store(true)
	return l
}

type memEntry struct {
	owner     string
	expiresAt time.Time
}

// MemoryLeaser is an in-memory Leaser implementation for unit tests.
type MemoryLeaser struct {
	mu            sync.Mutex
	leases        map[int64]memEntry
	ttl           time.Duration
	renewInterval time.Duration
	nowFunc       func() time.Time
}

// NewMemoryLeaser creates a MemoryLeaser with the given TTL and renew interval.
func NewMemoryLeaser(ttl, renewInterval time.Duration) *MemoryLeaser {
	if ttl <= 0 {
		ttl = defaultTTL
	}
	if renewInterval <= 0 {
		renewInterval = ttl / 3
	}
	return &MemoryLeaser{
		leases:        make(map[int64]memEntry),
		ttl:           ttl,
		renewInterval: renewInterval,
		nowFunc:       time.Now,
	}
}

// AcquireFixed leases nodeID for owner in memory.
func (m *MemoryLeaser) AcquireFixed(_ context.Context, nodeID int64, owner string) (*Lease, error) {
	if nodeID < 0 || nodeID > MaxNodeID {
		return nil, fmt.Errorf("nodeid: %d out of range [0, %d]", nodeID, MaxNodeID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.nowFunc()
	if cur, ok := m.leases[nodeID]; ok && cur.expiresAt.After(now) && cur.owner != owner {
		return nil, fmt.Errorf("%w: %d", ErrNodeIDInUse, nodeID)
	}
	m.leases[nodeID] = memEntry{owner: owner, expiresAt: now.Add(m.ttl)}
	return m.newLease(nodeID, owner), nil
}

// AcquireAuto scans all 1024 node IDs and leases the first free slot in memory.
func (m *MemoryLeaser) AcquireAuto(_ context.Context, owner string) (*Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.nowFunc()
	start := startOffset(owner)
	for i := range int64(TotalNodeIDs) {
		candidate := (start + i) % TotalNodeIDs
		if cur, ok := m.leases[candidate]; ok && cur.expiresAt.After(now) && cur.owner != owner {
			continue
		}
		m.leases[candidate] = memEntry{owner: owner, expiresAt: now.Add(m.ttl)}
		return m.newLease(candidate, owner), nil
	}
	return nil, ErrNoNodeIDAvailable
}

// ForceEvict removes a lease from memory to simulate expiration/eviction in tests.
func (m *MemoryLeaser) ForceEvict(nodeID int64) {
	m.mu.Lock()
	delete(m.leases, nodeID)
	m.mu.Unlock()
}

func (m *MemoryLeaser) renew(_ context.Context, nodeID int64, owner string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.leases[nodeID]
	if !ok || cur.owner != owner {
		return false, nil
	}
	m.leases[nodeID] = memEntry{owner: owner, expiresAt: m.nowFunc().Add(ttl)}
	return true, nil
}

func (m *MemoryLeaser) release(_ context.Context, nodeID int64, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.leases[nodeID]; ok && cur.owner == owner {
		delete(m.leases, nodeID)
	}
	return nil
}

func (m *MemoryLeaser) newLease(nodeID int64, owner string) *Lease {
	l := &Lease{
		NodeID:        nodeID,
		Owner:         owner,
		backend:       m,
		ttl:           m.ttl,
		renewInterval: m.renewInterval,
	}
	l.healthy.Store(true)
	return l
}
