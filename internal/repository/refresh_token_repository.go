package repository

import (
	"context"
	"sync"

	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	"github.com/samber/mo"
)

type RefreshTokenRepository struct{}

var (
	refreshTokenRepositoryInstance *RefreshTokenRepository
	refreshTokenRepositoryOnce     sync.Once
)

func NewRefreshTokenRepository() *RefreshTokenRepository {
	refreshTokenRepositoryOnce.Do(func() {
		refreshTokenRepositoryInstance = &RefreshTokenRepository{}
	})
	return refreshTokenRepositoryInstance
}

func (r *RefreshTokenRepository) Save(ctx context.Context, t *models.RefreshToken) error {
	_, err := database.Conn(ctx).Exec(ctx,
		`INSERT INTO refresh_tokens (hash, user_id, family, expires_at) VALUES ($1, $2, $3, $4)`,
		t.Hash[:], t.UserId, t.Family[:], t.ExpiresAt)
	return database.Err(err)
}

// Find locks the row: two requests presenting the same token are served one
// after the other, so only the first sees it unused.
func (r *RefreshTokenRepository) Find(ctx context.Context, hash [32]byte) mo.Result[*models.RefreshToken] {
	t := models.RefreshToken{Hash: hash}
	var family []byte
	err := database.Conn(ctx).QueryRow(ctx,
		`SELECT user_id, family, expires_at, used, revoked FROM refresh_tokens WHERE hash = $1 FOR UPDATE`, hash[:]).
		Scan(&t.UserId, &family, &t.ExpiresAt, &t.Used, &t.Revoked)
	if err != nil {
		return mo.Err[*models.RefreshToken](database.Err(err))
	}
	copy(t.Family[:], family)
	return mo.Ok(&t)
}

func (r *RefreshTokenRepository) MarkUsed(ctx context.Context, hash [32]byte) error {
	_, err := database.Conn(ctx).Exec(ctx, `UPDATE refresh_tokens SET used = true WHERE hash = $1`, hash[:])
	return database.Err(err)
}

// RevokeFamily revokes every token of one login.
func (r *RefreshTokenRepository) RevokeFamily(ctx context.Context, family [16]byte) error {
	_, err := database.Conn(ctx).Exec(ctx, `UPDATE refresh_tokens SET revoked = true WHERE family = $1`, family[:])
	return database.Err(err)
}
