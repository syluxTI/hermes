package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// identityTolerance é o desvio máximo aceito na identidade líquido = bruto − taxas − impostos − descontos.
var identityTolerance = decimal.RequireFromString("0.01")

const (
	maxTextLength        = 500
	maxReasonLength      = 1000
	maxIdempotencyLength = 200
	maxBodyBytes         = 64 << 10
)

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// Actor é quem executa uma escrita.
type Actor struct {
	UserID   uuid.UUID
	FullName string
}

// ManualTransaction é um lançamento manual já validado.
type ManualTransaction struct {
	CompanyID          uuid.UUID
	FinancialAccountID *uuid.UUID
	Direction          string
	Kind               string
	Status             string
	GrossAmount        string
	NetAmount          *string
	FeeAmount          *string
	TaxAmount          *string
	DiscountAmount     *string
	Currency           string
	OccurredAt         time.Time
	SettledAt          *time.Time
	CompetenceDate     string
	CounterpartyName   *string
	CounterpartyTaxID  *string
	Description        string
	InstallmentNumber  *int
	InstallmentTotal   *int
	ExternalReference  *string
	Metadata           json.RawMessage
	Justification      string

	canonicalBody []byte
	requestHash   string
}

type fieldReader struct {
	fields map[string]json.RawMessage
	errs   []FieldError
}

func (r *fieldReader) fail(field, code string) {
	r.errs = append(r.errs, FieldError{Field: field, Code: code})
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null"
}

// text lê um campo de texto. Devolve nil quando ausente ou null.
func (r *fieldReader) text(name string, max int) *string {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		r.fail(name, "must_be_string")
		return nil
	}
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > max {
		r.fail(name, "too_long")
		return nil
	}
	return &value
}

// optionalText devolve nil também para texto vazio.
func (r *fieldReader) optionalText(name string, max int) *string {
	value := r.text(name, max)
	if value == nil || *value == "" {
		return nil
	}
	return value
}

// money lê um valor monetário, que só é aceito como string decimal: número JSON passaria por float.
func (r *fieldReader) money(name string) *string {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		r.fail(name, "must_be_decimal_string")
		return nil
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		r.fail(name, "must_be_decimal_string")
		return nil
	}
	amount, ok := parseAmount(value)
	if !ok {
		r.fail(name, "invalid_amount")
		return nil
	}
	fixed := amount.StringFixed(6)
	return &fixed
}

func (r *fieldReader) uuid(name string) *uuid.UUID {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		r.fail(name, "invalid_uuid")
		return nil
	}
	id, err := uuid.Parse(value)
	if err != nil {
		r.fail(name, "invalid_uuid")
		return nil
	}
	return &id
}

func (r *fieldReader) positiveInt(name string) *int {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil || value < 1 || value > 9999 {
		r.fail(name, "invalid_value")
		return nil
	}
	return &value
}

func (r *fieldReader) instant(name string) *time.Time {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		r.fail(name, "invalid_datetime")
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		r.fail(name, "invalid_datetime")
		return nil
	}
	at = at.UTC()
	return &at
}

func (r *fieldReader) civilDate(name string) *string {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		r.fail(name, "invalid_date")
		return nil
	}
	if _, err := time.Parse(time.DateOnly, value); err != nil {
		r.fail(name, "invalid_date")
		return nil
	}
	return &value
}

func (r *fieldReader) enum(name string, allowed []string) *string {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || !contains(allowed, value) {
		r.fail(name, "invalid_value")
		return nil
	}
	return &value
}

