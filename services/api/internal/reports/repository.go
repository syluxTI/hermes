package reports

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

type Repository struct {
	mailer   notify.Dispatcher
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

const reportSelect = `
	SELECT r.id, r.report_type, r.format, r.status, r.client_id, r.company_id, r.filters, r.sources,
	       r.methodology, r.limitations, r.notes, r.period_start::text, r.period_end::text, r.row_count,
	       r.storage_key, r.file_name, r.file_size, r.checksum_sha256::text, r.failure_reason,
	       r.scope_all, r.scope_client_ids::text[], r.generated_by, coalesce(u.full_name, ''),
	       r.requested_at, r.generated_at, r.expires_at, r.updated_at
	FROM reports r
	LEFT JOIN users u ON u.id = r.generated_by`

func scanReport(row pgx.Row) (*Report, error) {
	var r Report
	var filters, sources []byte
	var scopeIDs []string
	err := row.Scan(&r.ID, &r.ReportType, &r.Format, &r.Status, &r.ClientID, &r.CompanyID, &filters, &sources,
		&r.Methodology, &r.Limitations, &r.Notes, &r.PeriodStart, &r.PeriodEnd, &r.RowCount,
		&r.storageKey, &r.FileName, &r.FileSize, &r.ChecksumSHA256, &r.FailureReason,
		&r.scopeAll, &scopeIDs, &r.RequestedBy.ID, &r.RequestedBy.FullName,
		&r.RequestedAt, &r.GeneratedAt, &r.ExpiresAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	// UseNumber: um número gravado nos filtros nunca passa por float ao ser relido.
	decoder := json.NewDecoder(bytes.NewReader(filters))
	decoder.UseNumber()
	if err := decoder.Decode(&r.Filters); err != nil {
		return nil, fmt.Errorf("filtros do relatório ilegíveis: %w", err)
	}
	if r.Filters == nil {
		r.Filters = map[string]any{}
	}
	if err := json.Unmarshal(sources, &r.Sources); err != nil {
		return nil, fmt.Errorf("fontes do relatório ilegíveis: %w", err)
	}
	if r.Sources == nil {
		r.Sources = []Source{}
	}
	for _, raw := range scopeIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("escopo do relatório ilegível: %w", err)
		}
		r.scopeClientIDs = append(r.scopeClientIDs, id)
	}
	r.DownloadAvailable = r.Status == StatusReady && !r.expired(time.Now())
	return &r, nil
}

func getTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Report, error) {
	query := reportSelect + ` WHERE r.id = $1`
	if lock {
		query += ` FOR UPDATE OF r`
	}
	report, err := scanReport(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return report, err
}

// Get devolve o relatório se ele é visível no escopo: do próprio autor, de um cliente da carteira
// ou qualquer um para escopo irrestrito (política reports_scope).
func (r *Repository) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Report, error) {
	var report *Report
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		report, err = getTx(ctx, tx, id, false)
		return err
	})
	return report, err
}

// List devolve o histórico, do mais recente para o mais antigo, com cursor estável sob inserção.
func (r *Repository) List(ctx context.Context, scope db.Scope, f ListFilter) ([]Report, *httpx.Page, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	conds := []string{"TRUE"}
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	if f.Status != "" {
		conds = append(conds, "r.status = "+next(f.Status))
	}
	if f.ReportType != "" {
		conds = append(conds, "r.report_type = "+next(f.ReportType))
	}
	if f.Format != "" {
		conds = append(conds, "r.format = "+next(f.Format))
	}
	if f.ClientID != nil {
		conds = append(conds, "r.client_id = "+next(*f.ClientID))
	}
	if f.Mine {
		if scope.UserID == nil {
			return []Report{}, &httpx.Page{}, nil
		}
		conds = append(conds, "r.generated_by = "+next(*scope.UserID))
	}
	if f.Cursor != "" {
		at, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, nil, errInvalidCursor
		}
		conds = append(conds, "(r.requested_at, r.id) < ("+next(at)+", "+next(id)+")")
	}
	query := reportSelect + ` WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY r.requested_at DESC, r.id DESC LIMIT ` + next(limit+1)

	out := []Report{}
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			report, err := scanReport(rows)
			if err != nil {
				return err
			}
			out = append(out, *report)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	page := &httpx.Page{}
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		page.HasMore = true
		page.NextCursor = encodeCursor(last.RequestedAt, last.ID)
	}
	return out, page, nil
}

var errInvalidCursor = errors.New("cursor inválido")

