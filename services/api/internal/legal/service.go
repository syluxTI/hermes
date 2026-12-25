package legal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

type Service struct {
	database   *db.DB
	refreshTTL time.Duration
	logger     *slog.Logger
}

func NewService(database *db.DB, refreshTTL time.Duration, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{database: database, refreshTTL: refreshTTL, logger: logger}
}

func (s *Service) RefreshTTL() time.Duration { return s.refreshTTL }

const documentColumns = `id, kind, version, title, summary, body, content_sha256, requires_acceptance,
	effective_from, published_at, retired_at, counsel_reviewed_at, counsel_reviewed_by`

func scanDocument(row pgx.Row) (Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.Kind, &d.Version, &d.Title, &d.Summary, &d.Body, &d.ContentSHA256,
		&d.RequiresAccept, &d.EffectiveFrom, &d.PublishedAt, &d.RetiredAt, &d.CounselReviewedAt,
		&d.CounselReviewedBy)
	if err != nil {
		return Document{}, err
	}
	d.KindLabel = d.Kind.Label()
	d.Slug = d.Kind.Slug()
	return d, nil
}

func (s *Service) Current(ctx context.Context, kind Kind) (Document, error) {
	row := s.database.Pool().QueryRow(ctx,
		`SELECT `+documentColumns+` FROM legal_documents WHERE kind = $1 AND retired_at IS NULL`, kind)
	doc, err := scanDocument(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNoDocument
	}
	if err != nil {
		return Document{}, fmt.Errorf("leitura do documento legal falhou: %w", err)
	}
	return doc, nil
}

func (s *Service) CurrentAll(ctx context.Context) ([]Document, error) {
	rows, err := s.database.Pool().Query(ctx,
		`SELECT `+documentColumns+` FROM legal_documents WHERE retired_at IS NULL ORDER BY kind`)
	if err != nil {
		return nil, fmt.Errorf("listagem de documentos legais falhou: %w", err)
	}
	defer rows.Close()
	documents := []Document{}
	for rows.Next() {
		doc, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		documents = append(documents, doc)
	}
	return documents, rows.Err()
}

func (s *Service) History(ctx context.Context, kind Kind) ([]Document, error) {
	rows, err := s.database.Pool().Query(ctx,
		`SELECT `+documentColumns+` FROM legal_documents WHERE kind = $1 ORDER BY effective_from DESC`, kind)
	if err != nil {
		return nil, fmt.Errorf("histórico de documento legal falhou: %w", err)
	}
	defer rows.Close()
	documents := []Document{}
	for rows.Next() {
		doc, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		doc.Body = ""
		documents = append(documents, doc)
	}
	return documents, rows.Err()
}

func (s *Service) EnsureSeeded(ctx context.Context) error {
	for _, seed := range seeds() {
		var exists bool
		err := s.database.Pool().QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM legal_documents WHERE kind = $1)`, seed.Kind).Scan(&exists)
		if err != nil {
			return fmt.Errorf("verificação de documento legal falhou: %w", err)
		}
		if exists {
			continue
		}
		_, err = s.database.Pool().Exec(ctx,
			`INSERT INTO legal_documents (kind, version, title, summary, body, content_sha256, effective_from)
			 VALUES ($1, $2, $3, $4, $5, repeat('0', 64), now())
			 ON CONFLICT (kind, version) DO NOTHING`,
			seed.Kind, seed.Version, seed.Title, seed.Summary, seed.Body)
		if err != nil {
			return fmt.Errorf("publicação inicial de %s falhou: %w", seed.Kind, err)
		}
		s.logger.Info("documento legal publicado na primeira partida",
			slog.String("kind", string(seed.Kind)), slog.String("versao", seed.Version))
	}
	return nil
}

type PublishInput struct {
	Kind          Kind
	Version       string
	Title         string
	Summary       string
	Body          string
	EffectiveFrom time.Time
	Requires      bool
}

func (s *Service) Publish(ctx context.Context, scope db.Scope, actor uuid.UUID, in PublishInput,
	trail ops.Entry) (Document, error) {
	in.Version = strings.TrimSpace(in.Version)
	in.Title = strings.TrimSpace(in.Title)
	in.Summary = strings.TrimSpace(in.Summary)
	if len(strings.TrimSpace(in.Body)) < 200 {
		return Document{}, errors.New("o corpo do documento deve ter pelo menos 200 caracteres")
	}
	if in.EffectiveFrom.IsZero() {
		in.EffectiveFrom = time.Now()
	}
	var published Document
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var previous *uuid.UUID
		var previousVersion *string
		err := tx.QueryRow(ctx,
			`SELECT id, version FROM legal_documents WHERE kind = $1 AND retired_at IS NULL`,
			in.Kind).Scan(&previous, &previousVersion)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("leitura da versão vigente falhou: %w", err)
		}
		if previous != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE legal_documents SET retired_at = now() WHERE id = $1`, *previous); err != nil {
				return fmt.Errorf("aposentadoria da versão anterior falhou: %w", err)
			}
		}
		row := tx.QueryRow(ctx,
			`INSERT INTO legal_documents (kind, version, title, summary, body, content_sha256,
				requires_acceptance, effective_from, published_by)
			 VALUES ($1, $2, $3, $4, $5, repeat('0', 64), $6, $7, $8)
			 RETURNING `+documentColumns,
			in.Kind, in.Version, in.Title, in.Summary, in.Body, in.Requires, in.EffectiveFrom, actor)
		published, err = scanDocument(row)
		if err != nil {
			return fmt.Errorf("publicação do documento legal falhou: %w", err)
		}
		trail.Action = "legal.document.published"
		trail.EntityType = "legal_document"
		trail.EntityID = published.ID.String()
		trail.Before = map[string]any{"version": previousVersion}
		trail.After = map[string]any{
			"kind": string(in.Kind), "version": published.Version,
			"content_sha256": published.ContentSHA256, "requires_acceptance": published.RequiresAccept,
		}
		return ops.LogTx(ctx, tx, trail)
	})
	if err != nil {
		return Document{}, err
	}
	return published, nil
}

