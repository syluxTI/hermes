package tax

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// Estados de uma linha de análise.
const (
	LineCalculated    = "calculated"
	LineInformational = "informational"
	LineNoConclusion  = "no_conclusion"
)

// Motivos de "sem conclusão". Uma linha sem conclusão nunca carrega número.
const (
	ReasonRegimeUndefined   = "regime_undefined"
	ReasonNoRules           = "no_rules_registered"
	ReasonNoApplicableRules = "no_applicable_rules"
	ReasonRuleNotInForce    = "rule_not_in_force"
	ReasonRuleUnverified    = "rule_unverified"
	ReasonRuleDisputed      = "rule_disputed"
	ReasonNoData            = "no_data"
)

// RuleCitation identifica a versão de regra que sustenta (ou deixa de sustentar) uma linha.
type RuleCitation struct {
	ID                 uuid.UUID  `json:"rule_id"`
	RuleKey            string     `json:"rule_key"`
	Version            int        `json:"version"`
	Title              string     `json:"title"`
	LegalCitation      string     `json:"legal_citation"`
	TaxType            string     `json:"tax_type"`
	Scope              string     `json:"scope"`
	ScopeCode          *string    `json:"scope_code"`
	Source             string     `json:"source"`
	OfficialURL        string     `json:"official_url"`
	PublishedAt        string     `json:"published_at"`
	ValidFrom          string     `json:"valid_from"`
	ValidTo            *string    `json:"valid_to"`
	VerificationStatus string     `json:"verification_status"`
	VerifiedAt         *time.Time `json:"verified_at"`
}

// BaseInfo descreve a base apurada dos dados reais e como chegar aos registros que a compõem.
type BaseInfo struct {
	Key              string            `json:"key"`
	Label            string            `json:"label"`
	Criteria         string            `json:"criteria"`
	Amount           string            `json:"amount"`
	Currency         string            `json:"currency"`
	TransactionCount int               `json:"transaction_count"`
	Filters          map[string]string `json:"filters"`
}

// Line é uma linha do resultado: um trecho do período, uma regra e o que se pôde concluir.
type Line struct {
	SegmentStart string        `json:"segment_start"`
	SegmentEnd   string        `json:"segment_end"`
	Status       string        `json:"status"`
	Reason       *string       `json:"reason"`
	Message      string        `json:"message"`
	Regime       string        `json:"regime"`
	ProfileID    *uuid.UUID    `json:"profile_id"`
	Rule         *RuleCitation `json:"rule"`
	Base         *BaseInfo     `json:"base"`
	// Rate é o percentual da regra (2.49 = 2,49%).
	Rate             *string  `json:"rate"`
	IndicativeAmount *string  `json:"indicative_amount"`
	Currency         *string  `json:"currency"`
	Alerts           []string `json:"alerts"`
}

// Analysis é o instantâneo de uma análise tributária de apoio.
type Analysis struct {
	ID              uuid.UUID  `json:"id"`
	ClientID        uuid.UUID  `json:"client_id"`
	CompanyID       uuid.UUID  `json:"company_id"`
	CompanyName     string     `json:"company_name"`
	PeriodStart     string     `json:"period_start"`
	PeriodEnd       string     `json:"period_end"`
	Outcome         string     `json:"outcome"`
	EngineVersion   string     `json:"engine_version"`
	InputHash       string     `json:"input_hash"`
	Disclaimer      string     `json:"disclaimer"`
	Methodology     string     `json:"methodology"`
	Lines           []Line     `json:"lines"`
	Stale           bool       `json:"stale"`
	StaleAt         *time.Time `json:"stale_at"`
	StaleReason     *string    `json:"stale_reason"`
	RequestedBy     *uuid.UUID `json:"requested_by"`
	RequestedByName *string    `json:"requested_by_name"`
	CreatedAt       time.Time  `json:"created_at"`
}

const methodology = "Análise determinística. O período é dividido nos pontos em que muda o perfil tributário da empresa " +
	"ou a versão de alguma regra. Em cada trecho só se aplica regra cadastrada, verificada e cuja vigência contém o " +
	"trecho inteiro; a data do fato gerador considerada é a data de competência da transação. A base vem das " +
	"transações do núcleo financeiro, por moeda, sem conversão. O valor indicativo é base × alíquota ÷ 100, sem " +
	"arredondamento. Sem regime definido, sem regra vigente, com regra não verificada ou sem dados, a linha fica " +
	"sem conclusão e sem número."

