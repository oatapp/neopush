package bus

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

const (
	defaultKafkaTopicPrefix = "neopush"
	defaultKafkaMaxRetries  = 5
	defaultKafkaBaseBackoff = 100 * time.Millisecond
)

// KafkaConfig configures the franz-go KafkaBus implementation.
type KafkaConfig struct {
	Brokers          []string
	TopicPrefix      string
	ClientID         string
	SASLMechanism    string // "" | "plain" | "scram-sha-256" | "scram-sha-512"
	SASLUsername     string
	SASLPassword     string
	TLSConfig        *tls.Config
	Compression      string // "" | "none" | "zstd" | "lz4" | "snappy" | "gzip"
	AutoCreateTopics bool
	MaxRetries       int
	BaseBackoff      time.Duration
	OnDLQ            func(lane Lane)
}

// KafkaTopicName sanitizes a bus Lane into a valid Kafka topic name: "<prefix>.<sanitized_lane>".
func KafkaTopicName(prefix string, lane Lane) string {
	p := strings.Trim(strings.TrimSpace(prefix), ".")
	if p == "" {
		p = defaultKafkaTopicPrefix
	}
	var b strings.Builder
	b.Grow(len(p) + 1 + len(lane))
	b.WriteString(p)
	b.WriteByte('.')
	for _, r := range string(lane) {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('.')
		}
	}
	return b.String()
}

// KafkaDLQTopicName returns the dead-letter topic name associated with lane.
func KafkaDLQTopicName(prefix string, lane Lane) string {
	return KafkaTopicName(prefix, lane) + ".dlq"
}

// KafkaPartitionKey derives a deterministic ordering key for env.
func KafkaPartitionKey(env Envelope) []byte {
	switch {
	case env.UserID != "":
		return []byte(fmt.Sprintf("%d:%s", env.AppID, env.UserID))
	case env.DeviceID != "":
		return []byte(fmt.Sprintf("%d:%s", env.AppID, env.DeviceID))
	case env.MsgID != 0:
		return []byte(strconv.FormatInt(env.MsgID, 10))
	case env.TaskID != 0:
		return []byte(strconv.FormatInt(env.TaskID, 10))
	default:
		return nil
	}
}

func buildKafkaCompression(name string) (kgo.CompressionCodec, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "zstd":
		return kgo.ZstdCompression(), nil
	case "none":
		return kgo.NoCompression(), nil
	case "lz4":
		return kgo.Lz4Compression(), nil
	case "snappy":
		return kgo.SnappyCompression(), nil
	case "gzip":
		return kgo.GzipCompression(), nil
	default:
		return kgo.CompressionCodec{}, fmt.Errorf("bus: unsupported kafka compression %q", name)
	}
}

func buildKafkaSASL(mechanism, username, password string) (sasl.Mechanism, error) {
	switch strings.ToLower(strings.TrimSpace(mechanism)) {
	case "":
		return nil, nil
	case "plain":
		if username == "" || password == "" {
			return nil, errors.New("bus: kafka plain SASL requires username and password")
		}
		return plain.Auth{User: username, Pass: password}.AsMechanism(), nil
	case "scram-sha-256":
		if username == "" || password == "" {
			return nil, errors.New("bus: kafka scram-sha-256 SASL requires username and password")
		}
		return scram.Auth{User: username, Pass: password}.AsSha256Mechanism(), nil
	case "scram-sha-512":
		if username == "" || password == "" {
			return nil, errors.New("bus: kafka scram-sha-512 SASL requires username and password")
		}
		return scram.Auth{User: username, Pass: password}.AsSha512Mechanism(), nil
	default:
		return nil, fmt.Errorf("bus: unsupported kafka SASL mechanism %q", mechanism)
	}
}

func buildKafkaBaseOpts(cfg KafkaConfig) ([]kgo.Opt, error) {
	if len(cfg.Brokers) == 0 {
		return nil, errors.New("bus: kafka brokers must not be empty")
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
	}
	if cfg.ClientID != "" {
		opts = append(opts, kgo.ClientID(cfg.ClientID))
	}
	if cfg.TLSConfig != nil {
		opts = append(opts, kgo.DialTLSConfig(cfg.TLSConfig))
	}
	mech, err := buildKafkaSASL(cfg.SASLMechanism, cfg.SASLUsername, cfg.SASLPassword)
	if err != nil {
		return nil, err
	}
	if mech != nil {
		opts = append(opts, kgo.SASL(mech))
	}
	if cfg.AutoCreateTopics {
		opts = append(opts, kgo.AllowAutoTopicCreation())
	}
	return opts, nil
}

