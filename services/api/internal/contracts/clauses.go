package contracts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const clauseSelect = `
	SELECT k.id, k.client_id, k.contract_id, k.lineage_id, k.version, k.previous_version_id, k.change_kind,
	       k.change_reason, k.amendment_id, am.number, k.clause_type, k.label, k.modality, k.brand,
	       k.installments_min, k.installments_max, k.value_amount::text, k.value_currency::text,
	       k.value_rate::text, k.value_quantity, k.unit, k.terms, k.valid_from::text, k.valid_to::text,
	       k.extraction_id, k.document_id, kd.title, k.page_number, k.text_excerpt, k.extraction_method,
	       k.confidence::text, k.validation_status, k.validated_by, vu.full_name, k.validated_at,
	       k.validation_note, k.replaced_at, k.replaced_by_id,
	       CASE WHEN k.replaced_at IS NOT NULL THEN 'replaced'
	            WHEN k.validation_status = 'rejected' THEN 'rejected'
	            WHEN k.valid_from > ` + today + ` THEN 'future'
	            WHEN k.valid_to IS NOT NULL AND k.valid_to < ` + today + ` THEN 'ended'
	            ELSE 'current' END,
	       (SELECT count(*) FROM contract_clause_usages u
	         WHERE u.clause_id = k.id AND u.stale AND u.resolved_at IS NULL),
	       k.created_by, ku.full_name, k.created_at
	  FROM contract_clauses k
	  LEFT JOIN contract_amendments am ON am.id = k.amendment_id
	  LEFT JOIN documents kd ON kd.id = k.document_id
	  LEFT JOIN users vu ON vu.id = k.validated_by
	  LEFT JOIN users ku ON ku.id = k.created_by`

func scanClause(row pgx.Row) (*Clause, error) {
	var k Clause
	var validatorID, creatorID *uuid.UUID
	var validatorName, creatorName *string
	err := row.Scan(&k.ID, &k.ClientID, &k.ContractID, &k.LineageID, &k.Version, &k.PreviousVersionID, &k.ChangeKind,
		&k.ChangeReason, &k.AmendmentID, &k.AmendmentNumber, &k.ClauseType, &k.Label, &k.Modality, &k.Brand,
		&k.InstallmentsMin, &k.InstallmentsMax, &k.ValueAmount, &k.ValueCurrency,
		&k.ValueRate, &k.ValueQuantity, &k.Unit, &k.Terms, &k.ValidFrom, &k.ValidTo,
		&k.ExtractionID, &k.DocumentID, &k.DocumentTitle, &k.PageNumber, &k.TextExcerpt, &k.ExtractionMethod,
		&k.Confidence, &k.ValidationStatus, &validatorID, &validatorName, &k.ValidatedAt,
		&k.ValidationNote, &k.ReplacedAt, &k.ReplacedByID, &k.State, &k.StaleDependentCount,
		&creatorID, &creatorName, &k.CreatedAt)
	if err != nil {
		return nil, err
	}
	k.Validated = k.ValidationStatus == "validated" && k.ValidatedAt != nil
	k.ValidatedBy = userRef(validatorID, validatorName)
	k.CreatedBy = userRef(creatorID, creatorName)
	return &k, nil
}

func collectClauses(rows pgx.Rows) ([]Clause, error) {
	defer rows.Close()
	out := []Clause{}
	for rows.Next() {
		k, err := scanClause(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

func getClauseTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Clause, error) {
	if lock {
		var found uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM contract_clauses WHERE id = $1 FOR UPDATE`, id).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrClauseNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	k, err := scanClause(tx.QueryRow(ctx, clauseSelect+` WHERE k.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrClauseNotFound
	}
	return k, err
}

type ClauseFilter struct {
	// On restringe às versões vigentes na data (AAAA-MM-DD).
	On *time.Time
	// IncludeHistory inclui versões substituídas e rejeitadas.
	IncludeHistory bool
}

// ListClauses devolve as versões de cláusula do contrato. Por padrão, só as que não foram substituídas
// nem rejeitadas (inclusive passadas e futuras); com On, só as vigentes na data.
func (s *Service) ListClauses(ctx context.Context, scope db.Scope, contractID uuid.UUID, f ClauseFilter) ([]Clause, error) {
	var out []Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := getContractTx(ctx, tx, contractID, false); err != nil {
			return err
		}
		query := clauseSelect + ` WHERE k.contract_id = $1`
		args := []any{contractID}
		if !f.IncludeHistory || f.On != nil {
			query += ` AND k.replaced_at IS NULL AND k.validation_status <> 'rejected'`
		}
		if f.On != nil {
			args = append(args, f.On.Format(time.DateOnly))
			query += ` AND k.valid_from <= $2::date AND (k.valid_to IS NULL OR k.valid_to >= $2::date)`
		}
		query += ` ORDER BY k.clause_type, k.modality, k.brand, coalesce(k.installments_min, 0), k.lineage_id, k.version`
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		out, err = collectClauses(rows)
		return err
	})
	return out, err
}

