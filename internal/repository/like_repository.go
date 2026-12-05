package repository

import (
	"context"
	"sync"

	"sis4/internal/repository/database"

	"github.com/samber/mo"
)

// LikeRepository relies on the (post_id, user_id) primary key: a second like
// by the same user is a no-op, not a second row.
type LikeRepository struct{}

var (
	likeRepositoryInstance *LikeRepository
	likeRepositoryOnce     sync.Once
)

func NewLikeRepository() *LikeRepository {
	likeRepositoryOnce.Do(func() {
		likeRepositoryInstance = &LikeRepository{}
	})
	return likeRepositoryInstance
}

// Add reports whether a row was inserted.
func (r *LikeRepository) Add(ctx context.Context, postId, userId uint64) mo.Result[bool] {
	tag, err := database.Conn(ctx).Exec(ctx,
		`INSERT INTO likes (post_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, postId, userId)
	if err != nil {
		return mo.Err[bool](database.Err(err))
	}
	return mo.Ok(tag.RowsAffected() == 1)
}

// Remove reports whether a row was deleted.
func (r *LikeRepository) Remove(ctx context.Context, postId, userId uint64) mo.Result[bool] {
	tag, err := database.Conn(ctx).Exec(ctx,
		`DELETE FROM likes WHERE post_id = $1 AND user_id = $2`, postId, userId)
	if err != nil {
		return mo.Err[bool](database.Err(err))
	}
	return mo.Ok(tag.RowsAffected() == 1)
}
