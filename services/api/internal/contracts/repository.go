package contracts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 200

	pgExclusionViolation = "23P01"
	overlapConstraint    = "contract_clauses_no_overlap"

	// today é a data civil corrente no fuso da instância.
	today = `(now() AT TIME ZONE 'America/Sao_Paulo')::date`
)

// Service concentra as regras de contratos e cláusulas sobre o PostgreSQL, sempre sob o escopo do chamador.
type Service struct {
	database *db.DB
	mailer   notify.Dispatcher
}

func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// UseMailer liga o aviso de cláusula alterada por e-mail.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}

func logTx(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, actor Actor, action, entityType string,
	entityID uuid.UUID, before, after any) error {
	return ops.LogTx(ctx, tx, ops.Entry{
		ClientID: &clientID, ActorUserID: actor.UserID, Action: action, EntityType: entityType,
		EntityID: entityID.String(), Before: before, After: after,
		IP: actor.IP, UserAgent: actor.UserAgent, RequestID: actor.RequestID,
	})
}

func translateWrite(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgExclusionViolation && pgErr.ConstraintName == overlapConstraint {
		return ErrOverlap
	}
	return err
}

type pageCursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(pageCursor{At: at.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*pageCursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var cur pageCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, ErrInvalidCursor
	}
	return &cur, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likePattern(term string) string {
	return "%" + likeEscaper.Replace(term) + "%"
}

const contractSelect = `
	SELECT c.id, c.client_id, cl.legal_name, c.company_id, co.legal_name, c.title, c.counterparty_name,
	       c.counterparty_tax_id, c.counterparty_kind, c.contract_type,
	       c.financial_account_id, fa.display_name,
	       c.document_id, d.title, d.doc_type, d.current_version, d.purged_at,
	       c.signed_at::text, c.effective_from::text, c.effective_to::text, c.renewal_rule, c.termination_rule,
	       c.status, c.terminated_at::text, c.termination_reason,
	       c.termination_document_id, td.title, td.doc_type, td.current_version, td.purged_at,
	       c.notes,
	       (SELECT count(*) FROM contract_clauses x
	         WHERE x.contract_id = c.id AND x.replaced_at IS NULL AND x.validation_status <> 'rejected'),
	       (SELECT count(*) FROM contract_clauses x
	         WHERE x.contract_id = c.id AND x.replaced_at IS NULL AND x.validation_status = 'pending'),
	       (SELECT count(*) FROM contract_clause_usages u JOIN contract_clauses x ON x.id = u.clause_id
	         WHERE x.contract_id = c.id AND u.stale AND u.resolved_at IS NULL),
	       c.created_by, cu.full_name, c.created_at, c.updated_at
	  FROM contracts c
	  LEFT JOIN clients cl ON cl.id = c.client_id
	  LEFT JOIN companies co ON co.id = c.company_id
	  LEFT JOIN financial_accounts fa ON fa.id = c.financial_account_id
	  LEFT JOIN documents d ON d.id = c.document_id
	  LEFT JOIN documents td ON td.id = c.termination_document_id
	  LEFT JOIN users cu ON cu.id = c.created_by`

func documentRef(id *uuid.UUID, title, docType *string, version *int, purgedAt *time.Time) *DocumentRef {
	if id == nil || title == nil {
		return nil
	}
	ref := &DocumentRef{ID: *id, Title: *title, PurgedAt: purgedAt}
	if docType != nil {
		ref.DocType = *docType
	}
	if version != nil {
		ref.CurrentVersion = *version
	}
	return ref
}

func userRef(id *uuid.UUID, name *string) *UserRef {
	if id == nil || name == nil {
		return nil
	}
	return &UserRef{ID: *id, FullName: *name}
}

func scanContract(row pgx.Row) (*Contract, error) {
	var c Contract
	var accountName, docTitle, docType, tdTitle, tdType, creatorName *string
	var docVersion, tdVersion *int
	var docPurged, tdPurged *time.Time
	var creatorID *uuid.UUID
	err := row.Scan(&c.ID, &c.ClientID, &c.ClientName, &c.CompanyID, &c.CompanyName, &c.Title, &c.CounterpartyName,
		&c.CounterpartyTaxID, &c.CounterpartyKind, &c.ContractType,
		&c.FinancialAccountID, &accountName,
		&c.DocumentID, &docTitle, &docType, &docVersion, &docPurged,
		&c.SignedAt, &c.EffectiveFrom, &c.EffectiveTo, &c.RenewalRule, &c.TerminationRule,
		&c.Status, &c.TerminatedAt, &c.TerminationReason,
		&c.TerminationDocumentID, &tdTitle, &tdType, &tdVersion, &tdPurged,
		&c.Notes, &c.ClauseCount, &c.PendingClauseCount, &c.StaleDependentCount,
		&creatorID, &creatorName, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if c.FinancialAccountID != nil && accountName != nil {
		c.FinancialAccount = &AccountRef{ID: *c.FinancialAccountID, DisplayName: *accountName}
	}
	c.Document = documentRef(c.DocumentID, docTitle, docType, docVersion, docPurged)
	c.TerminationDocument = documentRef(c.TerminationDocumentID, tdTitle, tdType, tdVersion, tdPurged)
	c.CreatedBy = userRef(creatorID, creatorName)
	return &c, nil
}

func getContractTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Contract, error) {
	if lock {
		// A trava vai em consulta à parte: FOR UPDATE não combina com as junções externas da seleção.
		var found uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM contracts WHERE id = $1 FOR UPDATE`, id).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	c, err := scanContract(tx.QueryRow(ctx, contractSelect+` WHERE c.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

type ContractFilter struct {
	ClientID         *uuid.UUID
	CompanyID        *uuid.UUID
	Status           string
	CounterpartyKind string
	Query            string
	Limit            int
	Cursor           string
}

func pageLimit(limit int) int {
	switch {
	case limit <= 0:
		return DefaultPageSize
	case limit > MaxPageSize:
		return MaxPageSize
	}
	return limit
}

func (s *Service) List(ctx context.Context, scope db.Scope, f ContractFilter) ([]Contract, string, error) {
	cur, err := decodeCursor(f.Cursor)
	if err != nil {
		return nil, "", err
	}
	limit := pageLimit(f.Limit)
	conds := []string{}
	args := []any{}
	arg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.ClientID != nil {
		conds = append(conds, "c.client_id = "+arg(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, "c.company_id = "+arg(*f.CompanyID))
	}
	if f.Status != "" {
		conds = append(conds, "c.status = "+arg(f.Status))
	}
	if f.CounterpartyKind != "" {
		conds = append(conds, "c.counterparty_kind = "+arg(f.CounterpartyKind))
	}
	if term := strings.TrimSpace(f.Query); term != "" {
		pattern := arg(likePattern(term))
		clause := "c.title ILIKE " + pattern + " OR c.counterparty_name ILIKE " + pattern
		if key := CounterpartyKey(term); key != "" {
			clause += " OR c.counterparty_key LIKE " + arg(likePattern(key))
		}
		if digits := digitsOnly(term); len(digits) >= 3 {
			clause += " OR c.counterparty_tax_id LIKE " + arg(likePattern(digits))
		}
		conds = append(conds, "("+clause+")")
	}
	if cur != nil {
		conds = append(conds, "(c.created_at, c.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	query := contractSelect
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY c.created_at DESC, c.id DESC LIMIT " + arg(limit+1)

	out := []Contract{}
	err = s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanContract(rows)
			if err != nil {
				return err
			}
			out = append(out, *c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return out, next, nil
}

// Get devolve o contrato com os aditivos.
func (s *Service) Get(ctx context.Context, scope db.Scope, id uuid.UUID) (*Contract, error) {
	var contract *Contract
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		c, err := getContractTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		c.Amendments, err = listAmendmentsTx(ctx, tx, id)
		contract = c
		return err
	})
	return contract, err
}

// ContractInput são os dados de criação, ainda não validados.
type ContractInput struct {
	CompanyID          uuid.UUID
	Title              string
	CounterpartyName   string
	CounterpartyTaxID  *string
	CounterpartyKind   string
	ContractType       *string
	FinancialAccountID *uuid.UUID
	DocumentID         *uuid.UUID
	SignedAt           *string
	EffectiveFrom      string
	EffectiveTo        *string
	RenewalRule        *string
	TerminationRule    *string
	Notes              *string
}

// contractData é o conjunto gravável de um contrato, já normalizado.
type contractData struct {
	title, counterpartyName, counterpartyKind string
	counterpartyTaxID, contractType           *string
	accountID, documentID                     *uuid.UUID
	signedAt, effectiveTo                     *string
	effectiveFrom                             string
	renewalRule, terminationRule, notes       *string
}

func optionalDate(v *ValidationError, field string, value *string) (*string, *time.Time) {
	value = trimmedPtr(value)
	if value == nil {
		return nil, nil
	}
	at, ok := parseDate(*value)
	if !ok {
		v.add(field, "invalid_date", field+" deve estar em AAAA-MM-DD")
		return nil, nil
	}
	text := at.Format(time.DateOnly)
	return &text, &at
}

func (d *contractData) validate(v *ValidationError) {
	d.title = strings.TrimSpace(d.title)
	d.counterpartyName = strings.TrimSpace(d.counterpartyName)
	switch {
	case d.title == "":
		v.add("title", "required", "title é obrigatório")
	case len([]rune(d.title)) > 200:
		v.add("title", "too_long", "title excede 200 caracteres")
	}
	switch {
	case d.counterpartyName == "":
		v.add("counterparty_name", "required", "counterparty_name é obrigatório")
	case len([]rune(d.counterpartyName)) > 200:
		v.add("counterparty_name", "too_long", "counterparty_name excede 200 caracteres")
	case CounterpartyKey(d.counterpartyName) == "":
		v.add("counterparty_name", "invalid_value", "counterparty_name precisa ter ao menos uma letra ou dígito")
	}
	if !oneOf(d.counterpartyKind, CounterpartyKinds) {
		v.add("counterparty_kind", "invalid_value", "counterparty_kind deve ser um de: "+strings.Join(CounterpartyKinds, ", "))
	}
	if d.counterpartyTaxID = trimmedPtr(d.counterpartyTaxID); d.counterpartyTaxID != nil {
		digits := digitsOnly(*d.counterpartyTaxID)
		if len(digits) != 14 && len(digits) != 11 {
			v.add("counterparty_tax_id", "invalid_format", "counterparty_tax_id deve ter 14 dígitos (CNPJ) ou 11 (CPF)")
		}
		d.counterpartyTaxID = &digits
	}
	d.contractType = trimmedPtr(d.contractType)
	d.renewalRule = trimmedPtr(d.renewalRule)
	d.terminationRule = trimmedPtr(d.terminationRule)
	d.notes = trimmedPtr(d.notes)
	d.signedAt, _ = optionalDate(v, "signed_at", d.signedAt)
	from, ok := parseDate(d.effectiveFrom)
	if !ok {
		code := "invalid_date"
		if strings.TrimSpace(d.effectiveFrom) == "" {
			code = "required"
		}
		v.add("effective_from", code, "effective_from é obrigatório, em AAAA-MM-DD")
	} else {
		d.effectiveFrom = from.Format(time.DateOnly)
	}
	var to *time.Time
	d.effectiveTo, to = optionalDate(v, "effective_to", d.effectiveTo)
	if ok && to != nil && to.Before(from) {
		v.add("effective_to", "before_effective_from", "effective_to não pode ser anterior a effective_from")
	}
}

// checkRefsTx confere que conta e documento existem no escopo e pertencem ao cliente (e a conta, à empresa).
func checkRefsTx(ctx context.Context, tx pgx.Tx, v *ValidationError, clientID, companyID uuid.UUID,
	accountID *uuid.UUID, documents map[string]*uuid.UUID) error {
	if accountID != nil {
		var accountClient, accountCompany uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT client_id, company_id FROM financial_accounts WHERE id = $1 AND deleted_at IS NULL`, *accountID).
			Scan(&accountClient, &accountCompany)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || (err == nil && accountClient != clientID):
			v.add("financial_account_id", "not_found", "Conta financeira inexistente")
		case err != nil:
			return err
		case accountCompany != companyID:
			v.add("financial_account_id", "invalid_value", "A conta financeira não pertence à empresa do contrato")
		}
	}
	for field, id := range documents {
		if id == nil {
			continue
		}
		var documentClient uuid.UUID
		err := tx.QueryRow(ctx, `SELECT client_id FROM documents WHERE id = $1`, *id).Scan(&documentClient)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || (err == nil && documentClient != clientID):
			v.add(field, "not_found", "Documento inexistente")
		case err != nil:
			return err
		}
	}
	return nil
}

// Create devolve ErrNotFound quando a empresa não existe ou está fora do escopo.
func (s *Service) Create(ctx context.Context, scope db.Scope, in ContractInput, actor Actor) (*Contract, error) {
	data := contractData{
		title: in.Title, counterpartyName: in.CounterpartyName, counterpartyKind: in.CounterpartyKind,
		counterpartyTaxID: in.CounterpartyTaxID, contractType: in.ContractType,
		accountID: in.FinancialAccountID, documentID: in.DocumentID,
		signedAt: in.SignedAt, effectiveFrom: in.EffectiveFrom, effectiveTo: in.EffectiveTo,
		renewalRule: in.RenewalRule, terminationRule: in.TerminationRule, notes: in.Notes,
	}
	v := &ValidationError{}
	if in.CompanyID == uuid.Nil {
		v.add("company_id", "required", "company_id é obrigatório")
	}
	data.validate(v)
	if err := v.orNil(); err != nil {
		return nil, err
	}
	var contract *Contract
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var clientID uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT client_id FROM companies WHERE id = $1 AND deleted_at IS NULL`, in.CompanyID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := checkRefsTx(ctx, tx, v, clientID, in.CompanyID, data.accountID,
			map[string]*uuid.UUID{"document_id": data.documentID}); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}
		id := uuid.New()
		_, err = tx.Exec(ctx,
			`INSERT INTO contracts (id, client_id, company_id, title, counterparty_name, counterparty_key,
			                        counterparty_tax_id, counterparty_kind, contract_type, financial_account_id,
			                        document_id, signed_at, effective_from, effective_to, renewal_rule,
			                        termination_rule, notes, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::date, $13::date, $14::date, $15, $16, $17, $18)`,
			id, clientID, in.CompanyID, data.title, data.counterpartyName, CounterpartyKey(data.counterpartyName),
			data.counterpartyTaxID, data.counterpartyKind, data.contractType, data.accountID,
			data.documentID, data.signedAt, data.effectiveFrom, data.effectiveTo, data.renewalRule,
			data.terminationRule, data.notes, actor.UserID)
		if err != nil {
			return err
		}
		if contract, err = getContractTx(ctx, tx, id, false); err != nil {
			return err
		}
		return logTx(ctx, tx, clientID, actor, "contracts.created", "contract", id, nil, contract)
	})
	if err != nil {
		return nil, err
	}
	return contract, nil
}

// ContractPatch são os campos alteráveis; ausente = mantém.
type ContractPatch struct {
	Title              Opt[string]    `json:"title"`
	CounterpartyName   Opt[string]    `json:"counterparty_name"`
	CounterpartyTaxID  Opt[string]    `json:"counterparty_tax_id"`
	CounterpartyKind   Opt[string]    `json:"counterparty_kind"`
	ContractType       Opt[string]    `json:"contract_type"`
	FinancialAccountID Opt[uuid.UUID] `json:"financial_account_id"`
	DocumentID         Opt[uuid.UUID] `json:"document_id"`
	SignedAt           Opt[string]    `json:"signed_at"`
	EffectiveFrom      Opt[string]    `json:"effective_from"`
	EffectiveTo        Opt[string]    `json:"effective_to"`
	RenewalRule        Opt[string]    `json:"renewal_rule"`
	TerminationRule    Opt[string]    `json:"termination_rule"`
	Notes              Opt[string]    `json:"notes"`
	Status             Opt[string]    `json:"status"`
}

func applyText(target **string, o Opt[string]) {
	if !o.Set {
		return
	}
	if o.Null {
		*target = nil
		return
	}
	value := o.Value
	*target = &value
}

func applyID(target **uuid.UUID, o Opt[uuid.UUID]) {
	if !o.Set {
		return
	}
	if o.Null {
		*target = nil
		return
	}
	value := o.Value
	*target = &value
}

// Update altera metadados do contrato. Contrato encerrado não muda de vigência nem de status, e a
// vigência nova precisa continuar contendo as cláusulas em vigor.
func (s *Service) Update(ctx context.Context, scope db.Scope, id uuid.UUID, p ContractPatch, actor Actor) (*Contract, error) {
	var contract *Contract
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		before, err := getContractTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		data := contractData{
			title: before.Title, counterpartyName: before.CounterpartyName, counterpartyKind: before.CounterpartyKind,
			counterpartyTaxID: before.CounterpartyTaxID, contractType: before.ContractType,
			accountID: before.FinancialAccountID, documentID: before.DocumentID,
			signedAt: before.SignedAt, effectiveFrom: before.EffectiveFrom, effectiveTo: before.EffectiveTo,
			renewalRule: before.RenewalRule, terminationRule: before.TerminationRule, notes: before.Notes,
		}
		v := &ValidationError{}
		required := func(target *string, o Opt[string], field string) {
			if !o.Set {
				return
			}
			if o.Null {
				v.add(field, "required", field+" é obrigatório")
				return
			}
			*target = o.Value
		}
		required(&data.title, p.Title, "title")
		required(&data.counterpartyName, p.CounterpartyName, "counterparty_name")
		required(&data.counterpartyKind, p.CounterpartyKind, "counterparty_kind")
		required(&data.effectiveFrom, p.EffectiveFrom, "effective_from")
		applyText(&data.counterpartyTaxID, p.CounterpartyTaxID)
		applyText(&data.contractType, p.ContractType)
		applyText(&data.signedAt, p.SignedAt)
		applyText(&data.effectiveTo, p.EffectiveTo)
		applyText(&data.renewalRule, p.RenewalRule)
		applyText(&data.terminationRule, p.TerminationRule)
		applyText(&data.notes, p.Notes)
		applyID(&data.accountID, p.FinancialAccountID)
		applyID(&data.documentID, p.DocumentID)
		status := before.Status
		if p.Status.Set {
			status = p.Status.Value
			if p.Status.Null || !oneOf(status, editableStatuses) {
				v.add("status", "invalid_value",
					"status deve ser um de: "+strings.Join(editableStatuses, ", ")+" (o encerramento tem ação própria)")
			}
		}
		data.validate(v)
		if err := v.orNil(); err != nil {
			return err
		}
		periodChanged := data.effectiveFrom != before.EffectiveFrom || !sameText(data.effectiveTo, before.EffectiveTo)
		if before.Status == "terminated" && (periodChanged || status != before.Status) {
			return conflict("Contrato encerrado: vigência e status não podem mais ser alterados")
		}
		if err := checkRefsTx(ctx, tx, v, before.ClientID, before.CompanyID, data.accountID,
			map[string]*uuid.UUID{"document_id": data.documentID}); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}
		if periodChanged {
			var outside int
			err := tx.QueryRow(ctx,
				`SELECT count(*) FROM contract_clauses
				  WHERE contract_id = $1 AND replaced_at IS NULL AND validation_status <> 'rejected'
				    AND (valid_from < $2::date
				         OR ($3::date IS NOT NULL AND (valid_from > $3::date OR valid_to > $3::date)))`,
				id, data.effectiveFrom, data.effectiveTo).Scan(&outside)
			if err != nil {
				return err
			}
			if outside > 0 {
				return conflict(fmt.Sprintf(
					"A nova vigência deixaria %d cláusula(s) em vigor fora do período do contrato. Ajuste as cláusulas antes.", outside))
			}
		}
		_, err = tx.Exec(ctx,
			`UPDATE contracts SET title = $2, counterparty_name = $3, counterparty_key = $4, counterparty_tax_id = $5,
			        counterparty_kind = $6, contract_type = $7, financial_account_id = $8, document_id = $9,
			        signed_at = $10::date, effective_from = $11::date, effective_to = $12::date, renewal_rule = $13,
			        termination_rule = $14, notes = $15, status = $16
			  WHERE id = $1`,
			id, data.title, data.counterpartyName, CounterpartyKey(data.counterpartyName), data.counterpartyTaxID,
			data.counterpartyKind, data.contractType, data.accountID, data.documentID,
			data.signedAt, data.effectiveFrom, data.effectiveTo, data.renewalRule,
			data.terminationRule, data.notes, status)
		if err != nil {
			return err
		}
		if contract, err = getContractTx(ctx, tx, id, false); err != nil {
			return err
		}
		return logTx(ctx, tx, before.ClientID, actor, "contracts.updated", "contract", id, before, contract)
	})
	if err != nil {
		return nil, err
	}
	return contract, nil
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

type TerminateInput struct {
	TerminatedAt          string
	Reason                string
	TerminationDocumentID *uuid.UUID
}

// Terminate encerra o contrato na data informada. O contrato segue consultável (BR-074); os usos de
// cláusula registrados para datas posteriores ao encerramento são sinalizados.
func (s *Service) Terminate(ctx context.Context, scope db.Scope, id uuid.UUID, in TerminateInput, actor Actor) (*Contract, error) {
	v := &ValidationError{}
	at, ok := parseDate(in.TerminatedAt)
	if !ok {
		v.add("terminated_at", "invalid_date", "terminated_at é obrigatório, em AAAA-MM-DD")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		v.add("reason", "required", "reason é obrigatório: o encerramento precisa de justificativa")
	}
	if err := v.orNil(); err != nil {
		return nil, err
	}
	date := at.Format(time.DateOnly)
	var contract *Contract
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		before, err := getContractTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if before.Status == "terminated" {
			return conflict("O contrato já está encerrado")
		}
		if date < before.EffectiveFrom {
			return invalid("terminated_at", "before_effective_from",
				"terminated_at não pode ser anterior ao início da vigência do contrato")
		}
		if err := checkRefsTx(ctx, tx, v, before.ClientID, before.CompanyID, nil,
			map[string]*uuid.UUID{"termination_document_id": in.TerminationDocumentID}); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE contracts SET status = 'terminated', terminated_at = $2::date, effective_to = $2::date,
			        termination_reason = $3, termination_document_id = $4
			  WHERE id = $1`, id, date, reason, in.TerminationDocumentID)
		if err != nil {
			return err
		}
		if err := flagUsagesTx(ctx, tx, s.mailer, before, actor, nil,
			"Contrato encerrado em "+date+": o uso se refere a data posterior ao encerramento",
			`x.contract_id = $1 AND u.used_for_date > $2::date`, id, date); err != nil {
			return err
		}
		if contract, err = getContractTx(ctx, tx, id, false); err != nil {
			return err
		}
		return logTx(ctx, tx, before.ClientID, actor, "contracts.terminated", "contract", id, before, contract)
	})
	if err != nil {
		return nil, err
	}
	return contract, nil
}

const amendmentSelect = `
	SELECT a.id, a.client_id, a.contract_id, a.number, a.title, a.summary,
	       a.document_id, d.title, d.doc_type, d.current_version, d.purged_at,
	       a.signed_at::text, a.effective_from::text, a.created_by, u.full_name, a.created_at
	  FROM contract_amendments a
	  LEFT JOIN documents d ON d.id = a.document_id
	  LEFT JOIN users u ON u.id = a.created_by`

func scanAmendment(row pgx.Row) (*Amendment, error) {
	var a Amendment
	var docTitle, docType, creatorName *string
	var docVersion *int
	var docPurged *time.Time
	var creatorID *uuid.UUID
	err := row.Scan(&a.ID, &a.ClientID, &a.ContractID, &a.Number, &a.Title, &a.Summary,
		&a.DocumentID, &docTitle, &docType, &docVersion, &docPurged,
		&a.SignedAt, &a.EffectiveFrom, &creatorID, &creatorName, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	a.Document = documentRef(a.DocumentID, docTitle, docType, docVersion, docPurged)
	a.CreatedBy = userRef(creatorID, creatorName)
	return &a, nil
}

func listAmendmentsTx(ctx context.Context, tx pgx.Tx, contractID uuid.UUID) ([]Amendment, error) {
	rows, err := tx.Query(ctx, amendmentSelect+` WHERE a.contract_id = $1 ORDER BY a.number`, contractID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Amendment{}
	for rows.Next() {
		a, err := scanAmendment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Service) ListAmendments(ctx context.Context, scope db.Scope, contractID uuid.UUID) ([]Amendment, error) {
	var out []Amendment
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := getContractTx(ctx, tx, contractID, false); err != nil {
			return err
		}
		var err error
		out, err = listAmendmentsTx(ctx, tx, contractID)
		return err
	})
	return out, err
}

type AmendmentInput struct {
	Title         string
	Summary       *string
	DocumentID    *uuid.UUID
	SignedAt      *string
	EffectiveFrom string
}

// CreateAmendment registra um aditivo, numerado em sequência por contrato. Aditivo é imutável; as
// cláusulas que ele altera são sucedidas uma a uma, apontando para ele.
func (s *Service) CreateAmendment(ctx context.Context, scope db.Scope, contractID uuid.UUID, in AmendmentInput, actor Actor) (*Amendment, error) {
	v := &ValidationError{}
	title := strings.TrimSpace(in.Title)
	switch {
	case title == "":
		v.add("title", "required", "title é obrigatório")
	case len([]rune(title)) > 200:
		v.add("title", "too_long", "title excede 200 caracteres")
	}
	signedAt, _ := optionalDate(v, "signed_at", in.SignedAt)
	from, ok := parseDate(in.EffectiveFrom)
	if !ok {
		v.add("effective_from", "invalid_date", "effective_from é obrigatório, em AAAA-MM-DD")
	}
	if err := v.orNil(); err != nil {
		return nil, err
	}
	effectiveFrom := from.Format(time.DateOnly)
	var amendment *Amendment
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		// A trava do contrato serializa a numeração dos aditivos.
		contract, err := getContractTx(ctx, tx, contractID, true)
		if err != nil {
			return err
		}
		if contract.Status == "terminated" {
			return conflict("Contrato encerrado não recebe aditivo")
		}
		if effectiveFrom < contract.EffectiveFrom {
			return invalid("effective_from", "before_contract",
				"effective_from do aditivo não pode ser anterior ao início da vigência do contrato")
		}
		if err := checkRefsTx(ctx, tx, v, contract.ClientID, contract.CompanyID, nil,
			map[string]*uuid.UUID{"document_id": in.DocumentID}); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}
		id := uuid.New()
		_, err = tx.Exec(ctx,
			`INSERT INTO contract_amendments (id, client_id, contract_id, number, title, summary, document_id,
			                                  signed_at, effective_from, created_by)
			 VALUES ($1, $2, $3,
			         (SELECT coalesce(max(number), 0) + 1 FROM contract_amendments WHERE contract_id = $3),
			         $4, $5, $6, $7::date, $8::date, $9)`,
			id, contract.ClientID, contractID, title, trimmedPtr(in.Summary), in.DocumentID,
			signedAt, effectiveFrom, actor.UserID)
		if err != nil {
			return err
		}
		if amendment, err = scanAmendment(tx.QueryRow(ctx, amendmentSelect+` WHERE a.id = $1`, id)); err != nil {
			return err
		}
		return logTx(ctx, tx, contract.ClientID, actor, "contracts.amendment_created", "contract", contractID, nil, amendment)
	})
	if err != nil {
		return nil, err
	}
	return amendment, nil
}
