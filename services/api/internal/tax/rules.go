package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Rule é uma versão de regra tributária. Os doze campos da Seção 13 da especificação aparecem
// nomeados: identificador (rule_key), fonte (source), link oficial (official_url), publicação
// (published_at), vigência inicial (valid_from), vigência final (valid_to), abrangência (scope e
// scope_code), regra anterior (previous_rule_id), regra atual (o conteúdo desta versão), histórico
// de alterações (GET /tax/rules/{id}/history), data de verificação (verified_at) e status de
// validação (verification_status).
type Rule struct {
	ID                 uuid.UUID       `json:"id"`
	RuleKey            string          `json:"rule_key"`
	Version            int             `json:"version"`
	Title              string          `json:"title"`
	LegalCitation      string          `json:"legal_citation"`
	Summary            string          `json:"summary"`
	Scope              string          `json:"scope"`
	ScopeCode          *string         `json:"scope_code"`
	TaxType            string          `json:"tax_type"`
	Source             string          `json:"source"`
	OfficialURL        string          `json:"official_url"`
	PublishedAt        string          `json:"published_at"`
	ValidFrom          string          `json:"valid_from"`
	ValidTo            *string         `json:"valid_to"`
	Rate               *string         `json:"rate"`
	CalculationBase    string          `json:"calculation_base"`
	AppliesToRegimes   []string        `json:"applies_to_regimes"`
	Retroactive        bool            `json:"retroactive"`
	RetroactiveBasis   *string         `json:"retroactive_basis"`
	RulePayload        json.RawMessage `json:"rule_payload"`
	PreviousRuleID     *uuid.UUID      `json:"previous_rule_id"`
	ChangeKind         string          `json:"change_kind"`
	ChangeReason       *string         `json:"change_reason"`
	VerificationStatus string          `json:"verification_status"`
	VerifiedAt         *time.Time      `json:"verified_at"`
	VerifiedBy         *uuid.UUID      `json:"verified_by"`
	VerifiedByName     *string         `json:"verified_by_name"`
	VerificationNote   *string         `json:"verification_note"`
	ReplacedAt         *time.Time      `json:"replaced_at"`
	ReplacedByID       *uuid.UUID      `json:"replaced_by_id"`
	CreatedBy          *uuid.UUID      `json:"created_by"`
	CreatedByName      *string         `json:"created_by_name"`
	CreatedAt          time.Time       `json:"created_at"`
	// InForce: versão não substituída cuja vigência contém hoje. Não diz nada sobre outras datas.
	InForce bool `json:"in_force"`
}

// RuleDetail é a versão pedida com todas as versões da mesma rule_key, da mais nova para a mais antiga.
type RuleDetail struct {
	Rule
	Versions []Rule `json:"versions"`
}

// RuleHistory é um registro de tax_rule_history.
type RuleHistory struct {
	ID            uuid.UUID       `json:"id"`
	RuleKey       string          `json:"rule_key"`
	TaxRuleID     uuid.UUID       `json:"tax_rule_id"`
	Version       int             `json:"version"`
	ChangeType    string          `json:"change_type"`
	Before        json.RawMessage `json:"before"`
	After         json.RawMessage `json:"after"`
	Reason        *string         `json:"reason"`
	ChangedBy     *uuid.UUID      `json:"changed_by"`
	ChangedByName *string         `json:"changed_by_name"`
	ChangedAt     time.Time       `json:"changed_at"`
}

// RuleInput é o conteúdo de uma versão de regra, ainda não validado.
type RuleInput struct {
	RuleKey          string
	Title            string
	LegalCitation    string
	Summary          string
	Scope            string
	ScopeCode        *string
	TaxType          string
	Source           string
	OfficialURL      string
	PublishedAt      string
	ValidFrom        string
	ValidTo          *string
	Rate             *string
	CalculationBase  string
	AppliesToRegimes []string
	Retroactive      bool
	RetroactiveBasis *string
	RulePayload      json.RawMessage
	// Só para novas versões.
	Mode         string
	ChangeReason string
}

type RuleFilter struct {
	TaxType         string
	Scope           string
	ScopeCode       string
	ValidOn         string
	Query           string
	Status          string
	IncludeReplaced bool
	Page            PageRequest
}

