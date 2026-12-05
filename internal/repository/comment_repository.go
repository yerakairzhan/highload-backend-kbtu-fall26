package repository

import (
	"context"
	"sync"
	"time"

	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	"github.com/jackc/pgx/v5"
	"github.com/samber/mo"
)

type CommentRepository struct{}

var (
	commentRepositoryInstance *CommentRepository
	commentRepositoryOnce     sync.Once
)

func NewCommentRepository() *CommentRepository {
	commentRepositoryOnce.Do(func() {
		commentRepositoryInstance = &CommentRepository{}
	})
	return commentRepositoryInstance
}

const commentColumns = `id, post_id, parent_id, author_id, author_name, body, deleted, created_at, updated_at`

func scanComment(row pgx.Row) mo.Result[*models.Comment] {
	var c models.Comment
	err := row.Scan(&c.Id, &c.PostId, &c.ParentId, &c.AuthorId, &c.AuthorName, &c.Body, &c.Deleted, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return mo.Err[*models.Comment](database.Err(err))
	}
	return mo.Ok(&c)
}

// Create inserts the comment. With an idempotency key a repeated create is a
// no-op: created is false and the comment of the first attempt is returned.
func (r *CommentRepository) Create(ctx context.Context, model *models.Comment, idempotencyKey string) (comment *models.Comment, created bool, err error) {
	model.Id = database.NextId()
	model.Touch(time.Now())
	db := database.Conn(ctx)
	tag, err := db.Exec(ctx, `
		INSERT INTO comments (`+commentColumns+`, idempotency_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (author_id, idempotency_key) DO NOTHING`,
		model.Id, model.PostId, model.ParentId, model.AuthorId, model.AuthorName, model.Body, model.Deleted,
		model.CreatedAt, model.UpdatedAt, nullable(idempotencyKey))
	if err != nil {
		return nil, false, database.Err(err)
	}
	if tag.RowsAffected() == 1 {
		return model, true, nil
	}
	found := scanComment(db.QueryRow(ctx,
		`SELECT `+commentColumns+` FROM comments WHERE author_id = $1 AND idempotency_key = $2`,
		model.AuthorId, idempotencyKey))
	return found.OrEmpty(), false, found.Error()
}

func (r *CommentRepository) FindById(ctx context.Context, id uint64) mo.Result[*models.Comment] {
	return scanComment(database.Conn(ctx).QueryRow(ctx, `SELECT `+commentColumns+` FROM comments WHERE id = $1`, id))
}

// MarkDeleted leaves a tombstone; it reports whether the row changed.
func (r *CommentRepository) MarkDeleted(ctx context.Context, id uint64) (bool, error) {
	tag, err := database.Conn(ctx).Exec(ctx,
		`UPDATE comments SET deleted = true, updated_at = now() WHERE id = $1 AND NOT deleted`, id)
	return tag.RowsAffected() == 1, database.Err(err)
}

// ListByPost returns a post's comments oldest first, after cursor. The
// (post_id, id) index answers it without touching other posts' comments.
func (r *CommentRepository) ListByPost(ctx context.Context, postId, cursor uint64, limit int) ([]models.Comment, error) {
	rows, err := database.Conn(ctx).Query(ctx,
		`SELECT `+commentColumns+` FROM comments WHERE post_id = $1 AND id > $2 ORDER BY id LIMIT $3`,
		postId, cursor, limit)
	if err != nil {
		return nil, database.Err(err)
	}
	defer rows.Close()
	out := make([]models.Comment, 0, limit)
	for rows.Next() {
		found := scanComment(rows)
		if found.IsError() {
			return nil, found.Error()
		}
		out = append(out, *found.MustGet())
	}
	return out, database.Err(rows.Err())
}
