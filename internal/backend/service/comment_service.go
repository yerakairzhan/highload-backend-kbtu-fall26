package service

import (
	"context"
	"strconv"
	"sync"

	"sis4/internal/cache"
	"sis4/internal/common/config"
	"sis4/internal/common/errs"
	"sis4/internal/pb"
	"sis4/internal/repository"
	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	log "github.com/sirupsen/logrus"
)

const maxCommentLen = 10_000

type CommentService struct{}

var (
	commentServiceInstance *CommentService
	commentServiceOnce     sync.Once
)

func NewCommentService() *CommentService {
	commentServiceOnce.Do(func() {
		commentServiceInstance = &CommentService{}
	})
	return commentServiceInstance
}

// CreateComment adds a comment or a reply. A reply's parent must belong to the
// same post. With an idempotency key, a retry returns the first comment.
func (s *CommentService) CreateComment(ctx context.Context, req *pb.CommentCreate) (*pb.Comment, error) {
	user, err := currentUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetBody() == "" || len(req.GetBody()) > maxCommentLen {
		return nil, errs.ErrInvalidValue.AddErrf("body must be 1-%d bytes", maxCommentLen)
	}
	if _, err = NewPostService().GetPost(ctx, req.GetPostId()); err != nil {
		return nil, err
	}
	var comment *models.Comment
	err = database.Transactional(ctx, func(ctx context.Context) error {
		if req.ParentId != nil {
			parent := repository.Comment().FindById(ctx, req.GetParentId())
			if parent.IsError() || parent.MustGet().PostId != req.GetPostId() {
				return errs.ErrInvalidValue.AddErrf("parent %d is not a comment on post %d", req.GetParentId(), req.GetPostId())
			}
		}
		var created bool
		var err error
		comment, created, err = repository.Comment().Create(ctx, &models.Comment{
			PostId:     req.GetPostId(),
			ParentId:   req.ParentId,
			AuthorId:   user.Id,
			AuthorName: user.Name(),
			Body:       req.GetBody(),
		}, req.GetIdempotencyKey())
		if err != nil {
			return err
		}
		if !created { // a retry: the first attempt already counted it
			if comment.PostId != req.GetPostId() || comment.Body != req.GetBody() || !equalIds(comment.ParentId, req.ParentId) {
				return errs.ErrIdempotencyKeyReused.AddErrf("key %q", req.GetIdempotencyKey())
			}
			return nil
		}
		return repository.Post().AddCounts(ctx, req.GetPostId(), 0, 1)
	})
	if err != nil {
		log.WithContext(ctx).Warnf("Error creating comment on post %d: %v", req.GetPostId(), err)
		return nil, err
	}
	cache.Delete(ctx, commentsKey(req.GetPostId()), postKey(req.GetPostId()))
	return comment.ToProto(), nil
}

func equalIds(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func commentsKey(postId uint64) string { return "comments:" + strconv.FormatUint(postId, 10) }

// ListComments returns a post's comments oldest first (a thread reads top
// down); the client nests replies by parent_id.
func (s *CommentService) ListComments(ctx context.Context, req *pb.CommentListRequest) (*pb.CommentList, error) {
	cursor, err := parseCursor(req.GetCursor())
	if err != nil {
		return nil, err
	}
	if _, err = NewPostService().GetPost(ctx, req.GetPostId()); err != nil {
		return nil, err
	}
	limit := pageLimit(req.GetLimit())
	load := func(ctx context.Context) (*pb.CommentList, error) {
		comments, err := repository.Comment().ListByPost(ctx, req.GetPostId(), cursor, limit)
		if err != nil {
			return nil, err
		}
		out := &pb.CommentList{Comments: make([]*pb.Comment, len(comments))}
		for i := range comments {
			out.Comments[i] = comments[i].ToProto()
		}
		if len(comments) > 0 {
			out.NextCursor = nextCursor(comments[len(comments)-1].Id, len(comments), limit)
		}
		return out, nil
	}
	// Only the first page of the default size is cached: it is what every
	// reader of a post loads, and one key per post is easy to invalidate.
	if cursor != 0 || limit != defaultPageLimit {
		return load(ctx)
	}
	ttl := config.GetBlogPlatformConfig().Cache.CommentsTTL
	return cache.Fetch(ctx, commentsKey(req.GetPostId()), ttl, func() *pb.CommentList { return &pb.CommentList{} }, load)
}

// DeleteComment leaves a tombstone so replies keep their parent. The comment's
// author or the post's author may delete; deleting twice is not an error.
func (s *CommentService) DeleteComment(ctx context.Context, id uint64) error {
	user, err := requireUser(ctx)
	if err != nil {
		return err
	}
	var postId uint64
	err = database.Transactional(ctx, func(ctx context.Context) error {
		found := repository.Comment().FindById(ctx, id)
		if found.IsError() {
			return found.Error()
		}
		comment := found.MustGet()
		postId = comment.PostId
		post := repository.Post().FindById(ctx, comment.PostId)
		if comment.AuthorId != user.Id && (post.IsError() || post.MustGet().AuthorId != user.Id) {
			return errs.ErrPermissionDenied.AddErrf("comment %d", id)
		}
		changed, err := repository.Comment().MarkDeleted(ctx, id)
		if err != nil || !changed {
			return err
		}
		return repository.Post().AddCounts(ctx, comment.PostId, 0, -1)
	})
	if err != nil {
		return err
	}
	cache.Delete(ctx, commentsKey(postId), postKey(postId))
	return nil
}