func (s *Service) GetClause(ctx context.Context, scope db.Scope, id uuid.UUID) (*Clause, error) {
	var clause *Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		clause, err = getClauseTx(ctx, tx, id, false)
		return err
	})
	return clause, err
}

// ClauseHistory devolve todas as versões da linhagem da cláusula, da primeira à última.
func (s *Service) ClauseHistory(ctx context.Context, scope db.Scope, id uuid.UUID) ([]Clause, error) {
	var out []Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		clause, err := getClauseTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, clauseSelect+` WHERE k.lineage_id = $1 ORDER BY k.version`, clause.LineageID)
		if err != nil {
			return err
		}
		out, err = collectClauses(rows)
		return err
	})
	return out, err
}

// ClauseInput são os campos de conteúdo de uma versão de cláusula, como chegam do corpo JSON.
// Em nova versão, campo ausente herda o valor da versão anterior.
type ClauseInput struct {
	ClauseType      Opt[string]    `json:"clause_type"`
	Label           Opt[string]    `json:"label"`
	Modality        Opt[string]    `json:"modality"`
	Brand           Opt[string]    `json:"brand"`
	InstallmentsMin Opt[int]       `json:"installments_min"`
	InstallmentsMax Opt[int]       `json:"installments_max"`
	ValueAmount     Opt[Decimal]   `json:"value_amount"`
	ValueCurrency   Opt[string]    `json:"value_currency"`
	ValueRate       Opt[Decimal]   `json:"value_rate"`
	ValueQuantity   Opt[int]       `json:"value_quantity"`
	Unit            Opt[string]    `json:"unit"`
	Terms           Opt[string]    `json:"terms"`
	ValidFrom       Opt[string]    `json:"valid_from"`
	ValidTo         Opt[string]    `json:"valid_to"`
	AmendmentID     Opt[uuid.UUID] `json:"amendment_id"`
	ExtractionID    Opt[uuid.UUID] `json:"extraction_id"`
	DocumentID      Opt[uuid.UUID] `json:"document_id"`
	PageNumber      Opt[int]       `json:"page_number"`
	TextExcerpt     Opt[string]    `json:"text_excerpt"`
}

// clauseData é o conteúdo gravável de uma versão, já normalizado.
type clauseData struct {
	clauseType, label, modality, brand string
	installmentsMin, installmentsMax   *int
	valueAmount, valueCurrency         *string
	valueRate                          *string
	valueQuantity                      *int
	unit                               string
	terms                              *string
	validFrom                          string
	validTo                            *string
	amendmentID, extractionID          *uuid.UUID
	documentID                         *uuid.UUID
	pageNumber                         *int
	textExcerpt                        *string
	extractionMethod                   string
	confidence                         *string
}

func dataOf(k *Clause) clauseData {
	return clauseData{
		clauseType: k.ClauseType, label: k.Label, modality: k.Modality, brand: k.Brand,
		installmentsMin: k.InstallmentsMin, installmentsMax: k.InstallmentsMax,
		valueAmount: k.ValueAmount, valueCurrency: k.ValueCurrency, valueRate: k.ValueRate,
		valueQuantity: k.ValueQuantity, unit: k.Unit, terms: k.Terms,
		validFrom: k.ValidFrom, validTo: k.ValidTo,
		extractionID: k.ExtractionID, documentID: k.DocumentID, pageNumber: k.PageNumber,
		textExcerpt: k.TextExcerpt, extractionMethod: k.ExtractionMethod, confidence: k.Confidence,
	}
}