const ruleColumns = `r.id, r.rule_key, r.version, r.title, r.legal_citation, r.summary, r.scope, r.scope_code,
	r.tax_type, r.source, r.official_url, r.published_at::text, r.valid_from::text, r.valid_to::text, r.rate::text,
	r.calculation_base, r.applies_to_regimes, r.retroactive, r.retroactive_basis, r.rule_payload::text,
	r.previous_rule_id, r.change_kind, r.change_reason, r.verification_status, r.verified_at, r.verified_by,
	(SELECT u.full_name FROM users u WHERE u.id = r.verified_by), r.verification_note, r.replaced_at,
	r.replaced_by_id, r.created_by, (SELECT u.full_name FROM users u WHERE u.id = r.created_by), r.created_at`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	var payload string
	err := row.Scan(&r.ID, &r.RuleKey, &r.Version, &r.Title, &r.LegalCitation, &r.Summary, &r.Scope, &r.ScopeCode,
		&r.TaxType, &r.Source, &r.OfficialURL, &r.PublishedAt, &r.ValidFrom, &r.ValidTo, &r.Rate,
		&r.CalculationBase, &r.AppliesToRegimes, &r.Retroactive, &r.RetroactiveBasis, &payload,
		&r.PreviousRuleID, &r.ChangeKind, &r.ChangeReason, &r.VerificationStatus, &r.VerifiedAt, &r.VerifiedBy,
		&r.VerifiedByName, &r.VerificationNote, &r.ReplacedAt, &r.ReplacedByID, &r.CreatedBy, &r.CreatedByName,
		&r.CreatedAt)
	r.RulePayload = json.RawMessage(payload)
	if r.AppliesToRegimes == nil {
		r.AppliesToRegimes = []string{}
	}
	return r, err
}

func collectRules(rows pgx.Rows) ([]Rule, error) {
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) markInForce(rules []Rule) {
	today := s.today()
	for i := range rules {
		rules[i].InForce = rules[i].ReplacedAt == nil && covers(rules[i].ValidFrom, rules[i].ValidTo, today)
	}
}

func getRuleTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*Rule, error) {
	query := `SELECT ` + ruleColumns + ` FROM tax_rules r WHERE r.id = $1`
	if lock {
		query += ` FOR UPDATE OF r`
	}
	r, err := scanRule(tx.QueryRow(ctx, query, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func versionsTx(ctx context.Context, tx pgx.Tx, ruleKey string) ([]Rule, error) {
	rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM tax_rules r WHERE r.rule_key = $1 ORDER BY r.version DESC`, ruleKey)
	if err != nil {
		return nil, err
	}
	return collectRules(rows)
}

// ListRules lista versões de regra. Por padrão ficam de fora as substituídas por correção.
// Com valid_on, só entram as versões cuja vigência contém a data (BR-082).
func (s *Service) ListRules(ctx context.Context, scope db.Scope, f RuleFilter) ([]Rule, string, error) {
	cur, err := decodeCursor(f.Page.Cursor)
	if err != nil {
		return nil, "", err
	}
	conds := []string{}
	args := []any{}
	arg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if !f.IncludeReplaced {
		conds = append(conds, "r.replaced_at IS NULL")
	}
	if f.TaxType != "" {
		conds = append(conds, "r.tax_type = "+arg(f.TaxType))
	}
	if f.Scope != "" {
		conds = append(conds, "r.scope = "+arg(f.Scope))
	}
	if f.ScopeCode != "" {
		conds = append(conds, "r.scope_code = "+arg(f.ScopeCode))
	}
	if f.Status != "" {
		conds = append(conds, "r.verification_status = "+arg(f.Status))
	}
	if f.ValidOn != "" {
		p := arg(f.ValidOn)
		conds = append(conds, "r.valid_from <= "+p+"::date AND (r.valid_to IS NULL OR r.valid_to >= "+p+"::date)")
	}
	if term := strings.TrimSpace(f.Query); term != "" {
		p := arg("%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(term) + "%")
		conds = append(conds, "(r.title ILIKE "+p+" OR r.rule_key ILIKE "+p+" OR r.legal_citation ILIKE "+p+" OR r.summary ILIKE "+p+")")
	}
	if cur != nil {
		conds = append(conds, "(r.created_at, r.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	limit := f.Page.limit()
	var out []Rule
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM tax_rules r`+where+
			` ORDER BY r.created_at DESC, r.id DESC LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		out, err = collectRules(rows)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].CreatedAt, out[limit-1].ID)
	}
	s.markInForce(out)
	return out, next, nil
}

func (s *Service) GetRule(ctx context.Context, scope db.Scope, id uuid.UUID) (*RuleDetail, error) {
	var detail RuleDetail
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rule, err := getRuleTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		detail.Rule = *rule
		detail.Versions, err = versionsTx(ctx, tx, rule.RuleKey)
		return err
	})
	if err != nil {
		return nil, err
	}
	one := []Rule{detail.Rule}
	s.markInForce(one)
	detail.Rule = one[0]
	s.markInForce(detail.Versions)
	return &detail, nil
}

func (s *Service) RuleHistory(ctx context.Context, scope db.Scope, id uuid.UUID) ([]RuleHistory, error) {
	out := []RuleHistory{}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rule, err := getRuleTx(ctx, tx, id, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT h.id, h.rule_key, h.tax_rule_id, h.version, h.change_type, h.before::text, h.after::text, h.reason,
			        h.changed_by, (SELECT u.full_name FROM users u WHERE u.id = h.changed_by), h.changed_at
			   FROM tax_rule_history h WHERE h.rule_key = $1 ORDER BY h.changed_at DESC, h.seq DESC`, rule.RuleKey)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h RuleHistory
			var before, after *string
			if err := rows.Scan(&h.ID, &h.RuleKey, &h.TaxRuleID, &h.Version, &h.ChangeType, &before, &after, &h.Reason,
				&h.ChangedBy, &h.ChangedByName, &h.ChangedAt); err != nil {
				return err
			}
			h.Before, h.After = rawOrNull(before), rawOrNull(after)
			out = append(out, h)
		}
		return rows.Err()
	})
	return out, err
}