type baseDefinition struct {
	label    string
	criteria string
	kinds    []string
	filters  map[string]string
}

var baseDefinitions = map[string]baseDefinition{
	"sales_gross": {
		label:    "Vendas e cobranças (valor bruto)",
		criteria: "Soma do valor bruto das transações de entrada dos tipos venda e cobrança, exceto canceladas e estornadas, pela data de competência.",
		kinds:    []string{"sale", "charge"},
		filters:  map[string]string{"direction": "inflow", "kind": "sale,charge"},
	},
	"inflow_gross": {
		label:    "Entradas (valor bruto)",
		criteria: "Soma do valor bruto de todas as transações de entrada, exceto canceladas e estornadas, pela data de competência.",
		filters:  map[string]string{"direction": "inflow"},
	},
}

type aggregate struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
	Count    int    `json:"count"`
}

func aggregateBase(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, base, from, to string) ([]aggregate, error) {
	def := baseDefinitions[base]
	query := `SELECT currency::text, sum(gross_amount)::text, count(*) FROM transactions
	           WHERE company_id = $1 AND deleted_at IS NULL AND direction = 'inflow'
	             AND status NOT IN ('canceled', 'refunded')
	             AND competence_date BETWEEN $2::date AND $3::date`
	args := []any{companyID, from, to}
	if len(def.kinds) > 0 {
		query += ` AND kind = ANY($4)`
		args = append(args, def.kinds)
	}
	rows, err := tx.Query(ctx, query+` GROUP BY currency ORDER BY currency`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aggregate{}
	for rows.Next() {
		var a aggregate
		if err := rows.Scan(&a.Currency, &a.Amount, &a.Count); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// money formata um decimal exato com no mínimo 6 casas; casas além da sexta são preservadas,
// porque arredondar é assunto da apresentação (BR-003).
func money(d decimal.Decimal) string {
	s := d.StringFixed(max(6, -d.Exponent()))
	if i := strings.IndexByte(s, '.'); i >= 0 {
		for len(s)-i-1 > 6 && s[len(s)-1] == '0' {
			s = s[:len(s)-1]
		}
	}
	return s
}

// indicative calcula base × alíquota ÷ 100 em decimal exato.
func indicative(base, rate decimal.Decimal) decimal.Decimal {
	return base.Mul(rate).Shift(-2)
}

func citation(r *Rule) *RuleCitation {
	return &RuleCitation{ID: r.ID, RuleKey: r.RuleKey, Version: r.Version, Title: r.Title, LegalCitation: r.LegalCitation,
		TaxType: r.TaxType, Scope: r.Scope, ScopeCode: r.ScopeCode, Source: r.Source, OfficialURL: r.OfficialURL,
		PublishedAt: r.PublishedAt, ValidFrom: r.ValidFrom, ValidTo: r.ValidTo,
		VerificationStatus: r.VerificationStatus, VerifiedAt: r.VerifiedAt}
}

// ruleMatches diz se a versão de regra alcança a empresa do perfil: abrangência e regime.
func ruleMatches(r *Rule, p *Profile) bool {
	switch r.Scope {
	case "state":
		if p.ICMSState == nil || r.ScopeCode == nil || *p.ICMSState != *r.ScopeCode {
			return false
		}
	case "municipal":
		if p.ISSMunicipality == nil || r.ScopeCode == nil || *p.ISSMunicipality != *r.ScopeCode {
			return false
		}
	}
	return len(r.AppliesToRegimes) == 0 || contains(r.AppliesToRegimes, p.Regime)
}

// segments divide [start, end] nos pontos em que algum perfil ou versão de regra começa ou termina.
func segments(start, end string, profiles []Profile, rules []Rule) [][2]string {
	cuts := map[string]bool{start: true}
	add := func(date string) {
		if date > start && date <= end {
			cuts[date] = true
		}
	}
	for _, p := range profiles {
		add(p.EffectiveFrom)
		if p.EffectiveTo != nil {
			add(dayAfter(*p.EffectiveTo))
		}
	}
	for _, r := range rules {
		add(r.ValidFrom)
		if r.ValidTo != nil {
			add(dayAfter(*r.ValidTo))
		}
	}
	dates := make([]string, 0, len(cuts))
	for date := range cuts {
		dates = append(dates, date)
	}
	sort.Strings(dates)
	out := make([][2]string, 0, len(dates))
	for i, from := range dates {
		to := end
		if i+1 < len(dates) {
			to = dayBefore(dates[i+1])
		}
		out = append(out, [2]string{from, to})
	}
	return out
}

func str(value string) *string { return &value }

// engineInput é tudo de que a análise depende; o resultado é função pura disto (BR-015).
type engineInput struct {
	company  *companyRef
	start    string
	end      string
	profiles []Profile // não substituídos
	rules    []Rule    // não substituídas, em ordem estável
	// base devolve os agregados reais de uma base em um trecho.
	base func(base, from, to string) ([]aggregate, error)
}

type usedAggregate struct {
	Base  string      `json:"base"`
	From  string      `json:"from"`
	To    string      `json:"to"`
	Items []aggregate `json:"items"`
}

func runEngine(in engineInput) (lines []Line, used []usedAggregate, cited map[uuid.UUID]*Rule, err error) {
	cited = map[uuid.UUID]*Rule{}
	byKey := map[string][]*Rule{}
	keys := []string{}
	for i := range in.rules {
		r := &in.rules[i]
		if _, ok := byKey[r.RuleKey]; !ok {
			keys = append(keys, r.RuleKey)
		}
		byKey[r.RuleKey] = append(byKey[r.RuleKey], r)
	}
	sort.Strings(keys)
	for _, versions := range byKey {
		sort.Slice(versions, func(a, b int) bool { return versions[a].ValidFrom < versions[b].ValidFrom })
	}

	for _, seg := range segments(in.start, in.end, in.profiles, in.rules) {
		from, to := seg[0], seg[1]
		line := func(status string, reason *string, message string) Line {
			return Line{SegmentStart: from, SegmentEnd: to, Status: status, Reason: reason, Message: message,
				Regime: RegimeUndefined, Alerts: []string{}}
		}
		var profile *Profile
		for i := range in.profiles {
			if covers(in.profiles[i].EffectiveFrom, in.profiles[i].EffectiveTo, from) {
				profile = &in.profiles[i]
				break
			}
		}
		if profile == nil || profile.Regime == RegimeUndefined {
			message := "Sem conclusão: não há perfil tributário em vigor neste trecho. O regime não é presumido."
			if profile != nil {
				message = "Sem conclusão: o perfil tributário em vigor neste trecho não define o regime. O regime não é presumido."
			}
			l := line(LineNoConclusion, str(ReasonRegimeUndefined), message)
			if profile != nil {
				l.ProfileID = &profile.ID
			}
			lines = append(lines, l)
			continue
		}
		withProfile := func(l Line) Line {
			l.Regime = profile.Regime
			l.ProfileID = &profile.ID
			return l
		}
		if len(keys) == 0 {
			lines = append(lines, withProfile(line(LineNoConclusion, str(ReasonNoRules),
				"Sem conclusão: a base de regras tributárias está vazia. Nenhuma regra é presumida; cadastre a norma a partir da fonte oficial.")))
			continue
		}
		applicable := 0
		for _, key := range keys {
			versions := byKey[key]
			var inForce *Rule
			for _, v := range versions {
				// Os trechos são cortados em toda mudança de vigência: se a regra vale no primeiro dia, vale no trecho inteiro.
				if covers(v.ValidFrom, v.ValidTo, from) {
					inForce = v
					break
				}
			}
			reference := inForce
			if reference == nil {
				// Sem versão em vigor, a mais próxima no tempo serve só para decidir se a regra diria respeito à empresa e para citá-la.
				reference = versions[len(versions)-1]
				for _, v := range versions {
					if v.ValidFrom > to {
						reference = v
						break
					}
				}
				for i := len(versions) - 1; i >= 0; i-- {
					if versions[i].ValidTo != nil && *versions[i].ValidTo < from {
						reference = versions[i]
						break
					}
				}
			}
			if !ruleMatches(reference, profile) {
				continue
			}
			applicable++
			cited[reference.ID] = reference
			base := func(l Line) Line {
				l = withProfile(l)
				l.Rule = citation(reference)
				return l
			}
			if inForce == nil {
				validity := "a partir de " + reference.ValidFrom
				if reference.ValidTo != nil {
					validity = "de " + reference.ValidFrom + " a " + *reference.ValidTo
				}
				l := base(line(LineNoConclusion, str(ReasonRuleNotInForce), fmt.Sprintf(
					"Sem conclusão: a regra %s não tem versão com vigência válida entre %s e %s (a versão %d vigora %s). Regra fora da vigência não é aplicada.",
					reference.RuleKey, from, to, reference.Version, validity)))
				if reference.Retroactive {
					l.Alerts = append(l.Alerts, "A norma registra retroatividade ("+deref(reference.RetroactiveBasis)+
						"), mas o Hermes não aplica regra fora da vigência cadastrada: avalie com o responsável técnico.")
				}
				lines = append(lines, l)
				continue
			}
			if inForce.VerificationStatus != "verified" {
				reason, what := ReasonRuleUnverified, "ainda não foi verificada contra a fonte oficial"
				if inForce.VerificationStatus == "disputed" {
					reason, what = ReasonRuleDisputed, "está contestada"
				}
				l := base(line(LineNoConclusion, str(reason), fmt.Sprintf(
					"Sem conclusão: a regra %s (versão %d) %s. Regra sem verificação não produz número.",
					inForce.RuleKey, inForce.Version, what)))
				l.Alerts = append(l.Alerts, "Verificação pendente: confira a regra na fonte oficial e registre a verificação.")
				lines = append(lines, l)
				continue
			}
			if inForce.CalculationBase == "none" || inForce.Rate == nil {
				lines = append(lines, base(line(LineInformational, nil,
					"Regra vigente e verificada, sem alíquota estruturada para cálculo: citada para consulta, sem valor apurado.")))
				continue
			}
			items, err := in.base(inForce.CalculationBase, from, to)
			if err != nil {
				return nil, nil, nil, err
			}
			used = append(used, usedAggregate{Base: inForce.CalculationBase, From: from, To: to, Items: items})
			def := baseDefinitions[inForce.CalculationBase]
			if len(items) == 0 {
				l := base(line(LineNoConclusion, str(ReasonNoData), fmt.Sprintf(
					"Sem conclusão: não há transações na base \"%s\" entre %s e %s. Ausência de dado não é valor zero.",
					def.label, from, to)))
				l.Rate = inForce.Rate
				lines = append(lines, l)
				continue
			}
			rate, err := decimal.NewFromString(*inForce.Rate)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("alíquota ilegível na regra %s: %w", inForce.RuleKey, err)
			}
			for _, item := range items {
				amount, err := decimal.NewFromString(item.Amount)
				if err != nil {
					return nil, nil, nil, fmt.Errorf("base ilegível: %w", err)
				}
				filters := map[string]string{"company_id": in.company.ID.String(), "competence_from": from,
					"competence_to": to, "currency": item.Currency}
				for k, v := range def.filters {
					filters[k] = v
				}
				l := base(line(LineCalculated, nil, "Valor indicativo de apoio: base apurada × alíquota da regra vigente e verificada."))
				l.Base = &BaseInfo{Key: inForce.CalculationBase, Label: def.label, Criteria: def.criteria,
					Amount: money(amount), Currency: item.Currency, TransactionCount: item.Count, Filters: filters}
				l.Rate = inForce.Rate
				l.IndicativeAmount = str(money(indicative(amount, rate)))
				l.Currency = str(item.Currency)
				lines = append(lines, l)
			}
		}
		if applicable == 0 {
			lines = append(lines, withProfile(line(LineNoConclusion, str(ReasonNoApplicableRules),
				"Sem conclusão: nenhuma regra cadastrada alcança esta empresa neste trecho (abrangência ou regime). Nenhuma regra é presumida.")))
		}
	}
	return lines, used, cited, nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func outcomeOf(lines []Line) string {
	withResult := 0
	for _, l := range lines {
		if l.Status != LineNoConclusion {
			withResult++
		}
	}
	switch {
	case withResult == 0:
		return "no_conclusion"
	case withResult == len(lines):
		return "concluded"
	}
	return "partial"
}

// AnalysisInput é o pedido de análise.
type AnalysisInput struct {
	CompanyID   uuid.UUID
	PeriodStart string
	PeriodEnd   string
}

const maxPeriodDays = 366 * 5

// RunAnalysis executa a análise para a empresa e o período e grava o instantâneo. É apoio à
// análise, não parecer: a ressalva acompanha o resultado. Reexecutar cria outra análise.
func (s *Service) RunAnalysis(ctx context.Context, scope db.Scope, in AnalysisInput, actor Actor) (*Analysis, error) {
	e := &ValidationError{}
	if in.CompanyID == uuid.Nil {
		e.add("company_id", "required", "company_id é obrigatório")
	}
	start, okStart := parseDate(in.PeriodStart)
	if !okStart {
		e.add("period_start", "invalid_date", "period_start deve estar em AAAA-MM-DD")
	}
	end, okEnd := parseDate(in.PeriodEnd)
	if !okEnd {
		e.add("period_end", "invalid_date", "period_end deve estar em AAAA-MM-DD")
	}
	if okStart && okEnd {
		switch {
		case end.Before(start):
			e.add("period_end", "before_start", "period_end não pode ser anterior a period_start")
		case end.Sub(start) > maxPeriodDays*24*time.Hour:
			e.add("period_end", "period_too_long", "O período máximo de uma análise é de cinco anos")
		}
	}
	if err := e.orNil(); err != nil {
		return nil, err
	}
	in.PeriodStart, in.PeriodEnd = start.Format(time.DateOnly), end.Format(time.DateOnly)

	var id uuid.UUID
	var analysis *Analysis
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		company, err := loadCompany(ctx, tx, in.CompanyID, false)
		if err != nil {
			return err
		}
		profiles, err := listProfilesTx(ctx, tx, in.CompanyID, true)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM tax_rules r WHERE r.replaced_at IS NULL ORDER BY r.rule_key, r.valid_from, r.id`)
		if err != nil {
			return err
		}
		rules, err := collectRules(rows)
		if err != nil {
			return err
		}
		cache := map[string][]aggregate{}
		lines, used, cited, err := runEngine(engineInput{company: company, start: in.PeriodStart, end: in.PeriodEnd,
			profiles: profiles, rules: rules,
			base: func(base, from, to string) ([]aggregate, error) {
				key := base + "|" + from + "|" + to
				if items, ok := cache[key]; ok {
					return items, nil
				}
				items, err := aggregateBase(ctx, tx, in.CompanyID, base, from, to)
				if err == nil {
					cache[key] = items
				}
				return items, err
			}})
		if err != nil {
			return err
		}
		hash, err := inputHash(company.ID, in.PeriodStart, in.PeriodEnd, profiles, rules, used)
		if err != nil {
			return err
		}
		result, err := json.Marshal(map[string]any{"methodology": methodology, "lines": lines})
		if err != nil {
			return err
		}
		outcome := outcomeOf(lines)
		id = uuid.New()
		if _, err := tx.Exec(ctx,
			`INSERT INTO tax_analyses (id, client_id, company_id, period_start, period_end, outcome, engine_version,
			        input_hash, disclaimer, result, requested_by)
			 VALUES ($1, $2, $3, $4::date, $5::date, $6, $7, $8, $9, $10::jsonb, $11)`,
			id, company.ClientID, company.ID, in.PeriodStart, in.PeriodEnd, outcome, EngineVersion, hash,
			Disclaimer, string(result), actor.UserID); err != nil {
			return err
		}
		ruleIDs := make([]uuid.UUID, 0, len(cited))
		for ruleID := range cited {
			ruleIDs = append(ruleIDs, ruleID)
		}
		sort.Slice(ruleIDs, func(a, b int) bool { return ruleIDs[a].String() < ruleIDs[b].String() })
		for _, ruleID := range ruleIDs {
			rule := cited[ruleID]
			if _, err := tx.Exec(ctx,
				`INSERT INTO tax_analysis_rules (analysis_id, client_id, tax_rule_id, rule_key, rule_version)
				 VALUES ($1, $2, $3, $4, $5)`, id, company.ClientID, rule.ID, rule.RuleKey, rule.Version); err != nil {
				return err
			}
		}
		if err := ops.LogTx(ctx, tx, actor.entry(&company.ClientID, "tax.analysis_run", "tax_analysis", id.String(), nil,
			map[string]any{"company_id": company.ID, "period_start": in.PeriodStart, "period_end": in.PeriodEnd,
				"outcome": outcome, "engine_version": EngineVersion, "input_hash": hash, "lines": len(lines),
				"rules_cited": len(ruleIDs)})); err != nil {
			return err
		}
		analysis, err = getAnalysisTx(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return analysis, nil
}

// inputHash resume tudo de que o resultado depende: mesma entrada e mesma versão do motor
// produzem o mesmo hash e o mesmo resultado.
func inputHash(companyID uuid.UUID, start, end string, profiles []Profile, rules []Rule, used []usedAggregate) (string, error) {
	type profileKey struct {
		ID     uuid.UUID `json:"id"`
		Regime string    `json:"regime"`
		From   string    `json:"from"`
		To     *string   `json:"to"`
		State  *string   `json:"state"`
		City   *string   `json:"city"`
	}
	type ruleKey struct {
		ID     uuid.UUID `json:"id"`
		From   string    `json:"from"`
		To     *string   `json:"to"`
		Status string    `json:"status"`
	}
	ps := make([]profileKey, 0, len(profiles))
	for _, p := range profiles {
		if p.EffectiveFrom <= end && (p.EffectiveTo == nil || *p.EffectiveTo >= start) {
			ps = append(ps, profileKey{p.ID, p.Regime, p.EffectiveFrom, p.EffectiveTo, p.ICMSState, p.ISSMunicipality})
		}
	}
	sort.Slice(ps, func(a, b int) bool { return ps[a].From < ps[b].From })
	rs := make([]ruleKey, 0, len(rules))
	for _, r := range rules {
		rs = append(rs, ruleKey{r.ID, r.ValidFrom, r.ValidTo, r.VerificationStatus})
	}
	sort.Slice(rs, func(a, b int) bool { return rs[a].ID.String() < rs[b].ID.String() })
	raw, err := json.Marshal(map[string]any{"engine": EngineVersion, "company": companyID, "start": start, "end": end,
		"profiles": ps, "rules": rs, "aggregates": used})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

const analysisColumns = `a.id, a.client_id, a.company_id, c.legal_name, a.period_start::text, a.period_end::text, a.outcome,
	a.engine_version, a.input_hash::text, a.disclaimer, a.result::text, a.stale, a.stale_at, a.stale_reason, a.requested_by,
	(SELECT u.full_name FROM users u WHERE u.id = a.requested_by), a.created_at`

func scanAnalysis(row pgx.Row) (Analysis, error) {
	var a Analysis
	var result string
	err := row.Scan(&a.ID, &a.ClientID, &a.CompanyID, &a.CompanyName, &a.PeriodStart, &a.PeriodEnd, &a.Outcome,
		&a.EngineVersion, &a.InputHash, &a.Disclaimer, &result, &a.Stale, &a.StaleAt, &a.StaleReason, &a.RequestedBy,
		&a.RequestedByName, &a.CreatedAt)
	if err != nil {
		return a, err
	}
	var body struct {
		Methodology string `json:"methodology"`
		Lines       []Line `json:"lines"`
	}
	if err := json.Unmarshal([]byte(result), &body); err != nil {
		return a, fmt.Errorf("resultado de análise ilegível: %w", err)
	}
	a.Methodology, a.Lines = body.Methodology, body.Lines
	if a.Lines == nil {
		a.Lines = []Line{}
	}
	for i := range a.Lines {
		if a.Lines[i].Alerts == nil {
			a.Lines[i].Alerts = []string{}
		}
	}
	return a, nil
}

func getAnalysisTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Analysis, error) {
	a, err := scanAnalysis(tx.QueryRow(ctx,
		`SELECT `+analysisColumns+` FROM tax_analyses a JOIN companies c ON c.id = a.company_id WHERE a.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Service) GetAnalysis(ctx context.Context, scope db.Scope, id uuid.UUID) (*Analysis, error) {
	var out *Analysis
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = getAnalysisTx(ctx, tx, id)
		return err
	})
	return out, err
}

type AnalysisFilter struct {
	CompanyID *uuid.UUID
	ClientID  *uuid.UUID
	Stale     *bool
	Page      PageRequest
}

func (s *Service) ListAnalyses(ctx context.Context, scope db.Scope, f AnalysisFilter) ([]Analysis, string, error) {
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
	if f.CompanyID != nil {
		conds = append(conds, "a.company_id = "+arg(*f.CompanyID))
	}
	if f.ClientID != nil {
		conds = append(conds, "a.client_id = "+arg(*f.ClientID))
	}
	if f.Stale != nil {
		conds = append(conds, "a.stale = "+arg(*f.Stale))
	}
	if cur != nil {
		conds = append(conds, "(a.created_at, a.id) < ("+arg(cur.At)+", "+arg(cur.ID)+")")
	}
	limit := f.Page.limit()
	out := []Analysis{}
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+analysisColumns+` FROM tax_analyses a JOIN companies c ON c.id = a.company_id WHERE `+
			strings.Join(conds, " AND ")+` ORDER BY a.created_at DESC, a.id DESC LIMIT `+arg(limit+1), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAnalysis(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = encodeCursor(out[limit-1].CreatedAt, out[limit-1].ID)
	}
	return out, next, nil
}
