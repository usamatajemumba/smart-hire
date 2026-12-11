// Package repository is the auth-service persistence layer (PostgreSQL via GORM).
package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/domain"
)

var (
	ErrNotFound  = errors.New("record not found")
	ErrDuplicate = errors.New("duplicate record")
)

// Repository is everything auth-service needs from storage.
type Repository interface {
	InTx(ctx context.Context, fn func(Repository) error) error

	CreateUser(ctx context.Context, u *domain.User) error
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (*domain.User, error)
	SetLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error

	CreateRefreshToken(ctx context.Context, t *domain.RefreshToken) error
	// GetRefreshTokenForUpdate locks the row (SELECT ... FOR UPDATE), so two
	// concurrent refreshes with the same token run one after the other.
	GetRefreshTokenForUpdate(ctx context.Context, hash string) (*domain.RefreshToken, error)
	MarkRotated(ctx context.Context, id, replacedBy uuid.UUID, at time.Time) error
	RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error
}

type gormRepo struct{ db *gorm.DB }

// New returns a GORM-backed Repository.
func New(db *gorm.DB) Repository { return &gormRepo{db: db} }

func (r *gormRepo) InTx(ctx context.Context, fn func(Repository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&gormRepo{db: tx})
	})
}

func (r *gormRepo) CreateUser(ctx context.Context, u *domain.User) error {
	err := r.db.WithContext(ctx).Create(u).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrDuplicate
	}
	return err
}

func (r *gormRepo) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	var u domain.User
	err := r.db.WithContext(ctx).Where("lower(email) = lower(?)", email).Take(&u).Error
	return &u, notFound(err)
}

func (r *gormRepo) GetUserByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	var u domain.User
	err := r.db.WithContext(ctx).Where("id = ?", id).Take(&u).Error
	return &u, notFound(err)
}

func (r *gormRepo) SetLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).Model(&domain.User{}).Where("id = ?", id).
		UpdateColumn("last_login_at", at).Error // UpdateColumn: leave updated_at alone
}

func (r *gormRepo) CreateRefreshToken(ctx context.Context, t *domain.RefreshToken) error {
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *gormRepo) GetRefreshTokenForUpdate(ctx context.Context, hash string) (*domain.RefreshToken, error) {
	var t domain.RefreshToken
	err := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("token_hash = ?", hash).Take(&t).Error
	return &t, notFound(err)
}

func (r *gormRepo) MarkRotated(ctx context.Context, id, replacedBy uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).Model(&domain.RefreshToken{}).Where("id = ?", id).
		Updates(map[string]any{"revoked_at": at, "replaced_by": replacedBy}).Error
}

func (r *gormRepo) RevokeFamily(ctx context.Context, familyID uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).Model(&domain.RefreshToken{}).
		Where("family_id = ? AND revoked_at IS NULL", familyID).
		Update("revoked_at", at).Error
}

func notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}
