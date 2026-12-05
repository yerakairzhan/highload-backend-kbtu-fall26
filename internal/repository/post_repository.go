package repository

import (
	"context"
	"fmt"
	"sync"
	"time"

	"sis4/internal/pb"
	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	"github.com/jackc/pgx/v5"
	"github.com/samber/mo"
)

type PostRepository struct{}

var (
	postRepositoryInstance *PostRepository
	postRepositoryOnce     sync.Once
)

func NewPostRepository() *PostRepository {
	postRepositoryOnce.Do(func() {
		postRepositoryInstance = &PostRepository{}
	})
	return postRepositoryInstance
}

const postColumns = `id, author_id, author_name, title, body, tags, status, like_count, comment_count, version, created_at, updated_at`

func scanPost(row pgx.Row) mo.Result[*models.Post] {
	var p models.Post
	var status int32
	err := row.Scan(&p.Id, &p.AuthorId, &p.AuthorName, &p.Title, &p.Body, &p.Tags, &status,
		&p.LikeCount, &p.CommentCount, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return mo.Err[*models.Post](database.Err(err))
	}
	p.Status = pb.PostStatus(status)
	return mo.Ok(&p)
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Create inserts the post and its tag rows. With an idempotency key the
// UNIQUE (author_id, idempotency_key) constraint makes a repeated create a
// no-op: created is false and the row of the first attempt is returned.
func (r *PostRepository) Create(ctx context.Context, model *models.Post, idempotencyKey string) (post *models.Post, created bool, err error) {
	model.Id = database.NextId()
	model.Touch(time.Now())
	err = database.Transactional(ctx, func(ctx context.Context) error {
		db := database.Conn(ctx)
		tag, err := db.Exec(ctx, `
			INSERT INTO posts (`+postColumns+`, idempotency_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (author_id, idempotency_key) DO NOTHING`,
			model.Id, model.AuthorId, model.AuthorName, model.Title, model.Body, model.Tags, int32(model.Status),
			model.LikeCount, model.CommentCount, model.Version, model.CreatedAt, model.UpdatedAt, nullable(idempotencyKey))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			found := scanPost(db.QueryRow(ctx,
				`SELECT `+postColumns+` FROM posts WHERE author_id = $1 AND idempotency_key = $2`,
				model.AuthorId, idempotencyKey))
			post = found.OrEmpty()
			return found.Error()
		}
		for _, t := range model.Tags {
			if _, err = db.Exec(ctx, `INSERT INTO post_tags (tag, post_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, t, model.Id); err != nil {
				return err
			}
		}
		post, created = model, true
		return nil
	})
	return post, created, err
}

func (r *PostRepository) FindById(ctx context.Context, id uint64) mo.Result[*models.Post] {
	return scanPost(database.Conn(ctx).QueryRow(ctx, `SELECT `+postColumns+` FROM posts WHERE id = $1`, id))
}

// Update locks the row, applies fn to it and stores the result only if fn
// succeeds, so a check inside fn (owner, version) cannot be raced.
func (r *PostRepository) Update(ctx context.Context, id uint64, fn func(*models.Post) error) mo.Result[*models.Post] {
	var updated *models.Post
	err := database.Transactional(ctx, func(ctx context.Context) error {
		db := database.Conn(ctx)
		found := scanPost(db.QueryRow(ctx, `SELECT `+postColumns+` FROM posts WHERE id = $1 FOR UPDATE`, id))
		if found.IsError() {
			return found.Error()
		}
		p := found.MustGet()
		if err := fn(p); err != nil {
			return err
		}
		p.Touch(time.Now())
		_, err := db.Exec(ctx, `UPDATE posts SET title = $2, body = $3, status = $4, version = $5, updated_at = $6 WHERE id = $1`,
			p.Id, p.Title, p.Body, int32(p.Status), p.Version, p.UpdatedAt)
		updated = p
		return err
	})
	if err != nil {
		return mo.Err[*models.Post](err)
	}
	return mo.Ok(updated)
}

// AddCounts moves the counters by a delta in one statement, so concurrent
// writers never read-modify-write the same number.
func (r *PostRepository) AddCounts(ctx context.Context, id uint64, likes, comments int64) error {
	_, err := database.Conn(ctx).Exec(ctx, `
		UPDATE posts SET like_count = GREATEST(like_count + $2, 0), comment_count = GREATEST(comment_count + $3, 0)
		WHERE id = $1`, id, likes, comments)
	return database.Err(err)
}

// List returns published posts newest first, with the body cut to an excerpt
// in the database. cursor is the last id of the previous page (0 = first
// page): keyset pagination, never OFFSET.
func (r *PostRepository) List(ctx context.Context, authorId uint64, tag string, cursor uint64, limit int) ([]models.Post, error) {
	sql := `SELECT p.id, p.author_id, p.author_name, p.title, left(p.body, $1), p.tags, p.status,
		p.like_count, p.comment_count, p.version, p.created_at, p.updated_at FROM posts p`
	args := []any{models.PostExcerptLen}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if tag != "" {
		sql += ` JOIN post_tags t ON t.post_id = p.id AND t.tag = ` + arg(tag)
	}
	sql += ` WHERE p.status = ` + arg(int32(pb.PostStatus_POST_STATUS_PUBLISHED))
	if authorId != 0 {
		sql += ` AND p.author_id = ` + arg(authorId)
	}
	if cursor != 0 {
		sql += ` AND p.id < ` + arg(cursor)
	}
	sql += ` ORDER BY p.id DESC LIMIT ` + arg(limit)

	rows, err := database.Conn(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, database.Err(err)
	}
	defer rows.Close()
	out := make([]models.Post, 0, limit)
	for rows.Next() {
		found := scanPost(rows)
		if found.IsError() {
			return nil, found.Error()
		}
		out = append(out, *found.MustGet())
	}
	return out, database.Err(rows.Err())
}