func (r *fieldReader) object(name string) json.RawMessage {
	raw, ok := r.fields[name]
	if !ok || isNull(raw) {
		return nil
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil {
		r.fail(name, "must_be_object")
		return nil
	}
	return raw
}

func decodeBody(body []byte) (map[string]json.RawMessage, error) {
	if len(body) > maxBodyBytes {
		return nil, invalid("Corpo da requisição grande demais")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, invalid("O corpo deve ser um objeto JSON")
	}
	return fields, nil
}

var manualFields = []string{"company_id", "financial_account_id", "direction", "kind", "status",
	"gross_amount", "net_amount", "fee_amount", "tax_amount", "discount_amount", "currency",
	"occurred_at", "settled_at", "competence_date", "counterparty_name", "counterparty_tax_id",
	"description", "installment_number", "installment_total", "external_reference", "metadata", "justification"}

func checkInstallments(number, total *int) bool {
	if number == nil {
		return total == nil
	}
	return total == nil || *total >= *number
}

// ParseManualTransaction valida o corpo de um lançamento manual.
func ParseManualTransaction(body []byte) (*ManualTransaction, error) {
	fields, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	r := &fieldReader{fields: fields}
	for name := range fields {
		if !contains(manualFields, name) {
			r.fail(name, "unknown_field")
		}
	}
	required := func(name string) {
		if raw, ok := fields[name]; !ok || isNull(raw) {
			r.fail(name, "required")
		}
	}

	var in ManualTransaction
	companyID := r.uuid("company_id")
	required("company_id")
	if companyID != nil {
		in.CompanyID = *companyID
	}
	in.FinancialAccountID = r.uuid("financial_account_id")

	direction := r.enum("direction", txfilter.Directions)
	required("direction")
	if direction != nil {
		in.Direction = *direction
	}
	in.Kind = "other"
	if kind := r.enum("kind", txfilter.Kinds); kind != nil {
		in.Kind = *kind
	}
	in.Status = "pending"
	if status := r.enum("status", txfilter.Statuses); status != nil {
		in.Status = *status
	}

	gross := r.money("gross_amount")
	required("gross_amount")
	if gross != nil {
		in.GrossAmount = *gross
	}
	in.NetAmount = r.money("net_amount")
	in.FeeAmount = r.money("fee_amount")
	in.TaxAmount = r.money("tax_amount")
	in.DiscountAmount = r.money("discount_amount")

	required("currency")
	if raw, ok := fields["currency"]; ok && !isNull(raw) {
		var currency string
		if err := json.Unmarshal(raw, &currency); err != nil || !currencyPattern.MatchString(currency) {
			r.fail("currency", "invalid_currency")
		} else {
			in.Currency = currency
		}
	}

	occurredAt := r.instant("occurred_at")
	required("occurred_at")
	if occurredAt != nil {
		in.OccurredAt = *occurredAt
	}
	in.SettledAt = r.instant("settled_at")
	if competence := r.civilDate("competence_date"); competence != nil {
		in.CompetenceDate = *competence
	} else if occurredAt != nil {
		in.CompetenceDate = occurredAt.In(txfilter.Location()).Format(time.DateOnly)
	}

	in.CounterpartyName = r.optionalText("counterparty_name", maxTextLength)
	in.CounterpartyTaxID = r.optionalText("counterparty_tax_id", 32)
	if description := r.text("description", maxTextLength); description != nil {
		in.Description = *description
	}
	in.ExternalReference = r.optionalText("external_reference", maxTextLength)
	in.InstallmentNumber = r.positiveInt("installment_number")
	in.InstallmentTotal = r.positiveInt("installment_total")
	if !checkInstallments(in.InstallmentNumber, in.InstallmentTotal) {
		r.fail("installment_total", "inconsistent_installments")
	}
	in.Metadata = r.object("metadata")

	justification := r.text("justification", maxReasonLength)
	if raw, ok := fields["justification"]; !ok || isNull(raw) || (justification != nil && *justification == "") {
		r.fail("justification", "required")
	} else if justification != nil {
		in.Justification = *justification
	}

	if len(r.errs) > 0 {
		return nil, invalid("Lançamento manual inválido: confira os campos indicados", dedupe(r.errs)...)
	}

	// Identidade BR-004: só é conferida quando todos os componentes foram informados.
	if in.NetAmount != nil && in.FeeAmount != nil && in.TaxAmount != nil && in.DiscountAmount != nil {
		grossValue := decimal.RequireFromString(in.GrossAmount)
		expected := grossValue.
			Sub(decimal.RequireFromString(*in.FeeAmount)).
			Sub(decimal.RequireFromString(*in.TaxAmount)).
			Sub(decimal.RequireFromString(*in.DiscountAmount))
		diff := decimal.RequireFromString(*in.NetAmount).Sub(expected)
		if diff.Abs().GreaterThan(identityTolerance) {
			return nil, invalid(fmt.Sprintf(
				"Os valores não fecham: bruto − taxas − impostos − descontos = %s, mas o líquido informado é %s (diferença de %s %s). Corrija os valores antes de lançar.",
				expected.StringFixed(6), *in.NetAmount, diff.StringFixed(6), in.Currency),
				FieldError{Field: "net_amount", Code: "identity_mismatch"})
		}
	}

	canonical, err := canonicalJSON(body, true)
	if err != nil {
		return nil, invalid("O corpo deve ser um objeto JSON")
	}
	in.canonicalBody = canonical
	in.requestHash = sha256Hex(canonical)
	return &in, nil
}

func dedupe(errs []FieldError) []FieldError {
	seen := map[FieldError]bool{}
	out := make([]FieldError, 0, len(errs))
	for _, e := range errs {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

// ValidateIdempotencyKey normaliza a chave de idempotência recebida no cabeçalho.
func ValidateIdempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", invalid("O cabeçalho Idempotency-Key é obrigatório para lançamento manual",
			FieldError{Field: "Idempotency-Key", Code: "required"})
	}
	if len(key) > maxIdempotencyLength {
		return "", invalid("Idempotency-Key deve ter no máximo 200 caracteres",
			FieldError{Field: "Idempotency-Key", Code: "too_long"})
	}
	return key, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func insertActivity(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, scope db.Scope, action string,
	entityID uuid.UUID, before, after any, requestID string) error {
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
	beforeJSON, err := encode(before)
	if err != nil {
		return err
	}
	afterJSON, err := encode(after)
	if err != nil {
		return err
	}
	actorType := "user"
	if scope.UserID == nil {
		actorType = "system"
	}
	var request *string
	if requestID != "" {
		request = &requestID
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO activity_logs (client_id, actor_user_id, actor_type, action, entity_type, entity_id, before, after, request_id)
		 VALUES ($1, $2, $3, $4, 'transaction', $5, $6::jsonb, $7::jsonb, $8)`,
		clientID, scope.UserID, actorType, action, entityID.String(), beforeJSON, afterJSON, request)
	return err
}

// CreateManualTransaction grava o lançamento manual, seu raw_record e a trilha em uma única transação.
// Repetir a mesma chave com o mesmo corpo devolve o registro original (created = false);
// a mesma chave com outro corpo devolve ErrIdempotencyConflict.
func (r *Repository) CreateManualTransaction(ctx context.Context, scope db.Scope, actor Actor,
	idempotencyKey string, in *ManualTransaction, requestID string) (*Transaction, bool, error) {
	var out *Transaction
	var created bool
	attempt := func() error {
		out, created = nil, false
		return r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			var clientID uuid.UUID
			err := tx.QueryRow(ctx,
				`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL`, in.CompanyID).Scan(&clientID)
			if errors.Is(err, pgx.ErrNoRows) {
				return invalid("Empresa inexistente ou fora da sua carteira",
					FieldError{Field: "company_id", Code: "not_found"})
			}
			if err != nil {
				return err
			}

			var existingID uuid.UUID
			var existingKind string
			var existingHash *string
			err = tx.QueryRow(ctx,
				`SELECT t.id, t.source_kind, rr.payload->>'request_hash'
				 FROM transactions t JOIN raw_records rr ON rr.id = t.raw_record_id
				 WHERE t.client_id = $1 AND t.idempotency_key = $2`, clientID, idempotencyKey).
				Scan(&existingID, &existingKind, &existingHash)
			if err == nil {
				if existingKind != "manual" || existingHash == nil || *existingHash != in.requestHash {
					return ErrIdempotencyConflict
				}
				t, err := getTransaction(ctx, tx, existingID, true)
				if err != nil {
					return err
				}
				out = &t
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			if in.FinancialAccountID != nil {
				if err := accountBelongs(ctx, tx, *in.FinancialAccountID, clientID, in.CompanyID, in.Currency); err != nil {
					return err
				}
			}

			payload, err := json.Marshal(map[string]any{
				"request":         json.RawMessage(in.canonicalBody),
				"request_hash":    in.requestHash,
				"idempotency_key": idempotencyKey,
				"actor":           map[string]string{"user_id": actor.UserID.String(), "full_name": actor.FullName},
				"recorded_at":     time.Now().UTC().Format(time.RFC3339Nano),
			})
			if err != nil {
				return err
			}
			// O hash é calculado sobre o conteúdo como o JSONB o guarda, para que a conferência
			// posterior (GET .../source) recalcule exatamente o mesmo valor.
			var stored string
			if err := tx.QueryRow(ctx, `SELECT $1::jsonb::text`, string(payload)).Scan(&stored); err != nil {
				return err
			}
			canonical, err := canonicalJSON([]byte(stored), true)
			if err != nil {
				return err
			}
			var creator *uuid.UUID
			if actor.UserID != uuid.Nil {
				creator = &actor.UserID
			}
			var rawID uuid.UUID
			err = tx.QueryRow(ctx,
				`INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, external_id,
					payload, payload_hash, created_by)
				 VALUES ($1, 'manual', 'manual', 'transaction', $2, $3::jsonb, $4, $5) RETURNING id`,
				clientID, idempotencyKey, stored, sha256Hex(canonical), creator).Scan(&rawID)
			if err != nil {
				return err
			}

			metadata := "{}"
			if in.Metadata != nil {
				metadata = string(in.Metadata)
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx,
				`INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
					source_record_id, raw_record_id, direction, kind, gross_amount, net_amount, fee_amount, tax_amount,
					discount_amount, currency, occurred_at, settled_at, competence_date, counterparty_name,
					counterparty_tax_id, description, installment_number, installment_total, external_reference,
					status, metadata, idempotency_key, justification, created_by)
				 VALUES ($1, $2, $3, 'manual', 'manual', $4, $5, $6, $7, $8::numeric, $9::numeric, $10::numeric,
					$11::numeric, $12::numeric, $13, $14, $15, $16::date, $17, $18, $19, $20, $21, $22, $23,
					$24::jsonb, $4, $25, $26)
				 RETURNING id`,
				clientID, in.CompanyID, in.FinancialAccountID, idempotencyKey, rawID, in.Direction, in.Kind,
				in.GrossAmount, in.NetAmount, in.FeeAmount, in.TaxAmount, in.DiscountAmount, in.Currency,
				in.OccurredAt, in.SettledAt, in.CompetenceDate, in.CounterpartyName, in.CounterpartyTaxID,
				in.Description, in.InstallmentNumber, in.InstallmentTotal, in.ExternalReference, in.Status,
				metadata, in.Justification, creator).Scan(&id)
			if err != nil {
				return err
			}
			t, err := getTransaction(ctx, tx, id, false)
			if err != nil {
				return err
			}
			if err := insertActivity(ctx, tx, clientID, scope, "transactions.created", id, nil, t, requestID); err != nil {
				return err
			}
			out = &t
			created = true
			return nil
		})
	}
	err := attempt()
	if isUniqueViolation(err) {
		// Duas requisições simultâneas com a mesma chave: a segunda encontra o registro da primeira.
		err = attempt()
	}
	if err != nil {
		return nil, false, err
	}
	return out, created, nil
}

// accountBelongs exige que a conta exista no cliente, seja da mesma empresa do lançamento e opere
// na mesma moeda: lançamento de uma empresa em conta de outra, ou em conta de outra moeda,
// distorceria saldos e conciliação.
func accountBelongs(ctx context.Context, tx pgx.Tx, accountID, clientID, companyID uuid.UUID, currency string) error {
	var accountCompany uuid.UUID
	var accountCurrency string
	err := tx.QueryRow(ctx,
		`SELECT company_id, currency::text FROM financial_accounts WHERE id = $1 AND client_id = $2 AND deleted_at IS NULL`,
		accountID, clientID).Scan(&accountCompany, &accountCurrency)
	if errors.Is(err, pgx.ErrNoRows) {
		return invalid("Conta financeira inexistente ou de outro cliente",
			FieldError{Field: "financial_account_id", Code: "not_found"})
	}
	if err != nil {
		return err
	}
	if accountCompany != companyID {
		return invalid("A conta financeira pertence a outra empresa do cliente",
			FieldError{Field: "financial_account_id", Code: "company_mismatch"})
	}
	if accountCurrency != currency {
		return invalid("A conta financeira opera em "+accountCurrency+" e o lançamento está em "+currency,
			FieldError{Field: "financial_account_id", Code: "currency_mismatch"})
	}
	return nil
}

// Campos que o PATCH aceita e campos que ele recusa por serem imutáveis.
var (
	patchFields = []string{"kind", "status", "competence_date", "counterparty_name", "counterparty_tax_id",
		"description", "external_reference", "installment_number", "installment_total", "financial_account_id",
		"metadata"}
	immutableFields = []string{"gross_amount", "net_amount", "fee_amount", "tax_amount", "discount_amount",
		"currency", "direction", "occurred_at", "settled_at", "source_kind", "source_system", "source_record_id",
		"raw_record_id", "ingestion_id", "integration_sync_id", "idempotency_key", "client_id", "company_id",
		"justification", "id", "created_at", "created_by", "updated_at", "deleted_at"}
)

// TransactionPatch é uma alteração de classificação já validada.
// Em Set, valor nil significa limpar o campo.
type TransactionPatch struct {
	Set      map[string]any
	Metadata map[string]json.RawMessage
	Reason   string
}

// ParseTransactionPatch valida o corpo do PATCH. Valores, moeda, direção, datas de ocorrência e
// origem são imutáveis: correção de valor se faz por lançamento de ajuste.
func ParseTransactionPatch(body []byte) (*TransactionPatch, error) {
	fields, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	r := &fieldReader{fields: fields}
	var immutable []FieldError
	for name := range fields {
		switch {
		case name == "reason" || contains(patchFields, name):
		case contains(immutableFields, name):
			immutable = append(immutable, FieldError{Field: name, Code: "immutable"})
		case name == "reconciliation_status":
			immutable = append(immutable, FieldError{Field: name, Code: "not_editable_here"})
		default:
			r.fail(name, "unknown_field")
		}
	}
	if len(immutable) > 0 {
		return nil, invalid("Valores, moeda, direção, datas de ocorrência e origem não podem ser alterados. "+
			"Correção de valor se faz por lançamento de ajuste; a situação de conciliação é alterada pela conciliação.",
			dedupe(immutable)...)
	}

	patch := &TransactionPatch{Set: map[string]any{}}
	reason := r.text("reason", maxReasonLength)
	if reason == nil || *reason == "" {
		r.fail("reason", "required")
	} else {
		patch.Reason = *reason
	}

	notNull := func(name string) bool {
		raw, ok := fields[name]
		if ok && isNull(raw) {
			r.fail(name, "required")
			return false
		}
		return ok
	}
	if notNull("kind") {
		if v := r.enum("kind", txfilter.Kinds); v != nil {
			patch.Set["kind"] = *v
		}
	}
	if notNull("status") {
		if v := r.enum("status", txfilter.Statuses); v != nil {
			patch.Set["status"] = *v
		}
	}
	if notNull("competence_date") {
		if v := r.civilDate("competence_date"); v != nil {
			patch.Set["competence_date"] = *v
		}
	}
	if notNull("description") {
		if v := r.text("description", maxTextLength); v != nil {
			patch.Set["description"] = *v
		}
	}
	nullableText := func(name string, max int) {
		if _, ok := fields[name]; !ok {
			return
		}
		before := len(r.errs)
		v := r.optionalText(name, max)
		if len(r.errs) != before {
			return
		}
		if v == nil {
			patch.Set[name] = nil
		} else {
			patch.Set[name] = *v
		}
	}
	nullableText("counterparty_name", maxTextLength)
	nullableText("counterparty_tax_id", 32)
	nullableText("external_reference", maxTextLength)
	for _, name := range []string{"installment_number", "installment_total"} {
		if _, ok := fields[name]; !ok {
			continue
		}
		before := len(r.errs)
		v := r.positiveInt(name)
		if len(r.errs) != before {
			continue
		}
		if v == nil {
			patch.Set[name] = nil
		} else {
			patch.Set[name] = *v
		}
	}
	if _, ok := fields["financial_account_id"]; ok {
		before := len(r.errs)
		v := r.uuid("financial_account_id")
		if len(r.errs) == before {
			if v == nil {
				patch.Set["financial_account_id"] = nil
			} else {
				patch.Set["financial_account_id"] = v.String()
			}
		}
	}
	if notNull("metadata") {
		if raw := r.object("metadata"); raw != nil {
			_ = json.Unmarshal(raw, &patch.Metadata)
		}
	}

	if len(r.errs) > 0 {
		return nil, invalid("Alteração inválida: confira os campos indicados", dedupe(r.errs)...)
	}
	if len(patch.Set) == 0 && patch.Metadata == nil {
		return nil, invalid("Informe ao menos um campo de classificação para alterar")
	}
	return patch, nil
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// UpdateTransaction aplica a alteração de classificação e grava before/after na trilha.
func (r *Repository) UpdateTransaction(ctx context.Context, scope db.Scope, id uuid.UUID,
	patch *TransactionPatch, requestID string) (*Transaction, error) {
	var out *Transaction
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID, companyID uuid.UUID
		var currency string
		var kind, status, competence, description, metadataText string
		var counterpartyName, counterpartyTaxID, externalReference *string
		var installmentNumber, installmentTotal *int
		var accountID *uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT client_id, kind, status, competence_date::text, description, metadata::text,
				counterparty_name, counterparty_tax_id, external_reference, installment_number, installment_total,
				financial_account_id, company_id, currency::text
			 FROM transactions WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id).
			Scan(&clientID, &kind, &status, &competence, &description, &metadataText,
				&counterpartyName, &counterpartyTaxID, &externalReference, &installmentNumber, &installmentTotal,
				&accountID, &companyID, &currency)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var accountText *string
		if accountID != nil {
			text := accountID.String()
			accountText = &text
		}
		current := map[string]any{
			"kind": kind, "status": status, "competence_date": competence, "description": description,
			"counterparty_name": deref(counterpartyName), "counterparty_tax_id": deref(counterpartyTaxID),
			"external_reference": deref(externalReference), "installment_number": deref(installmentNumber),
			"installment_total": deref(installmentTotal), "financial_account_id": deref(accountText),
		}

		before := map[string]any{}
		after := map[string]any{}
		for name, value := range patch.Set {
			if !jsonEqual(current[name], value) {
				before[name] = current[name]
				after[name] = value
			}
		}

		merged := func(name string) *int {
			value := current[name]
			if v, ok := after[name]; ok {
				value = v
			}
			if n, ok := value.(int); ok {
				return &n
			}
			return nil
		}
		if !checkInstallments(merged("installment_number"), merged("installment_total")) {
			return invalid("Parcelas incoerentes: o total exige o número da parcela e não pode ser menor que ele",
				FieldError{Field: "installment_total", Code: "inconsistent_installments"})
		}
		if value, ok := after["financial_account_id"]; ok && value != nil {
			accountID, err := uuid.Parse(value.(string))
			if err != nil {
				return invalid("Conta financeira inválida", FieldError{Field: "financial_account_id", Code: "invalid_uuid"})
			}
			if err := accountBelongs(ctx, tx, accountID, clientID, companyID, currency); err != nil {
				return err
			}
		}

		if patch.Metadata != nil {
			var old map[string]json.RawMessage
			if err := json.Unmarshal([]byte(metadataText), &old); err != nil || old == nil {
				old = map[string]json.RawMessage{}
			}
			next := make(map[string]json.RawMessage, len(old)+len(patch.Metadata))
			for k, v := range old {
				next[k] = v
			}
			for k, v := range patch.Metadata {
				next[k] = v
			}
			var oldCanonical, nextCanonical any
			oldRaw, _ := json.Marshal(old)
			nextRaw, _ := json.Marshal(next)
			_ = json.Unmarshal(oldRaw, &oldCanonical)
			_ = json.Unmarshal(nextRaw, &nextCanonical)
			if !jsonEqual(oldCanonical, nextCanonical) {
				before["metadata"] = old
				after["metadata"] = next
			}
		}

		if len(after) > 0 {
			columns := make([]string, 0, len(after))
			for name := range after {
				columns = append(columns, name)
			}
			sort.Strings(columns)
			casts := map[string]string{"competence_date": "::date", "financial_account_id": "::uuid", "metadata": "::jsonb"}
			sets := make([]string, 0, len(columns))
			args := []any{id}
			for _, name := range columns {
				value := after[name]
				if name == "metadata" {
					raw, err := json.Marshal(value)
					if err != nil {
						return err
					}
					value = string(raw)
				}
				args = append(args, value)
				sets = append(sets, fmt.Sprintf("%s = $%d%s", name, len(args), casts[name]))
			}
			if _, err := tx.Exec(ctx,
				`UPDATE transactions SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...); err != nil {
				return err
			}
			after["reason"] = patch.Reason
			if err := insertActivity(ctx, tx, clientID, scope, "transactions.updated", id, before, after, requestID); err != nil {
				return err
			}
		}

		t, err := getTransaction(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if t.Ingestion, err = getIngestionDigest(ctx, tx, t.IngestionID); err != nil {
			return err
		}
		out = &t
		return nil
	})
	return out, err
}

