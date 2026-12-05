package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"

	"sis4/internal/cache"
	"sis4/internal/cloud/storage"
	"sis4/internal/common/config"
	"sis4/internal/common/errs"
	"sis4/internal/events"
	"sis4/internal/pb"
	"sis4/internal/repository"
	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	"github.com/samber/mo"
	log "github.com/sirupsen/logrus"
)

const (
	maxTitleLen = 200
	maxBodyLen  = 100_000
	maxTags     = 5
)

type PostService struct{}

var (
	postServiceInstance *PostService
	postServiceOnce     sync.Once
)

func NewPostService() *PostService {
	postServiceOnce.Do(func() {
		postServiceInstance = &PostService{}
	})
	return postServiceInstance
}

func validatePost(title, body string, tags []string) error {
	if title == "" || len(title) > maxTitleLen {
		return errs.ErrInvalidValue.AddErrf("title must be 1-%d bytes", maxTitleLen)
	}
	if len(body) > maxBodyLen {
		return errs.ErrInvalidValue.AddErrf("body must be at most %d bytes", maxBodyLen)
	}
	if len(tags) > maxTags {
		return errs.ErrInvalidValue.AddErrf("at most %d tags", maxTags)
	}
	return nil
}

// CreatePost publishes a post. With an idempotency key, a retry of the same
// request returns the post the first attempt created instead of a second one:
// the database's unique constraint decides, so a retry racing the original
// cannot slip past it.
func (s *PostService) CreatePost(ctx context.Context, req *pb.PostCreate) (*pb.Post, error) {
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = validatePost(req.GetTitle(), req.GetBody(), req.GetTags()); err != nil {
		return nil, err
	}
	post, created, err := repository.Post().Create(ctx, &models.Post{
		AuthorId:   user.Id,
		AuthorName: user.Name(),
		Title:      req.GetTitle(),
		Body:       req.GetBody(),
		Tags:       slices.Clone(req.GetTags()),
		Status:     pb.PostStatus_POST_STATUS_PUBLISHED,
		Version:    1,
	}, req.GetIdempotencyKey())
	if err != nil {
		log.WithContext(ctx).Warnf("Error creating post: %v", err)
		return nil, err
	}
	// The same key with a different payload is a client bug, not a retry.
	if !created && (post.Title != req.GetTitle() || post.Body != req.GetBody() || !slices.Equal(post.Tags, req.GetTags())) {
		return nil, errs.ErrIdempotencyKeyReused.AddErrf("key %q", req.GetIdempotencyKey())
	}
	return post.ToProto(), nil
}

func postKey(id uint64) string { return "post:" + strconv.FormatUint(id, 10) }

// GetPost is the hottest read, so it goes through the cache: Redis first,
// PostgreSQL on a miss. Counters in a cached post may lag by the TTL.
func (s *PostService) GetPost(ctx context.Context, id uint64) (*pb.Post, error) {
	ttl := config.GetBlogPlatformConfig().Cache.PostTTL
	return cache.Fetch(ctx, postKey(id), ttl, func() *pb.Post { return &pb.Post{} },
		func(ctx context.Context) (*pb.Post, error) {
			result := repository.Post().FindById(ctx, id)
			if result.IsError() {
				return nil, result.Error()
			}
			post := result.MustGet()
			if post.Status == pb.PostStatus_POST_STATUS_DELETED {
				return nil, errs.ErrNotFound.AddErrf("post %d", id)
			}
			return post.ToProto(), nil
		})
}

// UpdatePost is an optimistic-lock write: it applies only if the caller saw
// the current version, so a concurrent edit is reported, never overwritten.
func (s *PostService) UpdatePost(ctx context.Context, req *pb.PostUpdate) (*pb.Post, error) {
	user, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	if err = validatePost(req.GetTitle(), req.GetBody(), nil); err != nil {
		return nil, err
	}
	result := repository.Post().Update(ctx, req.GetId(), func(p *models.Post) error {
		switch {
		case p.Status == pb.PostStatus_POST_STATUS_DELETED:
			return errs.ErrNotFound.AddErrf("post %d", req.GetId())
		case p.AuthorId != user.Id:
			return errs.ErrPermissionDenied.AddErrf("post %d belongs to another author", p.Id)
		case p.Version != req.GetVersion():
			return errs.ErrVersionConflict.AddErrf("post %d is at version %d, not %d", p.Id, p.Version, req.GetVersion())
		}
		p.Title, p.Body, p.Version = req.GetTitle(), req.GetBody(), p.Version+1
		return nil
	})
	if result.IsError() {
		return nil, result.Error()
	}
	cache.Delete(ctx, postKey(req.GetId()))
	return result.MustGet().ToProto(), nil
}

