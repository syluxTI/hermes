package identity

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("registro não encontrado")

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

const userColumns = `id, email, full_name, password_hash, status, mfa_enabled, mfa_secret,
	last_login_at, failed_login_count, locked_until, created_at`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.FullName, &u.passwordHash, &u.Status, &u.MFAEnabled,
		&u.mfaSecret, &u.LastLoginAt, &u.failedLoginCount, &u.lockedUntil, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repository) UserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE lower(email) = lower($1) AND deleted_at IS NULL`, email))
}

func (r *Repository) UserByID(ctx context.Context, id uuid.UUID) (*User, error) {
	return scanUser(r.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = $1 AND deleted_at IS NULL`, id))
}

func (r *Repository) CreateUser(ctx context.Context, email, fullName, passwordHash, status string) (*User, error) {
	return scanUser(r.pool.QueryRow(ctx,
		`INSERT INTO users (email, full_name, password_hash, status)
		 VALUES ($1, $2, $3, $4) RETURNING `+userColumns, email, fullName, passwordHash, status))
}

func (r *Repository) ListUsers(ctx context.Context, limit int) ([]User, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT `+userColumns+` FROM users WHERE deleted_at IS NULL ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Email, &u.FullName, &u.passwordHash, &u.Status, &u.MFAEnabled,
			&u.mfaSecret, &u.LastLoginAt, &u.failedLoginCount, &u.lockedUntil, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (r *Repository) RegisterFailedLogin(ctx context.Context, id uuid.UUID, lockFor time.Duration, threshold int) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE users
		SET failed_login_count = failed_login_count + 1,
		    locked_until = CASE WHEN failed_login_count + 1 >= $2 THEN now() + $3::interval ELSE locked_until END
		WHERE id = $1`, id, threshold, lockFor.String())
	return err
}

func (r *Repository) RegisterSuccessfulLogin(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE users SET failed_login_count = 0, locked_until = NULL, last_login_at = now() WHERE id = $1`, id)
	return err
}

func (r *Repository) SetStatus(ctx context.Context, id uuid.UUID, status string) error {
	_, err := r.pool.Exec(ctx, `UPDATE users SET status = $2 WHERE id = $1 AND deleted_at IS NULL`, id, status)
	return err
}

func (r *Repository) SetMFASecret(ctx context.Context, id uuid.UUID, secret []byte, keyVersion int) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE users SET mfa_secret = $2, mfa_key_version = $3, mfa_enabled = false WHERE id = $1`,
		id, secret, keyVersion)
	return err
}

func (r *Repository) ActivateMFA(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE users SET mfa_enabled = true, mfa_enrolled_at = now() WHERE id = $1`, id)
	return err
}

func (r *Repository) DisableMFA(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE users SET mfa_enabled = false, mfa_secret = NULL, mfa_key_version = NULL, mfa_enrolled_at = NULL WHERE id = $1`, id)
	return err
}

func (r *Repository) ReplaceRecoveryCodes(ctx context.Context, id uuid.UUID, hashes []string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM mfa_recovery_codes WHERE user_id = $1`, id); err != nil {
		return err
	}
	for _, hash := range hashes {
		if _, err := tx.Exec(ctx,
			`INSERT INTO mfa_recovery_codes (user_id, code_hash) VALUES ($1, $2)`, id, hash); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) CountRecoveryCodes(ctx context.Context, id uuid.UUID) (int, error) {
	var total int
	err := r.pool.QueryRow(ctx,
		`SELECT count(*) FROM mfa_recovery_codes WHERE user_id = $1 AND used_at IS NULL`, id).Scan(&total)
	return total, err
}

