package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"sis4/internal/common/config"
	"sis4/internal/pb"
	"sis4/internal/repository/database"

	"golang.org/x/crypto/bcrypt"
)

const (
	seedPostBodyBytes = 10_000 // SIS #1: an average post is ~10 KB of markdown
	seedCommentBytes  = 300
)

var seedWords = strings.Fields(`the a of to and in is that for on with as by it this be are from at or an
was which can not we our you your if but all will one has more about when there their so they
database index query cache latency throughput replica primary shard partition transaction commit
lock isolation snapshot vacuum backup failover leader follower quorum consensus raft clock event
queue topic offset consumer producer broker stream batch window retry timeout deadline backoff
jitter circuit breaker bulkhead limiter token bucket gateway proxy balancer service pod container
cluster node region zone network packet socket handshake protocol frame header payload encoding
schema field message request response client server thread goroutine channel mutex atomic memory`)

var seedTags = []string{"go", "grpc", "postgres", "redis", "kafka", "kubernetes", "caching",
	"latency", "scaling", "sharding", "replication", "http2", "protobuf", "observability",
	"testing", "security", "networking", "databases", "design", "career"}

func seedText(r *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			if r.IntN(12) == 0 {
				b.WriteString(".\n\n")
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(seedWords[r.IntN(len(seedWords))])
	}
	return b.String()[:n]
}

// SeedUsername is the name of the i-th seeded user (1-based); they all share
// cfg.UserPassword, so the load generator can log in as any of them.
func SeedUsername(i int) string {
	return fmt.Sprintf("user_%04d", i)
}

// Seed fills an empty database from a fixed RNG seed, so every run reads the
// same data. It bulk-loads with COPY: seeding is not user traffic. Running it
// again is a no-op.
func Seed(ctx context.Context, cfg config.SeedConfig) error {
	if empty, err := database.IsEmpty(ctx, "users"); err != nil || !empty {
		return err
	}
	r := rand.New(rand.NewPCG(42, 2026))
	now := time.Now()
	// One bcrypt hash for everyone: hashing per user would make seeding slow.
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.UserPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	type user struct {
		id   uint64
		name string
	}
	users := make([]user, max(1, cfg.Users))
	userRows := make([][]any, len(users))
	for i := range users {
		users[i] = user{database.NextId(), SeedUsername(i + 1)}
		userRows[i] = []any{users[i].id, users[i].name, hash, now, now}
	}
	err = database.CopyFrom(ctx, "users", []string{"id", "username", "password_hash", "created_at", "updated_at"}, userRows)
	if err != nil {
		return err
	}
	pickUser := func() user { return users[r.IntN(len(users))] }

	var posts, tagRows, comments [][]any
	flush := func() error {
		err := errors.Join(
			database.CopyFrom(ctx, "posts", []string{"id", "author_id", "author_name", "title", "body", "tags",
				"status", "comment_count", "created_at", "updated_at"}, posts),
			database.CopyFrom(ctx, "post_tags", []string{"tag", "post_id"}, tagRows),
			database.CopyFrom(ctx, "comments", []string{"id", "post_id", "parent_id", "author_id", "author_name",
				"body", "created_at", "updated_at"}, comments),
		)
		posts, tagRows, comments = posts[:0], tagRows[:0], comments[:0]
		return err
	}
	for i := range cfg.Posts {
		tags := make([]string, 0, 3)
		for len(tags) < 3 {
			if t := seedTags[r.IntN(len(seedTags))]; !containsTag(tags, t) {
				tags = append(tags, t)
			}
		}
		title := strings.TrimSpace(seedText(r, 40+r.IntN(40)))
		author, postId := pickUser(), database.NextId()
		posts = append(posts, []any{postId, author.id, author.name, title,
			"# " + title + "\n\n" + seedText(r, seedPostBodyBytes), tags,
			int32(pb.PostStatus_POST_STATUS_PUBLISHED), cfg.CommentsPerPost, now, now})
		for _, t := range tags {
			tagRows = append(tagRows, []any{t, postId})
		}
		var topLevel []uint64
		for range cfg.CommentsPerPost {
			var parent *uint64
			if len(topLevel) > 0 && r.IntN(5) == 0 { // ~20 % are replies
				p := topLevel[r.IntN(len(topLevel))]
				parent = &p
			}
			commenter, id := pickUser(), database.NextId()
			comments = append(comments, []any{id, postId, parent, commenter.id, commenter.name,
				seedText(r, seedCommentBytes), now, now})
			if parent == nil {
				topLevel = append(topLevel, id)
			}
		}
		if (i+1)%500 == 0 || i+1 == cfg.Posts {
			if err = flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

func containsTag(tags []string, t string) bool {
	for _, x := range tags {
		if x == t {
			return true
		}
	}
	return false
}