// DeletePost is a soft delete; deleting twice is not an error, so the call is
// safe to retry.
func (s *PostService) DeletePost(ctx context.Context, id uint64) error {
	user, err := requireUser(ctx)
	if err != nil {
		return err
	}
	result := repository.Post().Update(ctx, id, func(p *models.Post) error {
		if p.AuthorId != user.Id {
			return errs.ErrPermissionDenied.AddErrf("post %d belongs to another author", p.Id)
		}
		p.Status = pb.PostStatus_POST_STATUS_DELETED
		return nil
	})
	cache.Delete(ctx, postKey(id), commentsKey(id))
	return result.Error()
}

// ListPosts pages through published posts newest first, optionally by author
// or tag. Bodies are cut to an excerpt.
func (s *PostService) ListPosts(ctx context.Context, req *pb.PostListRequest) (*pb.PostList, error) {
	cursor, err := parseCursor(req.GetCursor())
	if err != nil {
		return nil, err
	}
	limit := pageLimit(req.GetLimit())
	posts, err := repository.Post().List(ctx, req.GetAuthorId(), req.GetTag(), cursor, limit)
	if err != nil {
		return nil, err
	}
	out := &pb.PostList{Posts: make([]*pb.Post, len(posts))}
	for i := range posts {
		out.Posts[i] = posts[i].ToProto()
	}
	if len(posts) > 0 {
		out.NextCursor = nextCursor(posts[len(posts)-1].Id, len(posts), limit)
	}
	return out, nil
}

// LikePost is idempotent by construction: the (post, user) pair is the key, so
// a double click or a retry changes nothing the second time.
func (s *PostService) LikePost(ctx context.Context, postId uint64) error {
	return s.setLike(ctx, postId, true)
}

func (s *PostService) UnlikePost(ctx context.Context, postId uint64) error {
	return s.setLike(ctx, postId, false)
}

// setLike has two modes. Asynchronous (Kafka on): publish an event and
// return; the like worker writes it to PostgreSQL, so a burst of likes queues
// up in Kafka instead of hitting the database. Synchronous (Kafka off): write
// the like row and the counter in one transaction.
func (s *PostService) setLike(ctx context.Context, postId uint64, like bool) error {
	user, err := requireUser(ctx)
	if err != nil {
		return err
	}
	if _, err = s.GetPost(ctx, postId); err != nil {
		return err
	}
	if events.ProducerEnabled() {
		return events.PublishLike(ctx, postId, user.Id, like)
	}
	return s.ApplyLikes(ctx, []*pb.LikeEvent{{PostId: &postId, UserId: &user.Id, Liked: &like}})
}

// ApplyLikes writes a batch of like events in one transaction. It is
// idempotent: the (post, user) primary key turns a repeated like into a
// no-op, and the counter moves only when a row really changed. That is what
// makes Kafka's at-least-once delivery safe: a replayed batch changes nothing.
func (s *PostService) ApplyLikes(ctx context.Context, batch []*pb.LikeEvent) error {
	deltas := make(map[uint64]int64)
	err := database.Transactional(ctx, func(ctx context.Context) error {
		for _, e := range batch {
			var changed mo.Result[bool]
			if e.GetLiked() {
				changed = repository.Like().Add(ctx, e.GetPostId(), e.GetUserId())
			} else {
				changed = repository.Like().Remove(ctx, e.GetPostId(), e.GetUserId())
			}
			if changed.IsError() {
				return changed.Error()
			}
			if changed.MustGet() {
				if e.GetLiked() {
					deltas[e.GetPostId()]++
				} else {
					deltas[e.GetPostId()]--
				}
			}
		}
		// Posts are updated in id order, so two transactions touching the same
		// posts cannot deadlock.
		for _, id := range slices.Sorted(maps.Keys(deltas)) {
			if deltas[id] == 0 {
				continue
			}
			if err := repository.Post().AddCounts(ctx, id, deltas[id], 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(deltas))
	for id, d := range deltas {
		if d != 0 {
			keys = append(keys, postKey(id))
		}
	}
	cache.Delete(ctx, keys...)
	return nil
}

var imageExtensions = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}

// GetUploadUrl returns a presigned upload the client sends the image to
// directly (the bytes never pass through this service), and the public URL
// the post body links to.
func (s *PostService) GetUploadUrl(ctx context.Context, req *pb.UploadUrlRequest) (*pb.UploadUrl, error) {
	user, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	ext, ok := imageExtensions[req.GetContentType()]
	if !ok {
		return nil, errs.ErrInvalidValue.AddErrf("unsupported content type %q", req.GetContentType())
	}
	store := storage.Get()
	if store == nil {
		return nil, errs.ErrUnavailable.AddErrf("object storage is not configured")
	}
	key := fmt.Sprintf("%d/%d.%s", user.Id, database.NextId(), ext)
	s3cfg := config.GetBlogPlatformConfig().S3
	upload, imageUrl, err := store.PresignUpload(ctx, key, req.GetContentType(), s3cfg.MaxUploadBytes, s3cfg.PresignTTL)
	if err != nil {
		return nil, errs.ErrUnavailable.AddErrf("presign: %v", err)
	}
	return &pb.UploadUrl{UploadUrl: &upload.URL, ImageUrl: &imageUrl, FormFields: upload.Fields}, nil
}
