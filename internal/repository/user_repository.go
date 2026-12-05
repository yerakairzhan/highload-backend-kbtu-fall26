package repository

import (
	"context"
	"sync"
	"time"

	"sis4/internal/common/errs"
	"sis4/internal/repository/database"
	"sis4/internal/repository/database/models"

	"github.com/jackc/pgx/v5"
	"github.com/samber/mo"
)

type UserRepository struct{}

var (
	userRepositoryInstance *UserRepository
	userRepositoryOnce     sync.Once
)

func NewUserRepository() *UserRepository {
	userRepositoryOnce.Do(func() {
		userRepositoryInstance = &UserRepository{}
	})
	return userRepositoryInstance
}

const userColumns = `id, username, display_name, bio, password_hash, created_at, updated_at`

func scanUser(row pgx.Row) mo.Result[*models.User] {
	var u models.User
	err := row.Scan(&u.Id, &u.Username, &u.DisplayName, &u.Bio, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return mo.Err[*models.User](database.Err(err))
	}
	return mo.Ok(&u)
}

// usernameErr reports a broken UNIQUE (username) as "already exists".
func usernameErr(err error, username string) error {
	if database.IsUniqueViolation(err) {
		return errs.ErrAlreadyExists.AddErrf("username %q", username)
	}
	return database.Err(err)
}

func (r *UserRepository) Create(ctx context.Context, model *models.User) mo.Result[*models.User] {
	model.Id = database.NextId()
	model.Touch(time.Now())
	_, err := database.Conn(ctx).Exec(ctx,
		`INSERT INTO users (`+userColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		model.Id, model.Username, model.DisplayName, model.Bio, model.PasswordHash, model.CreatedAt, model.UpdatedAt)
	if err != nil {
		return mo.Err[*models.User](usernameErr(err, model.Username))
	}
	return mo.Ok(model)
}

func (r *UserRepository) FindById(ctx context.Context, id uint64) mo.Result[*models.User] {
	return scanUser(database.Conn(ctx).QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id))
}

func (r *UserRepository) FindByUsername(ctx context.Context, username string) mo.Result[*models.User] {
	return scanUser(database.Conn(ctx).QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE username = $1`, username))
}

// UpdateProfile changes only the fields that are not nil.
func (r *UserRepository) UpdateProfile(ctx context.Context, id uint64, username, displayName, bio *string) mo.Result[*models.User] {
	row := database.Conn(ctx).QueryRow(ctx, `
		UPDATE users SET username = COALESCE($2, username), display_name = COALESCE($3, display_name),
			bio = COALESCE($4, bio), updated_at = now()
		WHERE id = $1 RETURNING `+userColumns, id, username, displayName, bio)
	found := scanUser(row)
	if found.IsError() && username != nil {
		return mo.Err[*models.User](usernameErr(found.Error(), *username))
	}
	return found
}
