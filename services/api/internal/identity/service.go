package identity

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const recoveryCodeQty = 8

var (
	ErrInvalidCredentials = errors.New("credenciais inválidas")
	ErrAccountInactive    = errors.New("conta inativa")
	ErrMFARequired        = errors.New("MFA obrigatório para este papel")
	ErrInvalidMFACode     = errors.New("código MFA inválido")
	ErrSessionReuse       = errors.New("reuso de refresh token detectado")
)

type Service struct {
	repo        *Repository
	tokens      *TokenIssuer
	cipher      *crypto.Cipher
	refreshTTL  time.Duration
	mfaEnforced bool
	mailer      Mailer
}

// UseMailer liga os avisos de segurança da conta. Eles são enviados mesmo a quem dispensou os demais
// e-mails: quem teve a senha ou o segundo fator alterado precisa saber.
func (s *Service) UseMailer(m Mailer) { s.mailer = m }

// notifySecurity nunca derruba a operação que a originou: o aviso é consequência do fato, não
// condição dele. A falha é registrada no log do processo.
func (s *Service) notifySecurity(ctx context.Context, userID uuid.UUID, template string, facts []notify.Fact,
	vars map[string]string, actionPath string) {
	if s.mailer == nil {
		return
	}
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil || user == nil {
		return
	}
	req := notify.Request{
		Template:       template,
		To:             notify.Recipient{Name: user.FullName, Email: user.Email},
		UserID:         &userID,
		EntityType:     "user",
		EntityID:       userID.String(),
		Vars:           vars,
		Facts:          facts,
		ActionPath:     actionPath,
		IdempotencyKey: template + ":" + userID.String() + ":" + time.Now().UTC().Format("20060102150405.000"),
	}
	if err := s.mailer.Enqueue(ctx, db.UnrestrictedScope(&userID), req); err != nil {
		slog.Default().Warn("aviso de segurança não enfileirado",
			slog.String("modelo", template), slog.String("erro", err.Error()))
	}
}

func NewService(repo *Repository, tokens *TokenIssuer, cipher *crypto.Cipher, refreshTTL time.Duration) *Service {
	return &Service{
		repo:        repo,
		tokens:      tokens,
		cipher:      cipher,
		refreshTTL:  refreshTTL,
		mfaEnforced: true,
	}
}

func (s *Service) SetMFAEnforced(enforced bool) {
	s.mfaEnforced = enforced
}

func (s *Service) mustEnrol(principal *Principal) bool {
	return s.mfaEnforced && principal.RequiresMFA()
}

