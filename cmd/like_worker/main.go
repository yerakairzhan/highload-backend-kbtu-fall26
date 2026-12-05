// like_worker applies like events from Kafka to PostgreSQL. Run more replicas
// (up to the number of partitions) to apply them faster.
package main

import (
	"context"
	"os/signal"
	"syscall"

	"sis4/internal/backend/platform"
	"sis4/internal/backend/service"
	"sis4/internal/common/config"
	logger "sis4/internal/common/log"
	"sis4/internal/events"
	"sis4/internal/repository/database"

	log "github.com/sirupsen/logrus"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.GetBlogPlatformConfig()
	logger.InitLogger(cfg.Log.Level)
	if err := platform.ConnectDependencies(cfg); err != nil {
		log.Fatalf("Failed to connect PostgreSQL: %v", err)
	}
	defer database.Close()

	log.Infof("Consuming %q as group %q", cfg.Kafka.Topic, cfg.Kafka.Group)
	if err := events.ConsumeLikes(ctx, cfg.Kafka, service.NewPostService().ApplyLikes); err != nil {
		log.Fatalf("Consumer failed: %v", err)
	}
	log.Infof("Shutdown complete.")
}
