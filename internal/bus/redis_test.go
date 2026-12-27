package bus

import "testing"

func TestRedisStreamIDHelpers(t *testing.T) {
	t.Parallel()

	if compareStreamIDs("100-0", "100-1") >= 0 {
		t.Fatal("expected 100-0 < 100-1")
	}
	if compareStreamIDs("200-0", "199-99") <= 0 {
		t.Fatal("expected 200-0 > 199-99")
	}
	if compareStreamIDs("100-5", "100-5") != 0 {
		t.Fatal("expected 100-5 == 100-5")
	}
	if got := minStreamID([]string{"150-2", "120-9", "120-3", "200-0"}); got != "120-3" {
		t.Fatalf("minStreamID = %q, want 120-3", got)
	}
	if got := minStreamID(nil); got != "" {
		t.Fatalf("minStreamID(nil) = %q, want empty", got)
	}
}