func rawOrNull(value *string) json.RawMessage {
	if value == nil {
		return json.RawMessage("null")
	}
	return json.RawMessage(*value)
}

func validateRule(in *RuleInput, newVersion bool) error {
	e := &ValidationError{}
	text := func(field string, value *string, label string) {
		*value = strings.TrimSpace(*value)
		if *value == "" {
			e.add(field, "required", label+" é obrigatório")
		}
	}
	if !newVersion {
		in.RuleKey = strings.TrimSpace(in.RuleKey)
		if !ruleKeyPattern.MatchString(in.RuleKey) {
			e.add("rule_key", "invalid_value",
				"rule_key deve ter de 3 a 80 caracteres: letras minúsculas, dígitos, ponto, hífen ou sublinhado")
		}
	} else {
		in.Mode = strings.TrimSpace(in.Mode)
		if in.Mode != "supersede" && in.Mode != "correct" {
			e.add("mode", "invalid_value", "mode deve ser supersede ou correct")
		}
		text("change_reason", &in.ChangeReason, "O motivo da alteração")
	}
	text("title", &in.Title, "O título")
	text("legal_citation", &in.LegalCitation, "A citação do dispositivo legal")
	text("summary", &in.Summary, "O resumo da regra")
	if !contains(Scopes, in.Scope) {
		e.add("scope", "invalid_value", "scope deve ser federal, state ou municipal")
	}
	in.ScopeCode = trimPtr(in.ScopeCode)
	switch in.Scope {
	case "federal":
		if in.ScopeCode != nil {
			e.add("scope_code", "invalid_value", "Regra federal não tem scope_code")
		}
	case "state":
		if in.ScopeCode != nil {
			upper := strings.ToUpper(*in.ScopeCode)
			in.ScopeCode = &upper
		}
		if in.ScopeCode == nil || !statePattern.MatchString(*in.ScopeCode) {
			e.add("scope_code", "invalid_value", "Regra estadual exige a sigla da UF em scope_code")
		}
	case "municipal":
		if in.ScopeCode == nil || !municipalityPattern.MatchString(*in.ScopeCode) {
			e.add("scope_code", "invalid_value", "Regra municipal exige o código IBGE de 7 dígitos em scope_code")
		}
	}
	if !contains(TaxTypes, in.TaxType) {
		e.add("tax_type", "invalid_value", "tax_type inválido")
	}
	if !contains(Sources, in.Source) {
		e.add("source", "invalid_value", "source deve ser uma das fontes oficiais")
	}
	in.OfficialURL = strings.TrimSpace(in.OfficialURL)
	if !urlPattern.MatchString(in.OfficialURL) {
		e.add("official_url", "invalid_value", "official_url deve ser o endereço https da fonte oficial")
	}
	if t, ok := parseDate(in.PublishedAt); !ok {
		e.add("published_at", "invalid_date", "published_at deve estar em AAAA-MM-DD")
	} else {
		in.PublishedAt = t.Format(time.DateOnly)
	}
	from, okFrom := parseDate(in.ValidFrom)
	if !okFrom {
		e.add("valid_from", "invalid_date", "valid_from deve estar em AAAA-MM-DD")
	} else {
		in.ValidFrom = from.Format(time.DateOnly)
	}
	in.ValidTo = trimPtr(in.ValidTo)
	if in.ValidTo != nil {
		to, ok := parseDate(*in.ValidTo)
		switch {
		case !ok:
			e.add("valid_to", "invalid_date", "valid_to deve estar em AAAA-MM-DD")
		case okFrom && to.Before(from):
			e.add("valid_to", "before_start", "valid_to não pode ser anterior a valid_from")
		default:
			value := to.Format(time.DateOnly)
			in.ValidTo = &value
		}
	}
	in.Rate = trimPtr(in.Rate)
	if in.Rate != nil {
		if d, ok := parseRate(*in.Rate); !ok {
			e.add("rate", "invalid_value", "rate deve ser um percentual decimal não negativo com até 8 casas")
		} else {
			value := d.String()
			in.Rate = &value
		}
	}
	if in.CalculationBase == "" {
		in.CalculationBase = "none"
	}
	if !contains(CalculationBases, in.CalculationBase) {
		e.add("calculation_base", "invalid_value", "calculation_base deve ser none, sales_gross ou inflow_gross")
	} else if in.CalculationBase != "none" && in.Rate == nil {
		e.add("rate", "required", "Regra com base de cálculo exige a alíquota")
	}
	regimes := []string{}
	for _, regime := range in.AppliesToRegimes {
		regime = strings.TrimSpace(regime)
		if regime == RegimeUndefined || !contains(Regimes, regime) {
			e.add("applies_to_regimes", "invalid_value", "applies_to_regimes só aceita simples_nacional, lucro_presumido e lucro_real")
			break
		}
		if !contains(regimes, regime) {
			regimes = append(regimes, regime)
		}
	}
	in.AppliesToRegimes = regimes
	in.RetroactiveBasis = trimPtr(in.RetroactiveBasis)
	if in.Retroactive && in.RetroactiveBasis == nil {
		e.add("retroactive_basis", "required", "Retroatividade só é registrada com o dispositivo da própria norma que a determina")
	}
	if !in.Retroactive {
		in.RetroactiveBasis = nil
	}
	if len(in.RulePayload) == 0 || string(in.RulePayload) == "null" {
		in.RulePayload = json.RawMessage(`{}`)
	} else {
		var object map[string]any
		if err := json.Unmarshal(in.RulePayload, &object); err != nil {
			e.add("rule_payload", "invalid_value", "rule_payload deve ser um objeto JSON")
		}
	}
	return e.orNil()
}

func insertRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, in RuleInput, version int, previous *uuid.UUID,
	changeKind string, actor Actor) error {
	var reason *string
	if changeKind != "created" {
		reason = &in.ChangeReason
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO tax_rules (id, rule_key, version, title, legal_citation, summary, scope, scope_code, tax_type,
		        source, official_url, published_at, valid_from, valid_to, rate, calculation_base, applies_to_regimes,
		        retroactive, retroactive_basis, rule_payload, previous_rule_id, change_kind, change_reason, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::date, $13::date, $14::date, $15::numeric, $16, $17,
		         $18, $19, $20::jsonb, $21, $22, $23, $24)`,
		id, in.RuleKey, version, in.Title, in.LegalCitation, in.Summary, in.Scope, in.ScopeCode, in.TaxType,
		in.Source, in.OfficialURL, in.PublishedAt, in.ValidFrom, in.ValidTo, in.Rate, in.CalculationBase,
		in.AppliesToRegimes, in.Retroactive, in.RetroactiveBasis, string(in.RulePayload), previous, changeKind,
		reason, actor.UserID)
	return err
}

func writeHistory(ctx context.Context, tx pgx.Tx, rule *Rule, changeType string, before, after any, reason string, actor Actor) error {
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
	b, err := encode(before)
	if err != nil {
		return err
	}
	a, err := encode(after)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO tax_rule_history (rule_key, tax_rule_id, version, change_type, before, after, reason, changed_by)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, nullif($7, ''), $8)`,
		rule.RuleKey, rule.ID, rule.Version, changeType, b, a, reason, actor.UserID)
	return err
}

// ruleScope devolve o escopo das escritas em regra. A legislação é global da instância: uma
// alteração precisa alcançar as análises de TODOS os clientes que usaram a regra para marcá-las,
// inclusive as que o autor da alteração não enxerga. Por isso a escrita roda sem restrição de
// carteira, de propósito; nenhuma linha de cliente volta na resposta.
func ruleScope(actor Actor) db.Scope {
	return db.UnrestrictedScope(actor.UserID)
}