func (s *Service) Pending(ctx context.Context, userID uuid.UUID) ([]Pending, error) {
	rows, err := s.database.Pool().Query(ctx,
		`SELECT d.kind, d.version, d.title, d.summary, d.content_sha256,
		        EXISTS (SELECT 1 FROM legal_acceptances p WHERE p.user_id = $1 AND p.kind = d.kind) AS had_previous
		   FROM legal_documents d
		   LEFT JOIN legal_acceptances a ON a.document_id = d.id AND a.user_id = $1
		  WHERE d.retired_at IS NULL
		    AND d.requires_acceptance
		    AND d.effective_from <= now()
		    AND a.id IS NULL
		  ORDER BY d.kind`, userID)
	if err != nil {
		return nil, fmt.Errorf("verificação de aceites pendentes falhou: %w", err)
	}
	defer rows.Close()
	pending := []Pending{}
	for rows.Next() {
		var item Pending
		var hadPrevious bool
		if err := rows.Scan(&item.Kind, &item.Version, &item.Title, &item.Summary,
			&item.ContentSHA256, &hadPrevious); err != nil {
			return nil, err
		}
		item.KindLabel = item.Kind.Label()
		item.Slug = item.Kind.Slug()
		item.Reason = ContextFirstAccess
		if hadPrevious {
			item.Reason = ContextNewVersion
		}
		pending = append(pending, item)
	}
	return pending, rows.Err()
}

func (s *Service) HasPending(ctx context.Context, userID uuid.UUID) (bool, error) {
	var pending bool
	err := s.database.Pool().QueryRow(ctx,
		`SELECT EXISTS (
		    SELECT 1 FROM legal_documents d
		     WHERE d.retired_at IS NULL AND d.requires_acceptance AND d.effective_from <= now()
		       AND NOT EXISTS (SELECT 1 FROM legal_acceptances a
		                        WHERE a.document_id = d.id AND a.user_id = $1))`, userID).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("verificação de aceite pendente falhou: %w", err)
	}
	return pending, nil
}

type AcceptInput struct {
	Kind          Kind
	Version       string
	ContentSHA256 string
	Context       string
}

