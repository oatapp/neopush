// Package logic implements NeoPush's core push routing, QoS 1 inbox lifecycle,
// multi-language template rendering, DND, frequency capping, and broadcast pacing.
package logic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oatapp/neopush/internal/storage"
	"github.com/redis/go-redis/v9"
)

// RenderTemplate substitutes {{key}} placeholders in title, body, and extra fields using vars.
func RenderTemplate(titleTpl, bodyTpl string, extraTpl json.RawMessage, vars map[string]string) (title, body string, extra map[string]string) {
	replacerArgs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		replacerArgs = append(replacerArgs, "{{"+k+"}}", v)
	}
	replacer := strings.NewReplacer(replacerArgs...)
	title = replacer.Replace(titleTpl)
	body = replacer.Replace(bodyTpl)

	if len(extraTpl) > 0 {
		var raw map[string]string
		if err := json.Unmarshal(extraTpl, &raw); err == nil && len(raw) > 0 {
			extra = make(map[string]string, len(raw))
			for k, v := range raw {
				extra[k] = replacer.Replace(v)
			}
		}
	}
	return title, body, extra
}

// ResolveTemplate looks up a template by exact locale, then language prefix, then "zh-CN" fallback.
func ResolveTemplate(ctx context.Context, store storage.Store, appID int64, code, locale string) (storage.Template, error) {
	candidates := []string{locale}
	if lang, _, ok := strings.Cut(locale, "-"); ok && lang != "" {
		candidates = append(candidates, lang)
	}
	candidates = append(candidates, "en-US", "zh-CN")

	var lastErr error
	for _, loc := range candidates {
		if loc == "" {
			continue
		}
		tpl, err := store.GetTemplate(ctx, appID, code, loc)
		if err == nil {
			return tpl, nil
		}
		lastErr = err
	}
	return storage.Template{}, lastErr
}

// IsInDND reports whether now falls inside the device's quiet hours in the device's IANA timezone (default UTC).
// Supports both daytime windows (e.g. 720..840) and overnight windows (e.g. 1320..480 for 22:00-08:00).
func IsInDND(dev storage.Device, now time.Time) bool {
	if dev.DNDStartMin == nil || dev.DNDEndMin == nil {
		return false
	}
	start := int(*dev.DNDStartMin)
	end := int(*dev.DNDEndMin)
	if start == end {
		return false
	}
	loc := loadTimezoneOrUTC(dev.Timezone)
	local := now.In(loc)
	curMin := local.Hour()*60 + local.Minute()
	if start < end {
		return curMin >= start && curMin < end
	}
	// Overnight window wraps past midnight.
	return curMin >= start || curMin < end
}

const maxTimezoneCacheEntries = 1024

var (
	tzLocCache  sync.Map
	tzCacheSize atomic.Int32
)

func loadTimezoneOrUTC(tz string) *time.Location {
	if tz == "" || tz == "UTC" {
		return time.UTC
	}
	if cached, ok := tzLocCache.Load(tz); ok {
		return cached.(*time.Location)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	if tzCacheSize.Load() < maxTimezoneCacheEntries {
		if _, loaded := tzLocCache.LoadOrStore(tz, loc); !loaded {
			tzCacheSize.Add(1)
		}
	}
	return loc
}

// FrequencyLimiter enforces per-user daily push caps computed in each user's local timezone.
type FrequencyLimiter interface {
	Allow(ctx context.Context, appID int64, userID, timezone string, capPerDay int, now time.Time) (bool, error)
}

type freqKey struct {
	appID  int64
	userID string
	day    string
}

// MemoryFrequencyLimiter enforces daily per-user caps in memory with periodic old-day eviction.
type MemoryFrequencyLimiter struct {
	mu        sync.Mutex
	counts    map[freqKey]int
	lastSweep time.Time
}

// NewMemoryFrequencyLimiter creates an empty MemoryFrequencyLimiter.
func NewMemoryFrequencyLimiter() *MemoryFrequencyLimiter {
	return &MemoryFrequencyLimiter{counts: make(map[freqKey]int)}
}

// Allow increments and checks the daily count for (appID, userID) in timezone.
func (m *MemoryFrequencyLimiter) Allow(_ context.Context, appID int64, userID, timezone string, capPerDay int, now time.Time) (bool, error) {
	if capPerDay <= 0 || userID == "" {
		return true, nil
	}
	day := now.In(loadTimezoneOrUTC(timezone)).Format("20060102")
	key := freqKey{appID: appID, userID: userID, day: day}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.counts) > 10000 || m.lastSweep.IsZero() || now.Sub(m.lastSweep) >= time.Hour {
		// 48h window safely preserves active local dates across UTC-12..UTC+14.
		cutoffDay := now.UTC().Add(-48 * time.Hour).Format("20060102")
		for k := range m.counts {
			if k.day < cutoffDay {
				delete(m.counts, k)
			}
		}
		m.lastSweep = now
	}
	if m.counts[key] >= capPerDay {
		return false, nil
	}
	m.counts[key]++
	return true, nil
}

// RedisFrequencyLimiter enforces daily per-user caps in Redis using np:freq:{app:uid}:YYYYMMDD.
type RedisFrequencyLimiter struct {
	client redis.UniversalClient
}

// NewRedisFrequencyLimiter creates a RedisFrequencyLimiter backed by client (standalone, Sentinel, or Cluster).
func NewRedisFrequencyLimiter(client redis.UniversalClient) *RedisFrequencyLimiter {
	return &RedisFrequencyLimiter{client: client}
}

// Allow atomically increments the user's daily counter in their timezone and checks capPerDay.
func (r *RedisFrequencyLimiter) Allow(ctx context.Context, appID int64, userID, timezone string, capPerDay int, now time.Time) (bool, error) {
	if capPerDay <= 0 || userID == "" {
		return true, nil
	}
	day := now.In(loadTimezoneOrUTC(timezone)).Format("20060102")
	key := fmt.Sprintf("np:freq:%d:%s:%s", appID, userID, day)

	n, err := r.client.Incr(ctx, key).Result()
	if err != nil {
		return false, fmt.Errorf("logic: incr freq key: %w", err)
	}
	if n == 1 {
		_ = r.client.Expire(ctx, key, 48*time.Hour).Err()
	}
	return int(n) <= capPerDay, nil
}

// Pacer smoothly limits broadcast dispatch throughput when rateLimitQPS > 0.
type Pacer struct {
	interval time.Duration
	last     time.Time
}

// NewPacer constructs a Pacer enforcing qps events/second (0 = unlimited).
func NewPacer(qps int) *Pacer {
	if qps <= 0 {
		return &Pacer{}
	}
	return &Pacer{interval: time.Second / time.Duration(qps)}
}

// Wait pauses until the next permitted slot or until ctx is canceled.
func (p *Pacer) Wait(ctx context.Context) error {
	if p.interval <= 0 {
		return nil
	}
	now := time.Now()
	if !p.last.IsZero() {
		wait := p.interval - now.Sub(p.last)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	p.last = time.Now()
	return nil
}