func encodeCursor(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func decodeCursor(cursor string) (time.Time, uuid.UUID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	left, right, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, errInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, left)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	id, err := uuid.Parse(right)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	return at, id, nil
}

// targets são as referências do filtro já conferidas no escopo de quem pede.
type targets struct {
	ClientID  *uuid.UUID
	CompanyID *uuid.UUID
}

// resolveTargets confere que cliente, empresa, conta e ingestão citados no filtro existem no escopo
// e são coerentes entre si. Referência fora do escopo é tratada como inexistente.
func resolveTargets(ctx context.Context, tx pgx.Tx, f exportFilter) (targets, []httpx.FieldError, error) {
	var out targets
	var errs []httpx.FieldError
	fail := func(field, code string) {
		errs = append(errs, httpx.FieldError{Field: "filters." + field, Code: code})
	}
	// adopt registra o cliente dono de uma referência; divergência entre referências é erro.
	adopt := func(field string, clientID uuid.UUID) {
		if out.ClientID == nil {
			out.ClientID = &clientID
			return
		}
		if *out.ClientID != clientID {
			fail(field, "client_mismatch")
		}
	}

	if id := f.Tx.ClientID; id != nil {
		var found uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM clients WHERE id = $1 AND deleted_at IS NULL`, *id).Scan(&found)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			fail("client_id", "not_found")
		case err != nil:
			return out, nil, err
		default:
			adopt("client_id", found)
		}
	}
	if id := f.Tx.CompanyID; id != nil {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id FROM companies WHERE id = $1`, *id).Scan(&clientID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			fail("company_id", "not_found")
		case err != nil:
			return out, nil, err
		default:
			adopt("company_id", clientID)
			company := *id
			out.CompanyID = &company
		}
	}
	if id := f.Tx.FinancialAccountID; id != nil {
		var clientID, companyID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id, company_id FROM financial_accounts WHERE id = $1`, *id).
			Scan(&clientID, &companyID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			fail("financial_account_id", "not_found")
		case err != nil:
			return out, nil, err
		default:
			adopt("financial_account_id", clientID)
			if out.CompanyID != nil && *out.CompanyID != companyID {
				fail("financial_account_id", "company_mismatch")
			}
		}
	}
	if id := f.Tx.IngestionID; id != nil {
		var clientID, companyID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id, company_id FROM ingestions WHERE id = $1`, *id).
			Scan(&clientID, &companyID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			fail("ingestion_id", "not_found")
		case err != nil:
			return out, nil, err
		default:
			adopt("ingestion_id", clientID)
			if out.CompanyID != nil && *out.CompanyID != companyID {
				fail("ingestion_id", "company_mismatch")
			}
		}
	}
	return out, errs, nil
}

type newReport struct {
	Type        string
	Format      string
	Targets     targets
	Filters     map[string]any
	Sources     []Source
	Methodology string
	Limitations string
	Notes       *string
	PeriodStart *string
	PeriodEnd   *string
	Scope       db.Scope
}

func insertReport(ctx context.Context, tx pgx.Tx, n newReport) (uuid.UUID, error) {
	filters, err := json.Marshal(n.Filters)
	if err != nil {
		return uuid.Nil, err
	}
	sources, err := json.Marshal(n.Sources)
	if err != nil {
		return uuid.Nil, err
	}
	scopeIDs := make([]string, 0, len(n.Scope.ClientIDs))
	if !n.Scope.All {
		for _, id := range n.Scope.ClientIDs {
			scopeIDs = append(scopeIDs, id.String())
		}
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO reports (client_id, company_id, report_type, format, filters, sources, methodology,
		                     limitations, notes, period_start, period_end, status, scope_all,
		                     scope_client_ids, generated_by)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7, $8, $9, $10::date, $11::date, 'queued', $12,
		        $13::uuid[], $14)
		RETURNING id`,
		n.Targets.ClientID, n.Targets.CompanyID, n.Type, n.Format, string(filters), string(sources),
		n.Methodology, n.Limitations, n.Notes, n.PeriodStart, n.PeriodEnd, n.Scope.All, scopeIDs,
		*n.Scope.UserID).Scan(&id)
	return id, err
}

type logEntry struct {
	ClientID  *uuid.UUID
	ActorID   *uuid.UUID
	ActorType string
	Action    string
	ReportID  uuid.UUID
	Before    any
	After     any
	RequestID string
	IP        string
	UserAgent string
}

func writeLog(ctx context.Context, tx pgx.Tx, e logEntry) error {
	encode := func(value any) (*string, error) {
		if value == nil {
			return nil, nil
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		text := string(raw)
		return &text, nil
	}
	before, err := encode(e.Before)
	if err != nil {
		return err
	}
	after, err := encode(e.After)
	if err != nil {
		return err
	}
	var ip *string
	if parsed := net.ParseIP(e.IP); parsed != nil {
		text := parsed.String()
		ip = &text
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id,
		                           before, after, request_id, ip, user_agent)
		VALUES ($1, $2, $3, $4, 'report', $5, $6::jsonb, $7::jsonb, nullif($8, ''), $9::inet, nullif($10, ''))`,
		e.ClientID, e.ActorID, e.ActorType, e.Action, e.ReportID.String(), before, after, e.RequestID, ip,
		e.UserAgent)
	return err
}