func (s *Service) Accept(ctx context.Context, scope db.Scope, userID uuid.UUID, in AcceptInput,
	trail ops.Entry) (Acceptance, error) {
	current, err := s.Current(ctx, in.Kind)
	if err != nil {
		return Acceptance{}, err
	}
	if strings.TrimSpace(in.Version) != current.Version {
		return Acceptance{}, ErrStaleVersion
	}
	if !strings.EqualFold(strings.TrimSpace(in.ContentSHA256), current.ContentSHA256) {
		return Acceptance{}, ErrContentMismatch
	}
	acceptContext := in.Context
	switch acceptContext {
	case ContextFirstAccess, ContextNewVersion, ContextSettings:
	default:
		acceptContext = ContextSettings
	}
	var acceptance Acceptance
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		const returning = `id, kind, version, content_sha256, context, accepted_at, host(ip), user_agent`
		scan := func(row pgx.Row) error {
			return row.Scan(&acceptance.ID, &acceptance.Kind, &acceptance.Version, &acceptance.ContentSHA256,
				&acceptance.Context, &acceptance.AcceptedAt, &acceptance.IP, &acceptance.UserAgent)
		}
		err := scan(tx.QueryRow(ctx,
			`INSERT INTO legal_acceptances (user_id, document_id, kind, version, content_sha256,
				context, ip, user_agent, request_id)
			 VALUES ($1, $2, $3, $4, $5, $6, nullif($7, '')::inet, nullif($8, ''), nullif($9, ''))
			 ON CONFLICT (user_id, document_id) DO NOTHING
			 RETURNING `+returning,
			userID, current.ID, current.Kind, current.Version, current.ContentSHA256, acceptContext,
			trail.IP, trail.UserAgent, trail.RequestID))
		if errors.Is(err, pgx.ErrNoRows) {
			if err := scan(tx.QueryRow(ctx,
				`SELECT `+returning+` FROM legal_acceptances WHERE user_id = $1 AND document_id = $2`,
				userID, current.ID)); err != nil {
				return fmt.Errorf("leitura do aceite já registrado falhou: %w", err)
			}
			acceptance.KindLabel = acceptance.Kind.Label()
			acceptance.Current = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("registro de aceite falhou: %w", err)
		}
		acceptance.KindLabel = acceptance.Kind.Label()
		acceptance.Current = true
		trail.Action = "legal.acceptance.recorded"
		trail.EntityType = "legal_acceptance"
		trail.EntityID = acceptance.ID.String()
		trail.After = map[string]any{
			"kind": string(current.Kind), "version": current.Version,
			"content_sha256": current.ContentSHA256, "context": acceptContext,
		}
		return ops.LogTx(ctx, tx, trail)
	})
	if err != nil {
		return Acceptance{}, err
	}
	return acceptance, nil
}

