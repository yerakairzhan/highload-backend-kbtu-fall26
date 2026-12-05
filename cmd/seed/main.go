// seed fills an empty database with the test data set, then exits. In
// Kubernetes it runs once as a Job, not in every pod.
package main

import (
	"context"

	"sis4/internal/backend/platform"
	"sis4/internal/backend/service"
	"sis4/internal/common/config"
	logger "sis4/internal/common/log"

	log "github.com/sirupsen/logrus"
)

func main() {
	cfg := config.GetBlogPlatformConfig()
	logger.InitLogger(cfg.Log.Level)
	if err := platform.ConnectDependencies(cfg); err != nil {
		log.Fatalf("Failed to connect PostgreSQL: %v", err)
	}
	if err := service.Seed(context.Background(), cfg.Seed); err != nil {
		log.Fatalf("Seeding failed: %v", err)
	}
	log.Infof("Seeded %d users, %d posts x %d comments", cfg.Seed.Users, cfg.Seed.Posts, cfg.Seed.CommentsPerPost)
}