// KafkaBus implements Queue and HealthChecker backed by Apache Kafka using franz-go.
type KafkaBus struct {
	cfg         KafkaConfig
	baseOpts    []kgo.Opt
	producer    *kgo.Client
	maxRetries  int
	baseBackoff time.Duration

	mu        sync.Mutex
	consumers []*kgo.Client
	closed    bool
	closeOnce sync.Once
}

// NewKafkaBus validates cfg and initializes a Kafka producer client.
func NewKafkaBus(cfg KafkaConfig) (*KafkaBus, error) {
	baseOpts, err := buildKafkaBaseOpts(cfg)
	if err != nil {
		return nil, err
	}
	codec, err := buildKafkaCompression(cfg.Compression)
	if err != nil {
		return nil, err
	}
	if cfg.TopicPrefix == "" {
		cfg.TopicPrefix = defaultKafkaTopicPrefix
	}
	maxRetries := cfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = defaultKafkaMaxRetries
	}
	baseBackoff := cfg.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = defaultKafkaBaseBackoff
	}

	prodOpts := append([]kgo.Opt(nil), baseOpts...)
	prodOpts = append(prodOpts,
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerBatchCompression(codec),
	)
	producer, err := kgo.NewClient(prodOpts...)
	if err != nil {
		return nil, fmt.Errorf("bus: init kafka producer: %w", err)
	}

	return &KafkaBus{
		cfg:         cfg,
		baseOpts:    baseOpts,
		producer:    producer,
		maxRetries:  maxRetries,
		baseBackoff: baseBackoff,
	}, nil
}

// Ping verifies broker connectivity for readiness probes.
func (k *KafkaBus) Ping(ctx context.Context) error {
	return k.producer.Ping(ctx)
}

// Publish synchronously produces env to the Kafka topic corresponding to lane with all-ISR acks.
func (k *KafkaBus) Publish(ctx context.Context, lane Lane, env Envelope) error {
	if env.CreatedAt.IsZero() {
		env.CreatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("bus: marshal envelope: %w", err)
	}
	rec := &kgo.Record{
		Topic: KafkaTopicName(k.cfg.TopicPrefix, lane),
		Key:   KafkaPartitionKey(env),
		Value: raw,
		Headers: []kgo.RecordHeader{
			{Key: "kind", Value: []byte(env.Kind)},
			{Key: "app_id", Value: []byte(strconv.FormatInt(env.AppID, 10))},
			{Key: "msg_id", Value: []byte(strconv.FormatInt(env.MsgID, 10))},
			{Key: "lane", Value: []byte(lane)},
		},
	}
	if err := k.producer.ProduceSync(ctx, rec).FirstErr(); err != nil {
		return fmt.Errorf("bus: kafka produce %s: %w", lane, err)
	}
	return nil
}

// Consume joins consumer group for lane's topic, commits offsets only after handling (or DLQ),
// and uses bounded exponential retries so poison pills never block a partition indefinitely.
func (k *KafkaBus) Consume(ctx context.Context, lane Lane, group string, handler Handler) error {
	topic := KafkaTopicName(k.cfg.TopicPrefix, lane)
	if group == "" {
		group = "neopush-workers"
	}

	consOpts := append([]kgo.Opt(nil), k.baseOpts...)
	consOpts = append(consOpts,
		kgo.ConsumeTopics(topic),
		kgo.ConsumerGroup(group),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.Balancers(kgo.CooperativeStickyBalancer()),
	)
	consumer, err := kgo.NewClient(consOpts...)
	if err != nil {
		return fmt.Errorf("bus: init kafka consumer (%s/%s): %w", lane, group, err)
	}

	k.mu.Lock()
	if k.closed {
		k.mu.Unlock()
		consumer.Close()
		return errors.New("bus: kafka bus closed")
	}
	k.consumers = append(k.consumers, consumer)
	k.mu.Unlock()

	defer func() {
		k.removeConsumer(consumer)
		consumer.Close()
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fetches := consumer.PollFetches(ctx)
		if fetches.IsClientClosed() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, fe := range fetches.Errors() {
			slog.WarnContext(ctx, "bus kafka fetch error", "topic", fe.Topic, "partition", fe.Partition, "error", fe.Err)
		}

		fetches.EachRecord(func(rec *kgo.Record) {
			if ctx.Err() != nil {
				return
			}
			k.processRecord(ctx, lane, topic, consumer, rec, handler)
		})
		consumer.AllowRebalance()
	}
}

