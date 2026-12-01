// Package domain holds auth-service entities and their rules.
package domain

import (
	"time"

	"github.com/google/uuid"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
)

// User is an account that can log in.
type User struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	Email        string     `json:"email"`
	PasswordHash string     `json:"-"` // never serialized
	FullName     string     `json:"full_name"`
	Role         auth.Role  `json:"role"`
	LastLoginAt  *time.Time `json:"last_login_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// RefreshToken is one issued refresh token (stored as a hash).
type RefreshToken struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID     uuid.UUID `gorm:"type:uuid"`
	FamilyID   uuid.UUID `gorm:"type:uuid"` // all tokens from one login
	TokenHash  string
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	ReplacedBy *uuid.UUID `gorm:"type:uuid"`
	UserAgent  string
	IP         string
	CreatedAt  time.Time
}

// Usable reports whether the token can be exchanged at time now.
func (t *RefreshToken) Usable(now time.Time) bool {
	return t.RevokedAt == nil && now.Before(t.ExpiresAt)
}

// SelfRegisterRoles are the roles a user may pick at sign-up.
//
// Simplification for the learning build: in production, recruiter accounts
// would be created by an admin or an invite flow, not by self sign-up.
var SelfRegisterRoles = []auth.Role{auth.RoleRecruiter, auth.RoleCandidate}