// ValidateReason normaliza o motivo obrigatório de uma exclusão.
func ValidateReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if reason == "" {
		return "", invalid("Informe o motivo da exclusão", FieldError{Field: "reason", Code: "required"})
	}
	if utf8.RuneCountInString(reason) > maxReasonLength {
		return "", invalid("O motivo deve ter no máximo 1000 caracteres", FieldError{Field: "reason", Code: "too_long"})
	}
	return reason, nil
}

// DeleteTransaction exclui logicamente um lançamento manual. Dado importado nunca é apagado.
func (r *Repository) DeleteTransaction(ctx context.Context, scope db.Scope, id uuid.UUID, reason, requestID string) error {
	return r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		var sourceKind string
		err := tx.QueryRow(ctx,
			`SELECT client_id, source_kind FROM transactions WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id).
			Scan(&clientID, &sourceKind)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if sourceKind != "manual" {
			return ErrImportedImmutable
		}
		var deletedAt time.Time
		if err := tx.QueryRow(ctx,
			`UPDATE transactions SET deleted_at = now() WHERE id = $1 RETURNING deleted_at`, id).Scan(&deletedAt); err != nil {
			return err
		}
		return insertActivity(ctx, tx, clientID, scope, "transactions.deleted", id,
			map[string]any{"deleted_at": nil},
			map[string]any{"deleted_at": deletedAt.UTC().Format(time.RFC3339Nano), "reason": reason}, requestID)
	})
}