// CreateRule cadastra uma regra nova (versão 1), sempre "unverified": ela só produz conclusão
// depois de verificada contra a fonte oficial (BR-083).
func (s *Service) CreateRule(ctx context.Context, in RuleInput, actor Actor) (*Rule, error) {
	if err := validateRule(&in, false); err != nil {
		return nil, err
	}
	id := uuid.New()
	var created *Rule
	err := s.repo.database.InScope(ctx, ruleScope(actor), func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_rules WHERE rule_key = $1)`, in.RuleKey).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrRuleKeyTaken
		}
		if err := insertRule(ctx, tx, id, in, 1, nil, "created", actor); err != nil {
			return err
		}
		var err error
		if created, err = getRuleTx(ctx, tx, id, false); err != nil {
			return err
		}
		if err := writeHistory(ctx, tx, created, "created", nil, created, "", actor); err != nil {
			return err
		}
		return ops.LogTx(ctx, tx, actor.entry(nil, "tax.rule_created", "tax_rule", id.String(), nil, created))
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	one := []Rule{*created}
	s.markInForce(one)
	return &one[0], nil
}

// AddRuleVersion cria uma nova versão a partir de targetID. supersede: a norma mudou a partir de
// valid_from — a versão anterior tem a vigência encerrada na véspera e continua valendo para fatos
// anteriores. correct: o cadastro estava errado — a versão alvo é marcada como substituída e deixa
// de valer para qualquer data. Em ambos os casos a nova versão nasce "unverified", a alteração vira
// tax_updates, as análises que usaram a versão anterior são marcadas e os interessados notificados.
func (s *Service) AddRuleVersion(ctx context.Context, targetID uuid.UUID, in RuleInput, actor Actor) (*Rule, error) {
	if err := validateRule(&in, true); err != nil {
		return nil, err
	}
	id := uuid.New()
	var created *Rule
	err := s.repo.database.InScope(ctx, ruleScope(actor), func(ctx context.Context, tx pgx.Tx) error {
		target, err := getRuleTx(ctx, tx, targetID, true)
		if err != nil {
			return err
		}
		if target.ReplacedAt != nil {
			return ErrReplaced
		}
		in.RuleKey = target.RuleKey
		// Serializa as escritas da mesma rule_key: a numeração de versão não pode colidir.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('hermes.tax_rule:' || $1, 0))`, target.RuleKey); err != nil {
			return err
		}
		versions, err := versionsTx(ctx, tx, target.RuleKey)
		if err != nil {
			return err
		}
		version := versions[0].Version + 1
		before := *target
		var staleFrom *string
		changeType := "corrected"

		if in.Mode == "supersede" {
			changeType = "superseded"
			for _, v := range versions {
				if v.ReplacedAt == nil && v.ValidFrom > target.ValidFrom {
					return ErrNotLatest
				}
			}
			if in.ValidFrom <= target.ValidFrom {
				return invalid("valid_from", "not_after_previous",
					"A nova vigência deve começar depois do início da versão anterior ("+target.ValidFrom+")")
			}
			if target.ValidTo == nil || *target.ValidTo >= in.ValidFrom {
				closed := dayBefore(in.ValidFrom)
				if _, err := tx.Exec(ctx, `UPDATE tax_rules SET valid_to = $2::date WHERE id = $1`, target.ID, closed); err != nil {
					return err
				}
				after := before
				after.ValidTo = &closed
				if err := writeHistory(ctx, tx, target, "validity_closed", before, after, in.ChangeReason, actor); err != nil {
					return err
				}
			}
			staleFrom = &in.ValidFrom
		} else {
			// Mesma manobra do perfil: a alvo aponta para si até a versão corrigida existir.
			if _, err := tx.Exec(ctx,
				`UPDATE tax_rules SET replaced_at = now(), replaced_by_id = id, verification_status = 'superseded' WHERE id = $1`,
				target.ID); err != nil {
				return err
			}
		}
		if err := insertRule(ctx, tx, id, in, version, &target.ID, changeType, actor); err != nil {
			return err
		}
		if in.Mode == "correct" {
			if _, err := tx.Exec(ctx, `UPDATE tax_rules SET replaced_by_id = $2 WHERE id = $1`, target.ID, id); err != nil {
				return err
			}
		}
		if created, err = getRuleTx(ctx, tx, id, false); err != nil {
			return err
		}
		if err := writeHistory(ctx, tx, created, changeType, before, created, in.ChangeReason, actor); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, actor.entry(nil, "tax.rule_"+changeType, "tax_rule", id.String(), before, created)); err != nil {
			return err
		}
		summary := fmt.Sprintf("A regra %s (%s) ganhou a versão %d, em vigor a partir de %s. Motivo: %s",
			created.RuleKey, created.Title, created.Version, created.ValidFrom, in.ChangeReason)
		if in.Mode == "correct" {
			summary = fmt.Sprintf("A versão %d da regra %s (%s) foi corrigida pela versão %d. Motivo: %s",
				target.Version, created.RuleKey, created.Title, created.Version, in.ChangeReason)
		}
		return registerUpdate(ctx, tx, s.mailer, target.ID, created, changeType, summary, staleFrom)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	one := []Rule{*created}
	s.markInForce(one)
	return &one[0], nil
}