func (r *Repository) ConsumeRecoveryCode(ctx context.Context, id uuid.UUID, hash string) (bool, error) {
	tag, err := r.pool.Exec(ctx,
		`UPDATE mfa_recovery_codes SET used_at = now()
		 WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, id, hash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (r *Repository) Principal(ctx context.Context, id uuid.UUID) (*Principal, error) {
	user, err := r.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	principal := &Principal{
		UserID:     user.ID,
		Email:      user.Email,
		FullName:   user.FullName,
		Status:     user.Status,
		MFAEnabled: user.MFAEnabled,
	}

	rows, err := r.pool.Query(ctx, `
		SELECT r.key, r.name, r.requires_mfa, ur.scope_client_id
		FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var grant RoleGrant
		if err := rows.Scan(&grant.RoleKey, &grant.RoleName, &grant.RequiresMFA, &grant.ScopeClientID); err != nil {
			return nil, err
		}
		principal.Roles = append(principal.Roles, grant)
		if grant.ScopeClientID == nil {
			principal.Unscoped = true
		} else {
			principal.ClientIDs = append(principal.ClientIDs, *grant.ScopeClientID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	permRows, err := r.pool.Query(ctx, `
		SELECT DISTINCT p.key
		FROM user_roles ur
		JOIN role_permissions rp ON rp.role_id = ur.role_id
		JOIN permissions p ON p.id = rp.permission_id
		WHERE ur.user_id = $1
		ORDER BY p.key`, id)
	if err != nil {
		return nil, err
	}
	defer permRows.Close()
	for permRows.Next() {
		var key string
		if err := permRows.Scan(&key); err != nil {
			return nil, err
		}
		principal.Permissions = append(principal.Permissions, key)
	}
	return principal, permRows.Err()
}

func (r *Repository) GrantRole(ctx context.Context, userID uuid.UUID, roleKey string, scopeClientID *uuid.UUID, grantedBy *uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, scope_client_id, granted_by)
		SELECT $1, r.id, $3, $4 FROM roles r WHERE r.key = $2
		ON CONFLICT DO NOTHING`, userID, roleKey, scopeClientID, grantedBy)
	return err
}

func (r *Repository) RevokeRole(ctx context.Context, userID uuid.UUID, roleKey string, scopeClientID *uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		DELETE FROM user_roles ur USING roles r
		WHERE ur.role_id = r.id AND ur.user_id = $1 AND r.key = $2
		  AND coalesce(ur.scope_client_id, '00000000-0000-0000-0000-000000000000'::uuid)
		    = coalesce($3::uuid, '00000000-0000-0000-0000-000000000000'::uuid)`,
		userID, roleKey, scopeClientID)
	return err
}

func (r *Repository) CreateSession(ctx context.Context, userID, familyID uuid.UUID, tokenHash string, ip, userAgent *string, expiresAt time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := r.pool.QueryRow(ctx, `
		INSERT INTO sessions (user_id, family_id, refresh_token_hash, ip, user_agent, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		userID, familyID, tokenHash, ip, userAgent, expiresAt).Scan(&id)
	return id, err
}

func (r *Repository) SessionByTokenHash(ctx context.Context, hash string) (*Session, uuid.UUID, error) {
	var s Session
	var familyID uuid.UUID
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, family_id, ip::text, user_agent, created_at, last_used_at, expires_at, revoked_at
		FROM sessions WHERE refresh_token_hash = $1`, hash).
		Scan(&s.ID, &s.UserID, &familyID, &s.IP, &s.UserAgent, &s.CreatedAt, &s.LastUsedAt, &s.ExpiresAt, &s.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uuid.Nil, ErrNotFound
	}
	if err != nil {
		return nil, uuid.Nil, err
	}
	return &s, familyID, nil
}

func (r *Repository) RotateSession(ctx context.Context, sessionID uuid.UUID, newHash string, expiresAt time.Time) (uuid.UUID, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID, familyID uuid.UUID
	var ip, userAgent *string
	err = tx.QueryRow(ctx, `
		UPDATE sessions SET revoked_at = now(), revoked_reason = 'rotated', last_used_at = now()
		WHERE id = $1 AND revoked_at IS NULL
		RETURNING user_id, family_id, ip::text, user_agent`, sessionID).Scan(&userID, &familyID, &ip, &userAgent)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}

	var newID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO sessions (user_id, family_id, refresh_token_hash, ip, user_agent, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		userID, familyID, newHash, ip, userAgent, expiresAt).Scan(&newID); err != nil {
		return uuid.Nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, err
	}
	return newID, nil
}

func (r *Repository) RevokeSession(ctx context.Context, sessionID uuid.UUID, reason string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE sessions SET revoked_at = now(), revoked_reason = $2 WHERE id = $1 AND revoked_at IS NULL`,
		sessionID, reason)
	return err
}

func (r *Repository) RevokeFamily(ctx context.Context, familyID uuid.UUID, reason string) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE sessions SET revoked_at = now(), revoked_reason = $2 WHERE family_id = $1 AND revoked_at IS NULL`,
		familyID, reason)
	return err
}

func (r *Repository) ListSessions(ctx context.Context, userID uuid.UUID) ([]Session, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, ip::text, user_agent, created_at, last_used_at, expires_at, revoked_at
		FROM sessions WHERE user_id = $1 ORDER BY created_at DESC LIMIT 50`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.UserID, &s.IP, &s.UserAgent, &s.CreatedAt, &s.LastUsedAt, &s.ExpiresAt, &s.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) SessionOwner(ctx context.Context, sessionID uuid.UUID) (uuid.UUID, error) {
	var userID uuid.UUID
	err := r.pool.QueryRow(ctx, `SELECT user_id FROM sessions WHERE id = $1`, sessionID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return userID, err
}

func (r *Repository) LogActivity(ctx context.Context, actorID *uuid.UUID, actorType, action, entityType, entityID string, ip, userAgent, requestID *string) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO activity_logs (actor_user_id, actor_type, action, entity_type, entity_id, ip, user_agent, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		actorID, actorType, action, entityType, entityID, ip, userAgent, requestID)
	return err
}

func (r *Repository) Roles(ctx context.Context) ([]map[string]any, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT r.key, r.name, r.description, r.is_system, r.requires_mfa,
		       coalesce(array_agg(p.key ORDER BY p.key) FILTER (WHERE p.key IS NOT NULL), '{}') AS permissions
		FROM roles r
		LEFT JOIN role_permissions rp ON rp.role_id = r.id
		LEFT JOIN permissions p ON p.id = rp.permission_id
		GROUP BY r.id ORDER BY r.key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var key, name, description string
		var isSystem, requiresMFA bool
		var permissions []string
		if err := rows.Scan(&key, &name, &description, &isSystem, &requiresMFA, &permissions); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"key": key, "name": name, "description": description,
			"is_system": isSystem, "requires_mfa": requiresMFA, "permissions": permissions,
		})
	}
	return out, rows.Err()
}

func (r *Repository) Permissions(ctx context.Context) ([]map[string]any, error) {
	rows, err := r.pool.Query(ctx, `SELECT key, module, description FROM permissions ORDER BY module, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var key, module, description string
		if err := rows.Scan(&key, &module, &description); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"key": key, "module": module, "description": description})
	}
	return out, rows.Err()
}
