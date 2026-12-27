package bus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestKafkaTopicNameAndPartitionKey(t *testing.T) {
	t.Parallel()

	if got := KafkaTopicName("neopush", LaneRealtime); got != "neopush.realtime" {
		t.Fatalf("got %q want neopush.realtime", got)
	}
	if got := KafkaTopicName("np", GatewayLane("gw-1")); got != "np.gw.gw-1" {
		t.Fatalf("got %q want np.gw.gw-1", got)
	}
	if got := KafkaDLQTopicName("np", LaneAnalytics); got != "np.analytics.dlq" {
		t.Fatalf("got %q want np.analytics.dlq", got)
	}
	if got := KafkaPartitionKey(Envelope{AppID: 9, UserID: "u1", DeviceID: "d1"}); !bytes.Equal(got, []byte("9:u1")) {
		t.Fatalf("partition key = %q, want 9:u1", got)
	}
	if got := KafkaPartitionKey(Envelope{AppID: 9, DeviceID: "d1"}); !bytes.Equal(got, []byte("9:d1")) {
		t.Fatalf("partition key = %q, want 9:d1", got)
	}
	if got := KafkaPartitionKey(Envelope{MsgID: 12345}); !bytes.Equal(got, []byte("12345")) {
		t.Fatalf("partition key = %q, want 12345", got)
	}
}

func TestKafkaConfigValidationAndOptionBuilders(t *testing.T) {
	t.Parallel()

	if _, err := NewKafkaBus(KafkaConfig{}); err == nil {
		t.Fatal("expected error for empty brokers")
	}
	if _, err := buildKafkaCompression("bogus"); err == nil {
		t.Fatal("expected error for invalid compression")
	}
	if _, err := buildKafkaCompression("zstd"); err != nil {
		t.Fatalf("zstd compression failed: %v", err)
	}
	if _, err := buildKafkaSASL("scram-sha-256", "user", ""); err == nil {
		t.Fatal("expected error for missing SASL password")
	}
	if _, err := buildKafkaSASL("scram-sha-512", "user", "pass"); err != nil {
		t.Fatalf("scram-sha-512 failed: %v", err)
	}
	if _, err := buildKafkaSASL("plain", "user", "pass"); err != nil {
		t.Fatalf("plain failed: %v", err)
	}
	if _, err := buildKafkaSASL("kerberos", "u", "p"); err == nil {
		t.Fatal("expected error for unsupported SASL mechanism")
	}
}

func TestKafkaHandleWithRetryDLQ(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Corrupt JSON goes straight to DLQ.
	var dlqReason string
	_ = handleWithRetryDLQ(ctx, []byte("{bad"), 3, time.Millisecond, func(context.Context, Envelope) error {
		t.Fatal("handler must not run for corrupt JSON")
		return nil
	}, func(_ context.Context, reason string, _ []byte) {
		dlqReason = reason
	})
	if dlqReason != "corrupt_json" {
		t.Fatalf("dlq reason = %q, want corrupt_json", dlqReason)
	}

	// Poison pill failing all retries goes to DLQ after maxRetries.
	raw, _ := json.Marshal(Envelope{Kind: "vendor_push", MsgID: 42})
	attempts := 0
	dlqReason = ""
	_ = handleWithRetryDLQ(ctx, raw, 3, time.Millisecond, func(context.Context, Envelope) error {
		attempts++
		return errors.New("boom")
	}, func(_ context.Context, reason string, _ []byte) {
		dlqReason = reason
	})
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if dlqReason == "" {
		t.Fatal("expected poison pill to be sent to DLQ")
	}

	// Transient failure succeeding on retry does NOT go to DLQ.
	attempts = 0
	dlqReason = ""
	_ = handleWithRetryDLQ(ctx, raw, 3, time.Millisecond, func(context.Context, Envelope) error {
		attempts++
		if attempts < 2 {
			return errors.New("transient")
		}
		return nil
	}, func(_ context.Context, reason string, _ []byte) {
		dlqReason = reason
	})
	if attempts != 2 || dlqReason != "" {
		t.Fatalf("unexpected retry outcome: attempts=%d dlq=%q", attempts, dlqReason)
	}
}