// VerifyRule registra o resultado da conferência da regra contra a fonte oficial.
func (s *Service) VerifyRule(ctx context.Context, id uuid.UUID, status, note string, actor Actor) (*Rule, error) {
	status = strings.TrimSpace(status)
	note = strings.TrimSpace(note)
	if !contains(VerifyStatuses, status) {
		return nil, invalid("status", "invalid_value", "status deve ser verified, disputed ou unverified")
	}
	if status != "verified" && note == "" {
		return nil, invalid("note", "required", "Marcar a regra como contestada ou não verificada exige o motivo")
	}
	if actor.UserID == nil {
		return nil, invalid("status", "invalid_value", "A verificação exige um usuário identificado")
	}
	var updated *Rule
	err := s.repo.database.InScope(ctx, ruleScope(actor), func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRuleTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if current.ReplacedAt != nil {
			return ErrReplaced
		}
		if _, err := tx.Exec(ctx,
			`UPDATE tax_rules SET verification_status = $2, verified_at = now(), verified_by = $3,
			        verification_note = nullif($4, '') WHERE id = $1`, id, status, actor.UserID, note); err != nil {
			return err
		}
		if updated, err = getRuleTx(ctx, tx, id, false); err != nil {
			return err
		}
		statusOf := func(r *Rule) map[string]any {
			return map[string]any{"verification_status": r.VerificationStatus, "verified_at": r.VerifiedAt,
				"verification_note": r.VerificationNote}
		}
		if err := writeHistory(ctx, tx, updated, "verification_changed", statusOf(current), statusOf(updated), note, actor); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, actor.entry(nil, "tax.rule_verification_changed", "tax_rule", id.String(),
			statusOf(current), statusOf(updated))); err != nil {
			return err
		}
		if current.VerificationStatus == status {
			return nil
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tax_analysis_rules WHERE tax_rule_id = $1)`, id).Scan(&used); err != nil {
			return err
		}
		if !used {
			return nil
		}
		summary := fmt.Sprintf("A verificação da regra %s (%s), versão %d, mudou de %s para %s.",
			updated.RuleKey, updated.Title, updated.Version, current.VerificationStatus, status)
		return registerUpdate(ctx, tx, s.mailer, id, updated, "verification_changed", summary, nil)
	})
	if err != nil {
		return nil, translateWrite(err)
	}
	one := []Rule{*updated}
	s.markInForce(one)
	return &one[0], nil
}

// registerUpdate grava a alteração legislativa (BR-084): marca como desatualizadas as análises que
// usaram usedRuleID — todas, ou só as cujo período alcança staleFrom quando a mudança vale a partir
// de uma data —, registra tax_updates e notifica. Exige transação sem restrição de carteira.
func registerUpdate(ctx context.Context, tx pgx.Tx, mailer notify.Dispatcher, usedRuleID uuid.UUID, current *Rule, changeType, summary string, staleFrom *string) error {
	reason := summary + " Refaça a análise para aplicar a versão vigente."
	rows, err := tx.Query(ctx,
		`UPDATE tax_analyses a SET stale = true, stale_at = now(), stale_reason = $2
		  WHERE a.id IN (SELECT ar.analysis_id FROM tax_analysis_rules ar WHERE ar.tax_rule_id = $1)
		    AND NOT a.stale AND ($3::date IS NULL OR a.period_end >= $3::date)
		RETURNING a.client_id, a.company_id`, usedRuleID, reason, staleFrom)
	if err != nil {
		return err
	}
	companies := []uuid.UUID{}
	clients := []uuid.UUID{}
	seenCompany := map[uuid.UUID]bool{}
	seenClient := map[uuid.UUID]bool{}
	count := 0
	for rows.Next() {
		var clientID, companyID uuid.UUID
		if err := rows.Scan(&clientID, &companyID); err != nil {
			rows.Close()
			return err
		}
		count++
		if !seenCompany[companyID] {
			seenCompany[companyID] = true
			companies = append(companies, companyID)
		}
		if !seenClient[clientID] {
			seenClient[clientID] = true
			clients = append(clients, clientID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var updateID uuid.UUID
	if err := tx.QueryRow(ctx,
		`INSERT INTO tax_updates (tax_rule_id, rule_key, change_type, summary, affected_company_ids,
		        affected_analysis_count, notification_sent_at)
		 VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING id`,
		current.ID, current.RuleKey, changeType, summary, companies, count).Scan(&updateID); err != nil {
		return err
	}
	return notifyRuleChange(ctx, tx, mailer, current, summary, clients, count)
}

func notifyRuleChange(ctx context.Context, tx pgx.Tx, mailer notify.Dispatcher, rule *Rule, summary string, clients []uuid.UUID, analyses int) error {
	link := "/tributacao/regras/" + rule.ID.String()
	body := summary
	if analyses > 0 {
		body += fmt.Sprintf(" %d análise(s) tributária(s) que usaram a regra foram marcadas como desatualizadas.", analyses)
	}
	if err := ops.NotifyTx(ctx, tx, ops.Notification{Kind: "tax.rule_changed", Severity: "warning",
		Title: "Alteração em regra tributária: " + rule.Title, Body: body, Link: link,
		EntityType: "tax_rule", EntityID: rule.ID.String()}); err != nil {
		return err
	}
	for _, clientID := range clients {
		id := clientID
		if err := ops.NotifyTx(ctx, tx, ops.Notification{ClientID: &id, Kind: "tax.rule_changed", Severity: "warning",
			Title: "Análise tributária desatualizada: " + rule.Title,
			Body:  summary + " Há análise deste cliente que usou a regra e precisa ser refeita.", Link: link,
			EntityType: "tax_rule", EntityID: rule.ID.String()}); err != nil {
			return err
		}
		if mailer == nil {
			continue
		}
		if err := mailer.EnqueueToClientTx(ctx, tx, id, "tax.read", notify.Request{
			Template:   "tax.rule_changed",
			EntityType: "tax_rule",
			EntityID:   rule.ID.String(),
			Facts: []notify.Fact{
				{Label: "Regra", Value: rule.Title},
				{Label: "Versão", Value: strconv.Itoa(rule.Version), Mono: true},
				{Label: "Análises a refazer", Value: strconv.Itoa(analyses), Mono: true},
			},
			ActionPath: link,
		}); err != nil {
			return err
		}
	}
	return nil
}

// DetectExpired registra como alteração legislativa as regras cuja vigência terminou sem versão
// sucessora, e notifica. É idempotente: cada versão expirada gera um único tax_updates.
// Tem a assinatura de housekeeping.Routine.Run.
func (s *Service) DetectExpired(ctx context.Context) (int, error) {
	today := s.today()
	created := 0
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+ruleColumns+` FROM tax_rules r
			  WHERE r.replaced_at IS NULL AND r.valid_to IS NOT NULL AND r.valid_to < $1::date
			    AND NOT EXISTS (SELECT 1 FROM tax_rules n WHERE n.rule_key = r.rule_key AND n.replaced_at IS NULL
			                     AND n.valid_from > r.valid_to)
			    AND NOT EXISTS (SELECT 1 FROM tax_updates u WHERE u.tax_rule_id = r.id AND u.change_type = 'expired')
			  ORDER BY r.valid_to, r.id
			  FOR UPDATE OF r SKIP LOCKED`, today)
		if err != nil {
			return err
		}
		expired, err := collectRules(rows)
		if err != nil {
			return err
		}
		for i := range expired {
			rule := &expired[i]
			summary := fmt.Sprintf("A regra %s (%s), versão %d, deixou de vigorar em %s e não tem versão sucessora cadastrada. "+
				"Fatos geradores posteriores a essa data ficam sem conclusão até que a norma vigente seja registrada.",
				rule.RuleKey, rule.Title, rule.Version, *rule.ValidTo)
			companies := []uuid.UUID{}
			clients := []uuid.UUID{}
			seen := map[uuid.UUID]bool{}
			affected, err := tx.Query(ctx,
				`SELECT DISTINCT a.client_id, a.company_id FROM tax_analyses a
				   JOIN tax_analysis_rules ar ON ar.analysis_id = a.id WHERE ar.tax_rule_id = $1`, rule.ID)
			if err != nil {
				return err
			}
			for affected.Next() {
				var clientID, companyID uuid.UUID
				if err := affected.Scan(&clientID, &companyID); err != nil {
					affected.Close()
					return err
				}
				companies = append(companies, companyID)
				if !seen[clientID] {
					seen[clientID] = true
					clients = append(clients, clientID)
				}
			}
			affected.Close()
			if err := affected.Err(); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx,
				`INSERT INTO tax_updates (tax_rule_id, rule_key, change_type, summary, affected_company_ids, notification_sent_at)
				 VALUES ($1, $2, 'expired', $3, $4, now()) ON CONFLICT DO NOTHING`,
				rule.ID, rule.RuleKey, summary, companies)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			if err := writeHistory(ctx, tx, rule, "expired", nil, map[string]any{"valid_to": rule.ValidTo}, "", Actor{}); err != nil {
				return err
			}
			if err := ops.LogTx(ctx, tx, ops.Entry{ActorType: "worker", Action: "tax.rule_expired", EntityType: "tax_rule",
				EntityID: rule.ID.String(), After: map[string]any{"rule": rule.RuleKey, "version": rule.Version, "valid_to": rule.ValidTo}}); err != nil {
				return err
			}
			// Expiração não invalida análises de períodos cobertos pela vigência: só avisa.
			if err := notifyRuleChange(ctx, tx, s.mailer, rule, summary, clients, 0); err != nil {
				return err
			}
			created++
		}
		return nil
	})
	return created, err
}

// Update é uma alteração legislativa registrada.
type Update struct {
	ID            uuid.UUID `json:"id"`
	TaxRuleID     uuid.UUID `json:"tax_rule_id"`
	RuleKey       string    `json:"rule_key"`
	RuleTitle     string    `json:"rule_title"`
	RuleVersion   int       `json:"rule_version"`
	ChangeType    string    `json:"change_type"`
	Summary       string    `json:"summary"`
	DetectedAt    time.Time `json:"detected_at"`
	allCompanyIDs []uuid.UUID
	// AffectedCompanies traz só as empresas afetadas que o escopo de quem consulta enxerga.
	AffectedCompanies []AffectedCompany `json:"affected_companies"`
	// AffectedAnalysisCount é o total da instância; nulo para quem tem carteira restrita.
	AffectedAnalysisCount *int       `json:"affected_analysis_count"`
	NotificationSentAt    *time.Time `json:"notification_sent_at"`
	ImpactAssessment      *string    `json:"impact_assessment"`
	ReviewedBy            *uuid.UUID `json:"reviewed_by"`
	ReviewedByName        *string    `json:"reviewed_by_name"`
	ReviewedAt            *time.Time `json:"reviewed_at"`
}

type AffectedCompany struct {
	ID        uuid.UUID `json:"id"`
	ClientID  uuid.UUID `json:"client_id"`
	LegalName string    `json:"legal_name"`
}

const updateColumns = `u.id, u.tax_rule_id, u.rule_key, r.title, r.version, u.change_type, u.summary, u.detected_at,
	u.affected_company_ids, u.affected_analysis_count, u.notification_sent_at, u.impact_assessment, u.reviewed_by,
	(SELECT us.full_name FROM users us WHERE us.id = u.reviewed_by), u.reviewed_at`

func scanUpdate(row pgx.Row, scope db.Scope) (Update, error) {
	var u Update
	var count int
	err := row.Scan(&u.ID, &u.TaxRuleID, &u.RuleKey, &u.RuleTitle, &u.RuleVersion, &u.ChangeType, &u.Summary, &u.DetectedAt,
		&u.allCompanyIDs, &count, &u.NotificationSentAt, &u.ImpactAssessment, &u.ReviewedBy, &u.ReviewedByName, &u.ReviewedAt)
	if scope.All {
		u.AffectedAnalysisCount = &count
	}
	u.AffectedCompanies = []AffectedCompany{}
	return u, err
}

// fillCompanies resolve as empresas afetadas sob a RLS do chamador: o que ele não enxerga não aparece.
func fillCompanies(ctx context.Context, tx pgx.Tx, updates []Update) error {
	for i := range updates {
		if len(updates[i].allCompanyIDs) == 0 {
			continue
		}
		rows, err := tx.Query(ctx,
			`SELECT id, client_id, legal_name FROM companies WHERE id = ANY($1) ORDER BY legal_name, id`, updates[i].allCompanyIDs)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c AffectedCompany
			if err := rows.Scan(&c.ID, &c.ClientID, &c.LegalName); err != nil {
				rows.Close()
				return err
			}
			updates[i].AffectedCompanies = append(updates[i].AffectedCompanies, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

type UpdateFilter struct {
	RuleID  *uuid.UUID
	Pending bool
	Page    PageRequest
}

func (s *Service) ListUpdates(ctx context.Context, scope db.Scope, f UpdateFilter) ([]Update, string, error) {
	cur, err := decodeCursor(f.Page.Cursor)
	if err != nil {
		return nil, "", err
	}
	conds := []string{"true"}
	args := []any{}
	arg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.RuleID != nil {
		conds = append(conds, "u.rule_key = (SELECT rule_key FROM tax_rules WHERE id = "+arg(*f.RuleID)+")")
	}
	if f.Pending {
		conds = append(conds, "u.reviewed_at IS NULL")
	}
	if cur != nil {
		conds = append(conds, "(u.detected_at, u.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	limit := f.Page.limit()
	out := []Update{}
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+updateColumns+` FROM tax_updates u JOIN tax_rules r ON r.id = u.tax_rule_id WHERE `+
			strings.Join(conds, " AND ")+` ORDER BY u.detected_at DESC, u.id DESC LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			u, err := scanUpdate(rows, scope)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		return fillCompanies(ctx, tx, out)
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].DetectedAt, out[limit-1].ID)
	}
	return out, next, nil
}

