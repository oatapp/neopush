package snowflake

import (
	"errors"
	"sync"
	"testing"
)

func TestGeneratorUniquenessAndMonotonicity(t *testing.T) {
	t.Parallel()

	gen, err := New(42)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	var prev int64
	for range 5000 {
		id := gen.NextID()
		if id <= prev {
			t.Fatalf("non-monotonic id: %d <= %d", id, prev)
		}
		if gotNode := ExtractNodeID(id); gotNode != 42 {
			t.Fatalf("ExtractNodeID = %d, want 42", gotNode)
		}
		prev = id
	}
}

func TestGeneratorConcurrentUniqueness(t *testing.T) {
	t.Parallel()

	gen, err := New(7)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	const workers = 8
	const perWorker = 1000
	results := make(chan int64, workers*perWorker)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range perWorker {
				results <- gen.NextID()
			}
		})
	}
	wg.Wait()
	close(results)

	seen := make(map[int64]struct{}, workers*perWorker)
	for id := range results {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate snowflake id generated: %d", id)
		}
		seen[id] = struct{}{}
	}
}

func TestGeneratorInvalidNodeID(t *testing.T) {
	t.Parallel()

	for _, id := range []int64{-1, 1024, 9999} {
		if _, err := New(id); !errors.Is(err, ErrInvalidNodeID) {
			t.Fatalf("New(%d) error = %v, want ErrInvalidNodeID", id, err)
		}
	}
}
