package service

import (
	"context"
	"errors"
	"strconv"

	"sis4/internal/common"
	"sis4/internal/common/errs"
	"sis4/internal/repository"
	"sis4/internal/repository/database/models"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

func requireUser(ctx context.Context) (common.User, error) {
	user, ok := common.UserFromContext(ctx)
	if !ok {
		return common.User{}, errs.ErrAuthMissingCtx.AddErrf("no caller identity in context")
	}
	return user, nil
}

// currentUser loads the caller's stored record: author names come from it,
// not from the token.
func currentUser(ctx context.Context) (*models.User, error) {
	user, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	result := repository.User().FindById(ctx, user.Id)
	if errors.Is(result.Error(), errs.ErrNotFound) {
		return nil, errs.ErrTokenInvalid.AddErrf("user %d no longer exists", user.Id)
	}
	if result.IsError() {
		return nil, result.Error()
	}
	return result.MustGet(), nil
}

func parseCursor(cursor string) (uint64, error) {
	if cursor == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(cursor, 10, 64)
	if err != nil {
		return 0, errs.ErrInvalidValue.AddErrf("invalid cursor %q", cursor)
	}
	return v, nil
}

func pageLimit(limit int32) int {
	switch {
	case limit <= 0:
		return defaultPageLimit
	case limit > maxPageLimit:
		return maxPageLimit
	}
	return int(limit)
}

func nextCursor(lastId uint64, got, limit int) *string {
	if got < limit {
		return nil
	}
	c := strconv.FormatUint(lastId, 10)
	return &c
}