// claim marca o relatório como em execução. Roda sem restrição de escopo: o worker precisa
// atualizar a linha de qualquer usuário. proceed é falso quando não há nada a gerar.
func (r *Repository) claim(ctx context.Context, id uuid.UUID) (report *Report, proceed bool, err error) {
	err = r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		report, err = getTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if report.Status == StatusReady || report.Status == StatusExpired {
			return nil
		}
		proceed = true
		_, err = tx.Exec(ctx,
			`UPDATE reports SET status = 'running', failure_reason = NULL WHERE id = $1`, id)
		return err
	})
	return report, proceed, err
}

type readyFile struct {
	Key         string
	FileName    string
	Size        int64
	Checksum    string
	Rows        int
	Sources     []Source
	GeneratedAt time.Time
	ExpiresAt   time.Time
}

// markReady só conclui um relatório que continua em execução: se ele foi excluído no meio do caminho,
// devolve false e o arquivo recém-gravado deve ser descartado. A referência ao objeto é criada sob
// a trava da chave, depois de confirmar (probe) que o objeto não foi removido por quem liberava
// outro registro de mesmo conteúdo.
func (r *Repository) markReady(ctx context.Context, report *Report, file readyFile,
	probe func(ctx context.Context) error) (bool, error) {
	sources, err := json.Marshal(file.Sources)
	if err != nil {
		return false, err
	}
	done := false
	err = r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, keyLock, file.Key); err != nil {
			return err
		}
		if probe != nil {
			if err := probe(ctx); err != nil {
				return fmt.Errorf("o arquivo gerado não está mais no armazenamento: %w", err)
			}
		}
		tag, err := tx.Exec(ctx, `
			UPDATE reports
			SET status = 'ready', storage_key = $2, file_name = $3, file_size = $4, checksum_sha256 = $5,
			    row_count = $6, sources = $7::jsonb, generated_at = $8, expires_at = $9, failure_reason = NULL
			WHERE id = $1 AND status = 'running'`,
			report.ID, file.Key, file.FileName, file.Size, file.Checksum, file.Rows, string(sources),
			file.GeneratedAt, file.ExpiresAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		done = true
		actor := report.RequestedBy.ID
		if err := writeLog(ctx, tx, logEntry{
			ClientID: report.ClientID, ActorID: &actor, ActorType: "worker", Action: "reports.generated",
			ReportID: report.ID,
			After: map[string]any{"row_count": file.Rows, "file_size": file.Size,
				"checksum_sha256": file.Checksum, "format": report.Format},
		}); err != nil {
			return err
		}
		if r.mailer == nil {
			return nil
		}
		return r.mailer.EnqueueToUserTx(ctx, tx, actor, notify.Request{
			Template:   "report.ready",
			ClientID:   report.ClientID,
			EntityType: "report",
			EntityID:   report.ID.String(),
			Facts: []notify.Fact{
				{Label: "Arquivo", Value: file.FileName, Mono: true},
				{Label: "Linhas", Value: strconv.FormatInt(int64(file.Rows), 10), Mono: true},
				{Label: "Disponível até", Value: file.ExpiresAt.Format("02/01/2006 15:04"), Mono: true},
			},
			ActionPath: "/relatorios",
		})
	})
	return done, err
}

