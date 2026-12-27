package nodeid

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestMemoryLeaserFixedCollisionAndCASRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	leaser := NewMemoryLeaser(5*time.Second, 20*time.Millisecond)
	l1, err := leaser.AcquireFixed(ctx, 10, "pod-a")
	if err != nil {
		t.Fatalf("AcquireFixed pod-a failed: %v", err)
	}
	if _, err := leaser.AcquireFixed(ctx, 10, "pod-b"); !errors.Is(err, ErrNodeIDInUse) {
		t.Fatalf("expected ErrNodeIDInUse for pod-b, got %v", err)
	}

	// Same owner may re-acquire immediately (fast restart).
	if _, err := leaser.AcquireFixed(ctx, 10, "pod-a"); err != nil {
		t.Fatalf("re-acquire by same owner failed: %v", err)
	}

	// Release frees the slot for pod-b.
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	l2, err := leaser.AcquireFixed(ctx, 10, "pod-b")
	if err != nil {
		t.Fatalf("AcquireFixed pod-b after release failed: %v", err)
	}
	_ = l2.Release(ctx)
}

func TestMemoryLeaserAutoUniqueAndLossCallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	leaser := NewMemoryLeaser(200*time.Millisecond, 20*time.Millisecond)
	seen := sync.Map{}
	var wg sync.WaitGroup
	leases := make([]*Lease, 16)
	errs := make([]error, 16)

	for i := range 16 {
		wg.Go(func() {
			l, err := leaser.AcquireAuto(ctx, fmt.Sprintf("pod-%d", i))
			leases[i] = l
			errs[i] = err
		})
	}
	wg.Wait()

	for i, l := range leases {
		if errs[i] != nil {
			t.Fatalf("pod-%d AcquireAuto failed: %v", i, errs[i])
		}
		if _, dup := seen.LoadOrStore(l.NodeID, true); dup {
			t.Fatalf("duplicate node id allocated: %d", l.NodeID)
		}
	}

	lost := make(chan error, 1)
	leases[0].StartRenew(ctx, func(err error) {
		lost <- err
	})
	leaser.ForceEvict(leases[0].NodeID)

	select {
	case err := <-lost:
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("expected ErrLeaseLost, got %v", err)
		}
		if leases[0].Healthy() {
			t.Fatalf("expected Healthy()=false after lease loss")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for lease loss callback")
	}

	for _, l := range leases {
		_ = l.Release(ctx)
	}
}
