package events

import (
	"context"
	"time"

	"sis4/internal/common/config"
	"sis4/internal/pb"

	log "github.com/sirupsen/logrus"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
)

const maxBatch = 500

// ConsumeLikes reads the topic as one member of the consumer group and hands
// events to apply in batches. Delivery is at-least-once: offsets are
// committed only after apply has succeeded, so a crash in between replays the
// batch. apply must therefore be idempotent. It returns when ctx is done.
func ConsumeLikes(ctx context.Context, c config.KafkaConfig, apply func(ctx context.Context, batch []*pb.LikeEvent) error) error {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(c.Brokers...),
		kgo.ConsumerGroup(c.Group),
		kgo.ConsumeTopics(c.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
		kgo.AllowAutoTopicCreation(),
		kgo.FetchMaxWait(100*time.Millisecond),
	)
	if err != nil {
		return err
	}
	defer client.Close()

	for ctx.Err() == nil {
		fetches := client.PollRecords(ctx, maxBatch)
		if fetches.IsClientClosed() || ctx.Err() != nil {
			break
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			log.Warnf("Fetch %s[%d]: %v", topic, partition, err)
		})
		records := fetches.Records()
		if len(records) == 0 {
			continue
		}
		batch := make([]*pb.LikeEvent, 0, len(records))
		for _, r := range records {
			event := &pb.LikeEvent{}
			if err := proto.Unmarshal(r.Value, event); err != nil {
				// A message that can never be decoded would block its partition
				// forever if retried, so it is logged and skipped.
				log.Errorf("Skipping undecodable event at %s[%d]@%d: %v", r.Topic, r.Partition, r.Offset, err)
				continue
			}
			batch = append(batch, event)
		}
		// Retry the same batch until the database takes it: skipping it would
		// lose likes, and the offsets are not committed yet.
		for backoff := 100 * time.Millisecond; ; backoff = min(2*backoff, 5*time.Second) {
			if err = apply(ctx, batch); err == nil {
				break
			}
			log.Warnf("Applying %d like events failed, retrying in %v: %v", len(batch), backoff, err)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil
			}
		}
		if err = client.CommitRecords(ctx, records...); err != nil {
			log.Warnf("Offset commit failed (the batch will be replayed): %v", err)
		}
	}
	return nil
}