func applyInt(target **int, o Opt[int]) {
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

func applyDecimal(target **string, o Opt[Decimal]) {
	if !o.Set {
		return
	}
	if o.Null || strings.TrimSpace(string(o.Value)) == "" {
		*target = nil
		return
	}
	value := string(o.Value)
	*target = &value
}

// merge aplica os campos informados sobre d. Trocar a unidade sem reenviar um valor que ela não
// comporta limpa esse valor: o que não foi dito para a unidade nova é desconhecido, não herdado.
func (d *clauseData) merge(in ClauseInput) {
	if in.ClauseType.Set && !in.ClauseType.Null {
		d.clauseType = in.ClauseType.Value
	}
	if in.Label.Set && !in.Label.Null {
		d.label = in.Label.Value
	}
	if in.Modality.Set {
		d.modality = in.Modality.Value
	}
	if in.Brand.Set {
		d.brand = in.Brand.Value
	}
	applyInt(&d.installmentsMin, in.InstallmentsMin)
	applyInt(&d.installmentsMax, in.InstallmentsMax)
	if in.Unit.Set && !in.Unit.Null && in.Unit.Value != d.unit {
		d.unit = in.Unit.Value
		if !in.ValueAmount.Set {
			d.valueAmount = nil
		}
		if !in.ValueCurrency.Set {
			d.valueCurrency = nil
		}
		if !in.ValueRate.Set {
			d.valueRate = nil
		}
		if !in.ValueQuantity.Set {
			d.valueQuantity = nil
		}
	}
	applyDecimal(&d.valueAmount, in.ValueAmount)
	applyText(&d.valueCurrency, in.ValueCurrency)
	applyDecimal(&d.valueRate, in.ValueRate)
	applyInt(&d.valueQuantity, in.ValueQuantity)
	applyText(&d.terms, in.Terms)
	if in.ValidFrom.Set && !in.ValidFrom.Null {
		d.validFrom = in.ValidFrom.Value
	}
	applyText(&d.validTo, in.ValidTo)
	applyID(&d.amendmentID, in.AmendmentID)
	applyID(&d.documentID, in.DocumentID)
	applyInt(&d.pageNumber, in.PageNumber)
	applyText(&d.textExcerpt, in.TextExcerpt)
}

// validate confere e normaliza o conteúdo: a unidade determina qual valor existe.
func (d *clauseData) validate(v *ValidationError) {
	if !oneOf(d.clauseType, ClauseTypes) {
		v.add("clause_type", "invalid_value", "clause_type deve ser um de: "+strings.Join(ClauseTypes, ", "))
	}
	d.label = strings.TrimSpace(d.label)
	switch {
	case d.label == "":
		v.add("label", "required", "label é obrigatório")
	case len([]rune(d.label)) > 200:
		v.add("label", "too_long", "label excede 200 caracteres")
	}
	d.modality = normalizeCriterion(d.modality)
	d.brand = normalizeCriterion(d.brand)
	if len(d.modality) > 60 {
		v.add("modality", "too_long", "modality excede 60 caracteres")
	}
	if len(d.brand) > 60 {
		v.add("brand", "too_long", "brand excede 60 caracteres")
	}
	if d.installmentsMin != nil && *d.installmentsMin < 1 {
		v.add("installments_min", "invalid_value", "installments_min deve ser no mínimo 1")
	}
	if d.installmentsMax != nil {
		floor := 1
		if d.installmentsMin != nil {
			floor = *d.installmentsMin
		}
		if *d.installmentsMax < floor {
			v.add("installments_max", "invalid_value", "installments_max não pode ser menor que installments_min")
		}
	}
	d.terms = trimmedPtr(d.terms)
	d.textExcerpt = trimmedPtr(d.textExcerpt)
	d.valueCurrency = trimmedPtr(d.valueCurrency)
	if d.pageNumber != nil && *d.pageNumber < 1 {
		v.add("page_number", "invalid_value", "page_number deve ser no mínimo 1")
	}

	absent := func(field string, present bool) {
		if present {
			v.add(field, "not_applicable", field+" não se aplica à unidade "+d.unit)
		}
	}
	switch {
	case !oneOf(d.unit, Units):
		v.add("unit", "invalid_value", "unit deve ser um de: "+strings.Join(Units, ", "))
	case strings.HasPrefix(d.unit, "percent"):
		if d.valueRate == nil {
			v.add("value_rate", "required", "value_rate é obrigatório para unidade percentual")
		} else if rate, ok := parseDecimal(*d.valueRate, 4, 8); !ok {
			v.add("value_rate", "invalid_decimal",
				"value_rate deve ser um decimal não negativo, em pontos percentuais, com até 8 casas")
		} else {
			text := rate.StringFixed(8)
			d.valueRate = &text
		}
		absent("value_amount", d.valueAmount != nil)
		absent("value_currency", d.valueCurrency != nil)
		absent("value_quantity", d.valueQuantity != nil)
	case strings.HasPrefix(d.unit, "currency"):
		if d.valueAmount == nil {
			v.add("value_amount", "required", "value_amount é obrigatório para unidade monetária")
		} else if amount, ok := parseDecimal(*d.valueAmount, 14, 6); !ok {
			v.add("value_amount", "invalid_decimal", "value_amount deve ser um decimal não negativo com até 6 casas")
		} else {
			text := amount.StringFixed(6)
			d.valueAmount = &text
		}
		if d.valueCurrency == nil {
			v.add("value_currency", "required", "value_currency é obrigatório para unidade monetária")
		} else {
			currency := strings.ToUpper(*d.valueCurrency)
			if len(currency) != 3 || strings.Trim(currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
				v.add("value_currency", "invalid_value", "value_currency deve ser um código ISO 4217 de três letras")
			}
			d.valueCurrency = &currency
		}
		absent("value_rate", d.valueRate != nil)
		absent("value_quantity", d.valueQuantity != nil)
	case d.unit == "text":
		if d.terms == nil {
			v.add("terms", "required", "terms é obrigatório para cláusula textual")
		}
		absent("value_amount", d.valueAmount != nil)
		absent("value_currency", d.valueCurrency != nil)
		absent("value_rate", d.valueRate != nil)
		absent("value_quantity", d.valueQuantity != nil)
	default:
		if d.valueQuantity == nil {
			v.add("value_quantity", "required", "value_quantity é obrigatório para unidade de prazo")
		} else if *d.valueQuantity < 0 {
			v.add("value_quantity", "invalid_value", "value_quantity não pode ser negativo")
		}
		absent("value_amount", d.valueAmount != nil)
		absent("value_currency", d.valueCurrency != nil)
		absent("value_rate", d.valueRate != nil)
	}

	from, ok := parseDate(d.validFrom)
	if !ok {
		code := "invalid_date"
		if strings.TrimSpace(d.validFrom) == "" {
			code = "required"
		}
		v.add("valid_from", code, "valid_from é obrigatório, em AAAA-MM-DD")
	} else {
		d.validFrom = from.Format(time.DateOnly)
	}
	var to *time.Time
	d.validTo, to = optionalDate(v, "valid_to", d.validTo)
	if ok && to != nil && to.Before(from) {
		v.add("valid_to", "before_valid_from", "valid_to não pode ser anterior a valid_from")
	}
}

// withinContract confere que a vigência da cláusula cabe na do contrato.
func (d *clauseData) withinContract(v *ValidationError, contract *Contract) {
	if d.validFrom < contract.EffectiveFrom {
		v.add("valid_from", "outside_contract", "valid_from é anterior ao início da vigência do contrato ("+contract.EffectiveFrom+")")
	}
	if contract.EffectiveTo == nil {
		return
	}
	if d.validFrom > *contract.EffectiveTo {
		v.add("valid_from", "outside_contract", "valid_from é posterior ao fim da vigência do contrato ("+*contract.EffectiveTo+")")
	}
	if d.validTo != nil && *d.validTo > *contract.EffectiveTo {
		v.add("valid_to", "outside_contract", "valid_to é posterior ao fim da vigência do contrato ("+*contract.EffectiveTo+")")
	}
}

// resolveSourcesTx confere aditivo, extração e documento. Extração só serve confirmada por humano, e
// dela vêm documento, página, trecho, método e confiança — o que a sustenta não é redigitado.
func (d *clauseData) resolveSourcesTx(ctx context.Context, tx pgx.Tx, v *ValidationError, contract *Contract, fromExtraction bool) error {
	if d.amendmentID != nil {
		var amendmentContract uuid.UUID
		err := tx.QueryRow(ctx, `SELECT contract_id FROM contract_amendments WHERE id = $1`, *d.amendmentID).Scan(&amendmentContract)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || (err == nil && amendmentContract != contract.ID):
			v.add("amendment_id", "not_found", "Aditivo inexistente neste contrato")
		case err != nil:
			return err
		}
	}
	if fromExtraction && d.extractionID != nil {
		var clientID, documentID uuid.UUID
		var page *int
		var excerpt, method, confidence, status string
		err := tx.QueryRow(ctx,
			`SELECT client_id, document_id, page_number, excerpt, extraction_method, confidence::text, status
			   FROM document_extractions WHERE id = $1`, *d.extractionID).
			Scan(&clientID, &documentID, &page, &excerpt, &method, &confidence, &status)
		switch {
		case errors.Is(err, pgx.ErrNoRows) || (err == nil && clientID != contract.ClientID):
			v.add("extraction_id", "not_found", "Extração inexistente")
		case err != nil:
			return err
		case status != "confirmed":
			v.add("extraction_id", "extraction_not_confirmed",
				"A extração ainda não foi confirmada por uma pessoa e não pode fundamentar uma cláusula")
		default:
			d.documentID, d.pageNumber, d.textExcerpt = &documentID, page, &excerpt
			d.extractionMethod, d.confidence = method, &confidence
		}
		return nil
	}
	if d.documentID != nil {
		return checkRefsTx(ctx, tx, v, contract.ClientID, contract.CompanyID, nil,
			map[string]*uuid.UUID{"document_id": d.documentID})
	}
	return nil
}

func insertClauseTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, contract *Contract, lineage uuid.UUID, version int,
	previous *uuid.UUID, changeKind string, changeReason *string, d clauseData, actor Actor) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO contract_clauses
		   (id, client_id, contract_id, lineage_id, version, previous_version_id, change_kind, change_reason,
		    amendment_id, clause_type, label, modality, brand, installments_min, installments_max,
		    value_amount, value_currency, value_rate, value_quantity, unit, terms, valid_from, valid_to,
		    extraction_id, document_id, page_number, text_excerpt, extraction_method, confidence, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15,
		         $16::numeric, $17, $18::numeric, $19, $20, $21, $22::date, $23::date,
		         $24, $25, $26, $27, $28, $29::numeric, $30)`,
		id, contract.ClientID, contract.ID, lineage, version, previous, changeKind, changeReason,
		d.amendmentID, d.clauseType, d.label, d.modality, d.brand, d.installmentsMin, d.installmentsMax,
		d.valueAmount, d.valueCurrency, d.valueRate, d.valueQuantity, d.unit, d.terms, d.validFrom, d.validTo,
		d.extractionID, d.documentID, d.pageNumber, d.textExcerpt, d.extractionMethod, d.confidence, actor.UserID)
	return translateWrite(err)
}

// CreateClause cria a primeira versão de uma cláusula, pendente de validação humana.
func (s *Service) CreateClause(ctx context.Context, scope db.Scope, contractID uuid.UUID, in ClauseInput, actor Actor) (*Clause, error) {
	d := clauseData{extractionMethod: "manual"}
	d.merge(in)
	applyID(&d.extractionID, in.ExtractionID)
	v := &ValidationError{}
	d.validate(v)
	if err := v.orNil(); err != nil {
		return nil, err
	}
	var clause *Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		contract, err := getContractTx(ctx, tx, contractID, true)
		if err != nil {
			return err
		}
		d.withinContract(v, contract)
		if err := d.resolveSourcesTx(ctx, tx, v, contract, true); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}
		id := uuid.New()
		if err := insertClauseTx(ctx, tx, id, contract, uuid.New(), 1, nil, "created", nil, d, actor); err != nil {
			return err
		}
		if clause, err = getClauseTx(ctx, tx, id, false); err != nil {
			return err
		}
		return logTx(ctx, tx, contract.ClientID, actor, "contracts.clause_created", "contract_clause", id, nil, clause)
	})
	if err != nil {
		return nil, err
	}
	return clause, nil
}

// VersionInput é o pedido de nova versão de uma cláusula.
type VersionInput struct {
	// Mode: "supersede" (sucessão no tempo, típica de aditivo) ou "correct" (a versão estava errada).
	Mode         string
	ChangeReason string
	Fields       ClauseInput
}

// NewVersion cria uma versão a partir de outra, sem alterar o conteúdo da anterior.
//
// supersede: a nova vale a partir de valid_from (posterior ao início da anterior); a anterior é encerrada
// na véspera e continua respondendo pelas datas até ali. Usos da anterior para datas a partir da nova
// vigência (ou sem data) ficam desatualizados.
//
// correct: a anterior é marcada como substituída e deixa de responder por qualquer data; todos os usos
// dela ficam desatualizados. A nova herda a vigência, salvo se informada outra.
func (s *Service) NewVersion(ctx context.Context, scope db.Scope, clauseID uuid.UUID, in VersionInput, actor Actor) (*Clause, error) {
	v := &ValidationError{}
	if in.Mode != "supersede" && in.Mode != "correct" {
		v.add("mode", "invalid_value", "mode deve ser supersede ou correct")
	}
	reason := strings.TrimSpace(in.ChangeReason)
	if reason == "" {
		v.add("change_reason", "required", "change_reason é obrigatório: toda nova versão registra o motivo")
	}
	if in.Fields.ClauseType.Set {
		v.add("clause_type", "immutable", "clause_type não muda entre versões; crie outra cláusula")
	}
	if in.Mode == "supersede" && (!in.Fields.ValidFrom.Set || in.Fields.ValidFrom.Null) {
		v.add("valid_from", "required", "valid_from é obrigatório na sucessão: é a data em que a nova versão passa a valer")
	}
	if err := v.orNil(); err != nil {
		return nil, err
	}
	var clause *Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		// Contrato antes da cláusula: mesma ordem de trava de CreateClause e Terminate.
		probe, err := getClauseTx(ctx, tx, clauseID, false)
		if err != nil {
			return err
		}
		contract, err := getContractTx(ctx, tx, probe.ContractID, true)
		if err != nil {
			return err
		}
		current, err := getClauseTx(ctx, tx, clauseID, true)
		if err != nil {
			return err
		}
		if current.ReplacedAt != nil {
			return conflict("Esta versão já foi substituída por uma correção; crie a nova versão a partir da versão em vigor")
		}
		if in.Mode == "supersede" && current.ValidationStatus == "rejected" {
			return conflict("Versão rejeitada não pode ser sucedida; corrija-a (mode correct)")
		}
		var latest int
		if err := tx.QueryRow(ctx,
			`SELECT max(version) FROM contract_clauses WHERE lineage_id = $1`, current.LineageID).Scan(&latest); err != nil {
			return err
		}

		d := dataOf(current)
		d.amendmentID = nil
		oldValidTo := d.validTo
		if in.Mode == "supersede" {
			d.validTo = nil
		}
		d.merge(in.Fields)
		fromExtraction := in.Fields.ExtractionID.Set
		if fromExtraction {
			applyID(&d.extractionID, in.Fields.ExtractionID)
			if d.extractionID == nil {
				d.extractionMethod, d.confidence = "manual", nil
			}
		} else if in.Fields.DocumentID.Set || in.Fields.TextExcerpt.Set || in.Fields.PageNumber.Set {
			// Fonte informada à mão deixa de ser a extração herdada.
			d.extractionID, d.extractionMethod, d.confidence = nil, "manual", nil
		}
		d.validate(v)
		if err := v.orNil(); err != nil {
			return err
		}
		if in.Mode == "supersede" {
			if d.validFrom <= current.ValidFrom {
				return invalid("valid_from", "not_after_current",
					"valid_from da nova versão deve ser posterior ao início da versão atual ("+current.ValidFrom+")")
			}
			if !in.Fields.ValidTo.Set && oldValidTo != nil && *oldValidTo >= d.validFrom {
				d.validTo = oldValidTo
			}
		}
		d.withinContract(v, contract)
		if err := d.resolveSourcesTx(ctx, tx, v, contract, fromExtraction); err != nil {
			return err
		}
		if err := v.orNil(); err != nil {
			return err
		}

		id := uuid.New()
		action, changeKind := "contracts.clause_superseded", "superseded"
		var staleReason, staleWhere string
		staleArgs := []any{clauseID}
		if in.Mode == "supersede" {
			if current.ValidTo == nil || *current.ValidTo >= d.validFrom {
				if _, err := tx.Exec(ctx,
					`UPDATE contract_clauses SET valid_to = $2::date - 1 WHERE id = $1`, clauseID, d.validFrom); err != nil {
					return translateWrite(err)
				}
			}
			if err := insertClauseTx(ctx, tx, id, contract, current.LineageID, latest+1, &clauseID, changeKind, &reason, d, actor); err != nil {
				return err
			}
			staleReason = "A cláusula tem nova versão vigente a partir de " + d.validFrom + ": " + reason
			staleWhere = `u.clause_id = $1 AND (u.used_for_date IS NULL OR u.used_for_date >= $2::date)`
			staleArgs = append(staleArgs, d.validFrom)
		} else {
			action, changeKind = "contracts.clause_corrected", "corrected"
			// A versão antiga sai de vigor antes de a nova entrar (a restrição de sobreposição é imediata);
			// replaced_by_id aponta para ela mesma só até a nova linha existir.
			if _, err := tx.Exec(ctx,
				`UPDATE contract_clauses SET replaced_at = now(), replaced_by_id = id WHERE id = $1`, clauseID); err != nil {
				return err
			}
			if err := insertClauseTx(ctx, tx, id, contract, current.LineageID, latest+1, &clauseID, changeKind, &reason, d, actor); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`UPDATE contract_clauses SET replaced_by_id = $2 WHERE id = $1`, clauseID, id); err != nil {
				return err
			}
			staleReason = "A cláusula foi corrigida: " + reason
			staleWhere = `u.clause_id = $1`
		}
		if clause, err = getClauseTx(ctx, tx, id, false); err != nil {
			return err
		}
		if err := logTx(ctx, tx, contract.ClientID, actor, action, "contract_clause", id, current, clause); err != nil {
			return err
		}
		return flagUsagesTx(ctx, tx, s.mailer, contract, actor, &id, staleReason, staleWhere, staleArgs...)
	})
	if err != nil {
		return nil, err
	}
	return clause, nil
}

// ValidateClause registra a decisão humana sobre uma versão: validar ou rejeitar, com autor, instante
// e nota. Pendente aceita as duas decisões; validada pode ser rejeitada depois (revogação, com nota);
// rejeitada é definitiva — o caminho é corrigir, criando outra versão.
func (s *Service) ValidateClause(ctx context.Context, scope db.Scope, clauseID uuid.UUID, decision, note string, actor Actor) (*Clause, error) {
	v := &ValidationError{}
	if decision != "validate" && decision != "reject" {
		v.add("decision", "invalid_value", "decision deve ser validate ou reject")
	}
	note = strings.TrimSpace(note)
	if decision == "reject" && note == "" {
		v.add("note", "required", "note é obrigatório para rejeitar: registre o motivo")
	}
	if actor.UserID == nil {
		return nil, errors.New("validação de cláusula exige um usuário")
	}
	if err := v.orNil(); err != nil {
		return nil, err
	}
	var clause *Clause
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		probe, err := getClauseTx(ctx, tx, clauseID, false)
		if err != nil {
			return err
		}
		contract, err := getContractTx(ctx, tx, probe.ContractID, true)
		if err != nil {
			return err
		}
		before, err := getClauseTx(ctx, tx, clauseID, true)
		if err != nil {
			return err
		}
		switch {
		case before.ReplacedAt != nil:
			return conflict("Esta versão foi substituída e não recebe mais validação")
		case before.ValidationStatus == "rejected":
			return conflict("Versão rejeitada é definitiva; corrija a cláusula para criar outra versão")
		case before.ValidationStatus == "validated" && decision == "validate":
			return conflict("Esta versão já está validada")
		}
		status, action := "validated", "contracts.clause_validated"
		if decision == "reject" {
			status, action = "rejected", "contracts.clause_rejected"
		}
		var notePtr *string
		if note != "" {
			notePtr = &note
		}
		if _, err := tx.Exec(ctx,
			`UPDATE contract_clauses SET validation_status = $2, validated_by = $3, validated_at = now(),
			        validation_note = $4 WHERE id = $1`, clauseID, status, actor.UserID, notePtr); err != nil {
			return err
		}
		if clause, err = getClauseTx(ctx, tx, clauseID, false); err != nil {
			return err
		}
		if err := logTx(ctx, tx, contract.ClientID, actor, action, "contract_clause", clauseID,
			map[string]any{"validation_status": before.ValidationStatus},
			map[string]any{"validation_status": status, "note": notePtr}); err != nil {
			return err
		}
		if decision != "reject" {
			return nil
		}
		return flagUsagesTx(ctx, tx, s.mailer, contract, actor, nil,
			fmt.Sprintf("A cláusula (versão %d) foi rejeitada na validação: %s", before.Version, note),
			`u.clause_id = $1`, clauseID)
	})
	if err != nil {
		return nil, err
	}
	return clause, nil
}
