// Package snowflake implements a monotonic 64-bit Snowflake ID generator.
package snowflake

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// epochMS is 2025-01-01T00:00:00Z in milliseconds.
	epochMS int64 = 1735689600000

	nodeBits     uint8 = 10
	sequenceBits uint8 = 12

	maxNodeID   int64 = (1 << nodeBits) - 1
	maxSequence int64 = (1 << sequenceBits) - 1

	nodeShift = sequenceBits
	timeShift = nodeBits + sequenceBits
)

var (
	// ErrInvalidNodeID indicates a node ID outside [0, 1023].
	ErrInvalidNodeID = errors.New("snowflake node id out of range")
)

// Generator produces strictly increasing 64-bit unique IDs safe for concurrent use.
type Generator struct {
	mu      sync.Mutex
	nodeID  int64
	lastMS  int64
	seq     int64
	nowFunc func() time.Time
}

// New creates a Snowflake ID generator for nodeID in [0, 1023].
func New(nodeID int64) (*Generator, error) {
	if nodeID < 0 || nodeID > maxNodeID {
		return nil, fmt.Errorf("%w: %d (valid 0..%d)", ErrInvalidNodeID, nodeID, maxNodeID)
	}
	return &Generator{
		nodeID:  nodeID,
		nowFunc: time.Now,
	}, nil
}

// NextID returns the next globally unique 64-bit Snowflake ID.
func (g *Generator) NextID() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()

	nowMS := g.nowFunc().UnixMilli()
	if nowMS < g.lastMS {
		// Clamp small clock skew to lastMS so IDs remain strictly monotonic.
		nowMS = g.lastMS
	}

	if nowMS == g.lastMS {
		g.seq = (g.seq + 1) & maxSequence
		if g.seq == 0 {
			for nowMS <= g.lastMS {
				time.Sleep(100 * time.Microsecond)
				nowMS = g.nowFunc().UnixMilli()
			}
		}
	} else {
		g.seq = 0
	}

	g.lastMS = nowMS
	return ((nowMS - epochMS) << timeShift) | (g.nodeID << nodeShift) | g.seq
}

// ExtractNodeID decodes the node ID component embedded in a Snowflake ID.
func ExtractNodeID(id int64) int64 {
	return (id >> nodeShift) & maxNodeID
}