func (s *Service) issueRecoveryCodes(ctx context.Context, userID uuid.UUID) ([]string, error) {
	codes := make([]string, 0, recoveryCodeQty)
	hashes := make([]string, 0, recoveryCodeQty)
	for i := 0; i < recoveryCodeQty; i++ {
		code, err := crypto.RandomDigits(10)
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
		hashes = append(hashes, crypto.HashToken(code))
	}
	if err := s.repo.ReplaceRecoveryCodes(ctx, userID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}

type RequestMeta struct {
	IP        *string
	UserAgent *string
	RequestID *string
}

func (s *Service) Login(ctx context.Context, email, password string, meta RequestMeta) (*LoginResult, error) {
	user, err := s.repo.UserByEmail(ctx, strings.TrimSpace(email))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_, _ = crypto.HashPassword(password)
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	ok, err := crypto.VerifyPassword(password, user.passwordHash)
	if err != nil || !ok {
		_ = s.repo.LogActivity(ctx, &user.ID, "user", "auth.login_failed", "user", user.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
		return nil, ErrInvalidCredentials
	}
	if user.Status != "active" {
		return nil, ErrAccountInactive
	}

	principal, err := s.repo.Principal(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if s.mustEnrol(principal) && !user.MFAEnabled {
		token, err := s.tokens.IssueSetup(user.ID)
		if err != nil {
			return nil, err
		}
		_ = s.repo.LogActivity(ctx, &user.ID, "user", "auth.mfa_setup_required", "user", user.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
		return &LoginResult{MFASetupRequired: true, SetupToken: token}, nil
	}
	if user.MFAEnabled {
		token, err := s.tokens.IssueMFA(user.ID)
		if err != nil {
			return nil, err
		}
		return &LoginResult{MFARequired: true, MFAToken: token}, nil
	}

	result, err := s.issueSession(ctx, user.ID, meta)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.CountRecoveryCodes(ctx, user.ID)
	if err != nil {
		return result, nil
	}
	if pending == 0 {
		codes, err := s.issueRecoveryCodes(ctx, user.ID)
		if err == nil {
			result.RecoveryCodes = codes
			_ = s.repo.LogActivity(ctx, &user.ID, "user", "auth.recovery_codes_issued", "user", user.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
		}
	}
	return result, nil
}

func (s *Service) VerifyMFA(ctx context.Context, mfaToken, code string, meta RequestMeta) (*LoginResult, error) {
	userID, err := s.tokens.Parse(mfaToken, purposeMFA)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if user.Status != "active" {
		return nil, ErrAccountInactive
	}
	valid, err := s.checkMFACode(ctx, user, code)
	if err != nil {
		return nil, err
	}
	if !valid {
		_ = s.repo.LogActivity(ctx, &user.ID, "user", "auth.mfa_failed", "user", user.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
		return nil, ErrInvalidMFACode
	}
	return s.issueSession(ctx, user.ID, meta)
}

func (s *Service) checkMFACode(ctx context.Context, user *User, code string) (bool, error) {
	code = strings.TrimSpace(code)
	if len(user.mfaSecret) > 0 {
		secret, err := s.cipher.Open(user.mfaSecret)
		if err != nil {
			return false, err
		}
		if totp.Validate(code, string(secret)) {
			return true, nil
		}
	}
	return s.repo.ConsumeRecoveryCode(ctx, user.ID, crypto.HashToken(code))
}

func (s *Service) issueSession(ctx context.Context, userID uuid.UUID, meta RequestMeta) (*LoginResult, error) {
	access, err := s.tokens.IssueAccess(userID)
	if err != nil {
		return nil, err
	}
	refresh, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	familyID := uuid.New()
	if _, err := s.repo.CreateSession(ctx, userID, familyID, crypto.HashToken(refresh),
		meta.IP, meta.UserAgent, time.Now().Add(s.refreshTTL)); err != nil {
		return nil, err
	}
	_ = s.repo.RegisterSuccessfulLogin(ctx, userID)
	_ = s.repo.LogActivity(ctx, &userID, "user", "auth.login", "user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)

	return &LoginResult{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int(s.tokens.AccessTTL().Seconds()),
		TokenType:    "Bearer",
	}, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken string, meta RequestMeta) (*LoginResult, error) {
	hash := crypto.HashToken(refreshToken)
	session, familyID, err := s.repo.SessionByTokenHash(ctx, hash)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if session.RevokedAt != nil {
		_ = s.repo.RevokeFamily(ctx, familyID, "reuse_detected")
		_ = s.repo.LogActivity(ctx, &session.UserID, "system", "auth.refresh_reuse_detected", "session",
			session.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
		return nil, ErrSessionReuse
	}
	if session.ExpiresAt.Before(time.Now()) {
		return nil, ErrInvalidCredentials
	}
	user, err := s.repo.UserByID(ctx, session.UserID)
	if err != nil || user.Status != "active" {
		return nil, ErrAccountInactive
	}

	newRefresh, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.RotateSession(ctx, session.ID, crypto.HashToken(newRefresh),
		time.Now().Add(s.refreshTTL)); err != nil {
		return nil, err
	}
	access, err := s.tokens.IssueAccess(session.UserID)
	if err != nil {
		return nil, err
	}
	return &LoginResult{
		AccessToken:  access,
		RefreshToken: newRefresh,
		ExpiresIn:    int(s.tokens.AccessTTL().Seconds()),
		TokenType:    "Bearer",
	}, nil
}

func (s *Service) Logout(ctx context.Context, refreshToken string, meta RequestMeta) error {
	session, _, err := s.repo.SessionByTokenHash(ctx, crypto.HashToken(refreshToken))
	if err != nil {
		return nil
	}
	if err := s.repo.RevokeSession(ctx, session.ID, "logout"); err != nil {
		return err
	}
	return s.repo.LogActivity(ctx, &session.UserID, "user", "auth.logout", "session",
		session.ID.String(), meta.IP, meta.UserAgent, meta.RequestID)
}

func (s *Service) Principal(ctx context.Context, userID uuid.UUID) (*Principal, error) {
	return s.repo.Principal(ctx, userID)
}

func (s *Service) EnrollMFA(ctx context.Context, userID uuid.UUID, email string) (*EnrollResult, error) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "Hermes",
		AccountName: email,
		Algorithm:   otp.AlgorithmSHA1,
		Digits:      otp.DigitsSix,
		Period:      30,
	})
	if err != nil {
		return nil, err
	}
	sealed, err := s.cipher.Seal([]byte(key.Secret()))
	if err != nil {
		return nil, err
	}
	if err := s.repo.SetMFASecret(ctx, userID, sealed, crypto.KeyVersion); err != nil {
		return nil, err
	}

	codes := make([]string, 0, recoveryCodeQty)
	hashes := make([]string, 0, recoveryCodeQty)
	for i := 0; i < recoveryCodeQty; i++ {
		code, err := crypto.RandomDigits(10)
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
		hashes = append(hashes, crypto.HashToken(code))
	}
	if err := s.repo.ReplaceRecoveryCodes(ctx, userID, hashes); err != nil {
		return nil, err
	}
	return &EnrollResult{Secret: key.Secret(), OTPAuthURL: key.URL(), RecoveryCodes: codes}, nil
}

func (s *Service) ActivateMFA(ctx context.Context, userID uuid.UUID, code string, meta RequestMeta) error {
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if len(user.mfaSecret) == 0 {
		return ErrInvalidMFACode
	}
	secret, err := s.cipher.Open(user.mfaSecret)
	if err != nil {
		return err
	}
	if !totp.Validate(strings.TrimSpace(code), string(secret)) {
		return ErrInvalidMFACode
	}
	if err := s.repo.ActivateMFA(ctx, userID); err != nil {
		return err
	}
	s.notifySecurity(ctx, userID, "account.mfa_enrolled",
		[]notify.Fact{{Label: "Quando", Value: time.Now().Format("02/01/2006 15:04")}}, nil, "")
	return s.repo.LogActivity(ctx, &userID, "user", "auth.mfa_enabled", "user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)
}

func (s *Service) DisableMFA(ctx context.Context, userID uuid.UUID, password, code string, meta RequestMeta) error {
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	ok, err := crypto.VerifyPassword(password, user.passwordHash)
	if err != nil || !ok {
		return ErrInvalidCredentials
	}
	valid, err := s.checkMFACode(ctx, user, code)
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidMFACode
	}
	principal, err := s.repo.Principal(ctx, userID)
	if err != nil {
		return err
	}
	if principal.RequiresMFA() {
		return ErrMFARequired
	}
	if err := s.repo.DisableMFA(ctx, userID); err != nil {
		return err
	}
	s.notifySecurity(ctx, userID, "account.mfa_disabled",
		[]notify.Fact{{Label: "Quando", Value: time.Now().Format("02/01/2006 15:04")}}, nil, "/configuracoes")
	return s.repo.LogActivity(ctx, &userID, "user", "auth.mfa_disabled", "user", userID.String(), meta.IP, meta.UserAgent, meta.RequestID)
}

func (s *Service) EnrollWithSetupToken(ctx context.Context, setupToken string) (*EnrollResult, error) {
	userID, err := s.tokens.Parse(setupToken, purposeSetup)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if user.MFAEnabled {
		return nil, ErrInvalidCredentials
	}
	return s.EnrollMFA(ctx, user.ID, user.Email)
}

func (s *Service) ActivateWithSetupToken(ctx context.Context, setupToken, code string, meta RequestMeta) (*LoginResult, error) {
	userID, err := s.tokens.Parse(setupToken, purposeSetup)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	if err := s.ActivateMFA(ctx, userID, code, meta); err != nil {
		return nil, err
	}
	return s.issueSession(ctx, userID, meta)
}

func (s *Service) ListSessions(ctx context.Context, userID uuid.UUID) ([]Session, error) {
	return s.repo.ListSessions(ctx, userID)
}

func (s *Service) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	owner, err := s.repo.SessionOwner(ctx, sessionID)
	if err != nil {
		return err
	}
	if owner != userID {
		return ErrNotFound
	}
	return s.repo.RevokeSession(ctx, sessionID, "user_revoked")
}

func (s *Service) Repository() *Repository {
	return s.repo
}