func (s *Service) Acceptances(ctx context.Context, userID uuid.UUID) ([]Acceptance, error) {
	rows, err := s.database.Pool().Query(ctx,
		`SELECT a.id, a.kind, a.version, a.content_sha256, a.context, a.accepted_at,
		        host(a.ip), a.user_agent, d.retired_at IS NULL AS current
		   FROM legal_acceptances a
		   JOIN legal_documents d ON d.id = a.document_id
		  WHERE a.user_id = $1
		  ORDER BY a.accepted_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("listagem de aceites falhou: %w", err)
	}
	defer rows.Close()
	acceptances := []Acceptance{}
	for rows.Next() {
		var a Acceptance
		if err := rows.Scan(&a.ID, &a.Kind, &a.Version, &a.ContentSHA256, &a.Context, &a.AcceptedAt,
			&a.IP, &a.UserAgent, &a.Current); err != nil {
			return nil, err
		}
		a.KindLabel = a.Kind.Label()
		acceptances = append(acceptances, a)
	}
	return acceptances, rows.Err()
}

func (s *Service) CookieState(ctx context.Context, visitorID *uuid.UUID) (CookieState, error) {
	policy, err := s.Current(ctx, KindCookies)
	if err != nil {
		return CookieState{}, err
	}
	state := CookieState{
		PolicyVersion: policy.Version,
		PolicySHA256:  policy.ContentSHA256,
		Categories:    Catalog(s.refreshTTL),
		NeedsDecision: true,
	}
	if visitorID == nil {
		return state, nil
	}
	consent, err := s.currentConsent(ctx, *visitorID)
	if err != nil {
		return CookieState{}, err
	}
	state.Consent = consent
	if consent != nil && consent.PolicyVersion == policy.Version && consent.Decision != DecisionWithdrawn {
		state.NeedsDecision = false
	}
	return state, nil
}

func (s *Service) currentConsent(ctx context.Context, visitorID uuid.UUID) (*CookieConsent, error) {
	row := s.database.Pool().QueryRow(ctx,
		`SELECT id, visitor_id, user_id, policy_version, decision, necessary, preferences,
		        recorded_at, superseded_at, host(ip), user_agent
		   FROM cookie_consents WHERE visitor_id = $1 AND superseded_at IS NULL`, visitorID)
	var c CookieConsent
	err := row.Scan(&c.ID, &c.VisitorID, &c.UserID, &c.PolicyVersion, &c.Decision, &c.Necessary,
		&c.Preferences, &c.RecordedAt, &c.SupersededAt, &c.IP, &c.UserAgent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("leitura do consentimento de cookies falhou: %w", err)
	}
	return &c, nil
}

type ConsentInput struct {
	VisitorID   uuid.UUID
	UserID      *uuid.UUID
	Decision    string
	Preferences bool
}

func (s *Service) RecordCookieConsent(ctx context.Context, in ConsentInput,
	trail ops.Entry) (CookieConsent, error) {
	if err := ValidDecision(in.Decision, in.Preferences); err != nil {
		return CookieConsent{}, err
	}
	policy, err := s.Current(ctx, KindCookies)
	if err != nil {
		return CookieConsent{}, err
	}
	scope := db.UnrestrictedScope(in.UserID)
	var recorded CookieConsent
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var previous *uuid.UUID
		var previousDecision *string
		err := tx.QueryRow(ctx,
			`SELECT id, decision FROM cookie_consents WHERE visitor_id = $1 AND superseded_at IS NULL FOR UPDATE`,
			in.VisitorID).Scan(&previous, &previousDecision)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("leitura do consentimento vigente falhou: %w", err)
		}
		if previous != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE cookie_consents SET superseded_at = now() WHERE id = $1`, *previous); err != nil {
				return fmt.Errorf("aposentadoria do consentimento anterior falhou: %w", err)
			}
		}
		row := tx.QueryRow(ctx,
			`INSERT INTO cookie_consents (visitor_id, user_id, policy_id, policy_version, decision,
				preferences, ip, user_agent, request_id)
			 VALUES ($1, $2, $3, $4, $5, $6, nullif($7, '')::inet, nullif($8, ''), nullif($9, ''))
			 RETURNING id, visitor_id, user_id, policy_version, decision, necessary, preferences,
			           recorded_at, superseded_at, host(ip), user_agent`,
			in.VisitorID, in.UserID, policy.ID, policy.Version, in.Decision, in.Preferences,
			trail.IP, trail.UserAgent, trail.RequestID)
		if err := row.Scan(&recorded.ID, &recorded.VisitorID, &recorded.UserID, &recorded.PolicyVersion,
			&recorded.Decision, &recorded.Necessary, &recorded.Preferences, &recorded.RecordedAt,
			&recorded.SupersededAt, &recorded.IP, &recorded.UserAgent); err != nil {
			return fmt.Errorf("registro do consentimento falhou: %w", err)
		}
		trail.Action = "legal.cookie_consent.recorded"
		trail.EntityType = "cookie_consent"
		trail.EntityID = recorded.ID.String()
		trail.Before = map[string]any{"decision": previousDecision}
		trail.After = map[string]any{
			"decision": recorded.Decision, "preferences": recorded.Preferences,
			"policy_version": recorded.PolicyVersion, "visitor_id": recorded.VisitorID.String(),
		}
		if trail.ActorUserID == nil {
			trail.ActorType = "system"
		}
		return ops.LogTx(ctx, tx, trail)
	})
	if err != nil {
		return CookieConsent{}, err
	}
	return recorded, nil
}

func (s *Service) ConsentHistory(ctx context.Context, visitorID uuid.UUID) ([]CookieConsent, error) {
	rows, err := s.database.Pool().Query(ctx,
		`SELECT id, visitor_id, user_id, policy_version, decision, necessary, preferences,
		        recorded_at, superseded_at, host(ip), user_agent
		   FROM cookie_consents WHERE visitor_id = $1 ORDER BY recorded_at DESC`, visitorID)
	if err != nil {
		return nil, fmt.Errorf("histórico de consentimento falhou: %w", err)
	}
	defer rows.Close()
	history := []CookieConsent{}
	for rows.Next() {
		var c CookieConsent
		if err := rows.Scan(&c.ID, &c.VisitorID, &c.UserID, &c.PolicyVersion, &c.Decision, &c.Necessary,
			&c.Preferences, &c.RecordedAt, &c.SupersededAt, &c.IP, &c.UserAgent); err != nil {
			return nil, err
		}
		history = append(history, c)
	}
	return history, rows.Err()
}