func (k *KafkaBus) processRecord(ctx context.Context, lane Lane, topic string, consumer *kgo.Client, rec *kgo.Record, handler Handler) {
	if err := handleWithRetryDLQ(ctx, rec.Value, k.maxRetries, k.baseBackoff,
		func(c context.Context, env Envelope) error {
			env.ID = fmt.Sprintf("%s-%d-%d", rec.Topic, rec.Partition, rec.Offset)
			return handler(c, env)
		},
		func(c context.Context, reason string, raw []byte) {
			k.publishDLQ(c, lane, topic, rec, reason, raw)
		},
	); err != nil && ctx.Err() != nil {
		return
	}
	commitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := consumer.CommitRecords(commitCtx, rec); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "bus kafka commit offset failed", "topic", topic, "partition", rec.Partition, "offset", rec.Offset, "error", err)
	}
	cancel()
}

func handleWithRetryDLQ(
	ctx context.Context,
	raw []byte,
	maxRetries int,
	baseBackoff time.Duration,
	handler Handler,
	dlq func(ctx context.Context, reason string, raw []byte),
) error {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if dlq != nil {
			dlq(ctx, "corrupt_json", raw)
		}
		return nil
	}
	if maxRetries <= 0 {
		maxRetries = 1
	}
	backoff := baseBackoff
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if err := handler(ctx, env); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt < maxRetries && backoff > 0 {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			backoff *= 2
		}
	}
	if dlq != nil {
		dlq(ctx, fmt.Sprintf("max_retries_exceeded: %v", lastErr), raw)
	}
	return nil
}

func (k *KafkaBus) publishDLQ(ctx context.Context, lane Lane, origTopic string, origRec *kgo.Record, reason string, raw []byte) {
	dlqTopic := origTopic + ".dlq"
	dlqRec := &kgo.Record{
		Topic: dlqTopic,
		Key:   origRec.Key,
		Value: raw,
		Headers: []kgo.RecordHeader{
			{Key: "orig_topic", Value: []byte(origTopic)},
			{Key: "orig_partition", Value: []byte(strconv.FormatInt(int64(origRec.Partition), 10))},
			{Key: "orig_offset", Value: []byte(strconv.FormatInt(origRec.Offset, 10))},
			{Key: "reason", Value: []byte(reason)},
		},
	}
	pubCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := k.producer.ProduceSync(pubCtx, dlqRec).FirstErr(); err != nil {
		slog.ErrorContext(ctx, "bus kafka publish DLQ failed", "dlq_topic", dlqTopic, "reason", reason, "error", err)
		return
	}
	if k.cfg.OnDLQ != nil {
		k.cfg.OnDLQ(lane)
	}
	slog.WarnContext(ctx, "bus kafka record moved to DLQ", "dlq_topic", dlqTopic, "reason", reason)
}

func (k *KafkaBus) removeConsumer(target *kgo.Client) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for i, c := range k.consumers {
		if c == target {
			k.consumers = append(k.consumers[:i], k.consumers[i+1:]...)
			return
		}
	}
}

// Close shuts down all active consumers and the shared Kafka producer.
func (k *KafkaBus) Close() error {
	k.closeOnce.Do(func() {
		k.mu.Lock()
		k.closed = true
		cons := append([]*kgo.Client(nil), k.consumers...)
		k.consumers = nil
		k.mu.Unlock()
		for _, c := range cons {
			c.Close()
		}
		k.producer.Close()
	})
	return nil
}
