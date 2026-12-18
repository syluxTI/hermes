package identity

import (
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID               uuid.UUID  `json:"id"`
	Email            string     `json:"email"`
	FullName         string     `json:"full_name"`
	Status           string     `json:"status"`
	MFAEnabled       bool       `json:"mfa_enabled"`
	LastLoginAt      *time.Time `json:"last_login_at"`
	CreatedAt        time.Time  `json:"created_at"`
	passwordHash     string
	mfaSecret        []byte
	failedLoginCount int
	lockedUntil      *time.Time
}

type RoleGrant struct {
	RoleKey       string     `json:"role_key"`
	RoleName      string     `json:"role_name"`
	RequiresMFA   bool       `json:"requires_mfa"`
	ScopeClientID *uuid.UUID `json:"scope_client_id"`
}

type Principal struct {
	UserID      uuid.UUID   `json:"user_id"`
	Email       string      `json:"email"`
	FullName    string      `json:"full_name"`
	Status      string      `json:"status"`
	MFAEnabled  bool        `json:"mfa_enabled"`
	Roles       []RoleGrant `json:"roles"`
	Permissions []string    `json:"permissions"`
	ClientIDs   []uuid.UUID `json:"client_ids"`
	Unscoped    bool        `json:"unrestricted_scope"`
}

func (p Principal) Can(permission string) bool {
	for _, item := range p.Permissions {
		if item == permission {
			return true
		}
	}
	return false
}

func (p Principal) RequiresMFA() bool {
	for _, grant := range p.Roles {
		if grant.RequiresMFA {
			return true
		}
	}
	return false
}

type Session struct {
	ID         uuid.UUID  `json:"id"`
	UserID     uuid.UUID  `json:"user_id"`
	IP         *string    `json:"ip"`
	UserAgent  *string    `json:"user_agent"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

type LoginResult struct {
	MFASetupRequired bool   `json:"mfa_setup_required"`
	SetupToken       string `json:"setup_token,omitempty"`
	MFARequired      bool   `json:"mfa_required"`
	MFAToken         string `json:"mfa_token,omitempty"`
	AccessToken      string `json:"access_token,omitempty"`
	RefreshToken     string `json:"-"`
	ExpiresIn        int    `json:"expires_in,omitempty"`
	TokenType        string `json:"token_type,omitempty"`

	RecoveryCodes []string `json:"recovery_codes,omitempty"`
}

type EnrollResult struct {
	Secret        string   `json:"secret"`
	OTPAuthURL    string   `json:"otpauth_url"`
	RecoveryCodes []string `json:"recovery_codes"`
}