func (r *Repository) markFailed(ctx context.Context, id uuid.UUID, reason string) error {
	return r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE reports SET status = 'failed', failure_reason = $2 WHERE id = $1 AND status = 'running'`,
			id, reason)
		return err
	})
}

// keyLock é a mesma trava por objeto do armazenamento usada pela ingestão (ingestion.keyLock):
// serializa quem cria referência a um objeto e quem o remove. As duas expressões têm de ser idênticas.
const keyLock = `SELECT pg_advisory_xact_lock(hashtextextended('hermes.storage:' || $1, 0))`

// withKeyLock executa fn numa transação irrestrita que segura a trava do objeto até o fim.
func (r *Repository) withKeyLock(ctx context.Context, key string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, keyLock, key); err != nil {
			return err
		}
		return fn(ctx, tx)
	})
}

// keyInUse diz se outro registro ainda aponta para o mesmo objeto. O armazenamento é endereçado por
// conteúdo: dois relatórios idênticos — ou um relatório e o original de uma ingestão — compartilham a
// chave, e apagar o objeto de um destruiria o do outro. Chame com a trava da chave.
func keyInUse(ctx context.Context, tx pgx.Tx, key string, except uuid.UUID) (bool, error) {
	var inUse bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM reports WHERE storage_key = $1 AND id <> $2)
		    OR EXISTS (SELECT 1 FROM ingestions WHERE storage_key = $1)`, key, except).Scan(&inUse)
	return inUse, err
}

// failOrphans marca como falhos os relatórios em fila ou em execução sem tarefa viva (queued ou
// running) na fila de relatórios, e troca o motivo dos falhos que ainda anunciam repetição
// (retrying) quando a tarefa já não existe. only restringe aos relatórios informados.
func (r *Repository) failOrphans(ctx context.Context, only []uuid.UUID, retrying, reason string) (int, error) {
	changed := 0
	err := r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id, r.client_id, r.status FROM reports r
			WHERE (r.status IN ('queued', 'running') OR (r.status = 'failed' AND r.failure_reason = $2))
			  AND ($1::uuid[] IS NULL OR r.id = ANY($1))
			  AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.queue = $3 AND t.status IN ('queued', 'running')
			                  AND t.payload->>'report_id' = r.id::text)
			ORDER BY r.requested_at LIMIT 500 FOR UPDATE OF r SKIP LOCKED`, only, retrying, QueueName)
		if err != nil {
			return err
		}
		type orphan struct {
			id       uuid.UUID
			clientID *uuid.UUID
			status   string
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (orphan, error) {
			var o orphan
			err := row.Scan(&o.id, &o.clientID, &o.status)
			return o, err
		})
		if err != nil {
			return err
		}
		for _, item := range items {
			if _, err := tx.Exec(ctx,
				`UPDATE reports SET status = 'failed', failure_reason = $2 WHERE id = $1`, item.id, reason); err != nil {
				return err
			}
			if err := writeLog(ctx, tx, logEntry{ClientID: item.clientID, ActorType: "system",
				Action: "reports.failed", ReportID: item.id,
				Before: map[string]any{"status": item.status},
				After:  map[string]any{"status": StatusFailed, "failure_reason": reason}}); err != nil {
				return err
			}
			changed++
		}
		return nil
	})
	return changed, err
}

func (r *Repository) expirationDays(ctx context.Context) int {
	var raw string
	err := r.database.Pool().QueryRow(ctx,
		`SELECT value #>> '{}' FROM instance_settings WHERE key = 'reports.expiration_days'`).Scan(&raw)
	if err != nil {
		return defaultExpirationDays
	}
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || days <= 0 || days > 3650 {
		return defaultExpirationDays
	}
	return days
}

type expiredFile struct {
	ReportID uuid.UUID
	Key      string
}

// expireDue marca como expirados os relatórios prontos cujo prazo venceu e devolve os arquivos a remover.
func (r *Repository) expireDue(ctx context.Context, now time.Time, limit int) ([]expiredFile, error) {
	var out []expiredFile
	err := r.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, client_id, coalesce(storage_key, '') FROM reports
			WHERE status = 'ready' AND expires_at <= $1
			ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
		if err != nil {
			return err
		}
		type due struct {
			id       uuid.UUID
			clientID *uuid.UUID
			key      string
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (due, error) {
			var d due
			err := row.Scan(&d.id, &d.clientID, &d.key)
			return d, err
		})
		if err != nil {
			return err
		}
		for _, item := range items {
			if _, err := tx.Exec(ctx,
				`UPDATE reports SET status = 'expired', storage_key = NULL WHERE id = $1`, item.id); err != nil {
				return err
			}
			if err := writeLog(ctx, tx, logEntry{ClientID: item.clientID, ActorType: "system",
				Action: "reports.expired", ReportID: item.id}); err != nil {
				return err
			}
			if item.key != "" {
				out = append(out, expiredFile{ReportID: item.id, Key: item.key})
			}
		}
		return nil
	})
	return out, err
}

// UseMailer liga o aviso de relatório pronto. Sem ele, a geração só aparece dentro da plataforma.
func (r *Repository) UseMailer(m notify.Dispatcher) *Repository {
	r.mailer = m
	return r
}