// AssessUpdate registra a avaliação de impacto de uma alteração legislativa. Uma vez registrada,
// não é reescrita: nova avaliação é assunto de nova alteração ou da trilha.
func (s *Service) AssessUpdate(ctx context.Context, scope db.Scope, id uuid.UUID, assessment string, actor Actor) (*Update, error) {
	assessment = strings.TrimSpace(assessment)
	if assessment == "" {
		return nil, invalid("impact_assessment", "required", "A avaliação de impacto é obrigatória")
	}
	if actor.UserID == nil {
		return nil, invalid("impact_assessment", "invalid_value", "A avaliação exige um usuário identificado")
	}
	var out Update
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var reviewed *time.Time
		err := tx.QueryRow(ctx, `SELECT reviewed_at FROM tax_updates WHERE id = $1 FOR UPDATE`, id).Scan(&reviewed)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if reviewed != nil {
			return ErrAlreadyAssessed
		}
		if _, err := tx.Exec(ctx,
			`UPDATE tax_updates SET impact_assessment = $2, reviewed_by = $3, reviewed_at = now() WHERE id = $1`,
			id, assessment, actor.UserID); err != nil {
			return err
		}
		out, err = scanUpdate(tx.QueryRow(ctx,
			`SELECT `+updateColumns+` FROM tax_updates u JOIN tax_rules r ON r.id = u.tax_rule_id WHERE u.id = $1`, id), scope)
		if err != nil {
			return err
		}
		one := []Update{out}
		if err := fillCompanies(ctx, tx, one); err != nil {
			return err
		}
		out = one[0]
		return ops.LogTx(ctx, tx, actor.entry(nil, "tax.update_assessed", "tax_update", id.String(), nil,
			map[string]any{"rule": out.RuleKey, "change_type": out.ChangeType, "impact_assessment": assessment}))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
