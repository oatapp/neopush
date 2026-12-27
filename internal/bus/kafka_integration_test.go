//go:build integration

package bus

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestKafkaBusRoundTripIntegration(t *testing.T) {
	rawBrokers := os.Getenv("NEOPUSH_TEST_KAFKA_BROKERS")
	if rawBrokers == "" {
		t.Skip("NEOPUSH_TEST_KAFKA_BROKERS not set")
	}
	brokers := strings.Split(rawBrokers, ",")
	prefix := fmt.Sprintf("neopush-it-%d", time.Now().UnixNano())

	kb, err := NewKafkaBus(KafkaConfig{
		Brokers:          brokers,
		TopicPrefix:      prefix,
		ClientID:         "neopush-it",
		AutoCreateTopics: true,
	})
	if err != nil {
		t.Fatalf("NewKafkaBus: %v", err)
	}
	defer kb.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	if err := kb.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	gotCh := make(chan Envelope, 1)
	consCtx, consCancel := context.WithCancel(ctx)
	defer consCancel()

	go func() {
		_ = kb.Consume(consCtx, LaneRealtime, prefix+"-grp", func(_ context.Context, env Envelope) error {
			gotCh <- env
			consCancel()
			return nil
		})
	}()

	if err := kb.Publish(ctx, LaneRealtime, Envelope{
		Kind:    "vendor_push",
		AppID:   1,
		MsgID:   999,
		UserID:  "u1",
		Payload: json.RawMessage(`{"title":"hi"}`),
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case env := <-gotCh:
		if env.MsgID != 999 || env.UserID != "u1" {
			t.Fatalf("unexpected envelope: %+v", env)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for Kafka round trip")
	}
}
