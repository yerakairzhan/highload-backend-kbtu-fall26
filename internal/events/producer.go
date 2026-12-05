// Package events moves likes through Kafka: the API publishes a LikeEvent and
// returns; the like worker applies events to PostgreSQL in batches.
package events

import (
	"context"
	"strconv"

	"sis4/internal/common/config"
	"sis4/internal/common/errs"
	"sis4/internal/common/resilience"
	"sis4/internal/pb"

	"github.com/sony/gobreaker/v2"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
)

var (
	producer *kgo.Client
	cfg      config.KafkaConfig
	breaker  *gobreaker.CircuitBreaker[any]
)

// ConnectProducer configures the producer. franz-go's defaults are the safe
// ones: acks=all and an idempotent producer, so its own retries cannot write
// an event twice.
func ConnectProducer(c config.KafkaConfig) error {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(c.Brokers...),
		kgo.DefaultProduceTopic(c.Topic),
		kgo.AllowAutoTopicCreation(),
		kgo.ProducerLinger(0),
	)
	if err != nil {
		return err
	}
	producer, cfg, breaker = client, c, resilience.NewBreaker("kafka")
	return nil
}

func ProducerEnabled() bool { return producer != nil }

func CloseProducer() {
	if producer != nil {
		producer.Close()
	}
}

// PublishLike returns once the broker has stored the event. Kafka is the only
// thing the request writes, so there is no second write that could disagree
// with it. If the broker is down the breaker fails the call at once with
// UNAVAILABLE; a like is idempotent, so the client simply retries.
func PublishLike(ctx context.Context, postId, userId uint64, liked bool) error {
	value, err := proto.Marshal(&pb.LikeEvent{PostId: &postId, UserId: &userId, Liked: &liked})
	if err != nil {
		return err
	}
	record := &kgo.Record{Key: []byte(strconv.FormatUint(postId, 10)), Value: value}
	_, err = breaker.Execute(func() (any, error) {
		ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
		return nil, producer.ProduceSync(ctx, record).FirstErr()
	})
	if err != nil {
		return errs.ErrUnavailable.AddErrf("event queue: %v", err)
	}
	return nil
}
