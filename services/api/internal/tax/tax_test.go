package tax

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// Critério de aceite: regra sem vigência válida para a data analisada não produz conclusão.
// Bordas: véspera do primeiro dia, primeiro dia, último dia e dia seguinte ao último.
func TestRuleOutsideValidityProducesNoConclusion(t *testing.T) {
	e := newEnv(t)
	e.profile(e.fx, "lucro_presumido", "2020-01-01")
	rule := e.rule(e.ruleInput("vigencia", "2026-03-01", ptr("2026-03-31"), "2.49"), true)
	for _, day := range []string{"2026-02-28", "2026-03-01", "2026-03-31", "2026-04-01"} {
		e.sale("100.00", day)
	}

	cases := []struct {
		day      string
		inForce  bool
		expected string
	}{
		{"2026-02-28", false, ""},
		{"2026-03-01", true, "2.490000"},
		{"2026-03-31", true, "2.490000"},
		{"2026-04-01", false, ""},
	}
	for _, c := range cases {
		lines := e.linesOf(e.analyze(c.day, c.day), rule.RuleKey)
		if len(lines) != 1 {
			t.Fatalf("%s: esperava 1 linha da regra, vieram %d", c.day, len(lines))
		}
		l := lines[0]
		if !c.inForce {
			assertNoNumber(t, l)
			if *l.Reason != ReasonRuleNotInForce {
				t.Fatalf("%s: motivo %q, esperava %q", c.day, *l.Reason, ReasonRuleNotInForce)
			}
			continue
		}
		if l.Status != LineCalculated || l.IndicativeAmount == nil || *l.IndicativeAmount != c.expected {
			t.Fatalf("%s: esperava valor indicativo %s, veio %+v", c.day, c.expected, l)
		}
		if l.Rule.ID != rule.ID || l.Rule.Version != 1 || l.Rule.OfficialURL == "" || l.Rule.ValidFrom != "2026-03-01" ||
			l.Rule.VerificationStatus != "verified" || l.Rule.VerifiedAt == nil {
			t.Fatalf("%s: linha sem a citação completa da regra: %+v", c.day, l.Rule)
		}
		if l.Base == nil || l.Base.Amount != "100.000000" || l.Base.TransactionCount != 1 || l.Base.Filters["competence_from"] != c.day {
			t.Fatalf("%s: base não rastreável: %+v", c.day, l.Base)
		}
	}

	// Período que atravessa a vigência: três trechos, só o do meio com número.
	whole := e.analyze("2026-02-28", "2026-04-01")
	lines := e.linesOf(whole, rule.RuleKey)
	if len(lines) != 3 {
		t.Fatalf("esperava 3 trechos, vieram %d: %+v", len(lines), lines)
	}
	assertNoNumber(t, lines[0])
	assertNoNumber(t, lines[2])
	mid := lines[1]
	if mid.SegmentStart != "2026-03-01" || mid.SegmentEnd != "2026-03-31" || mid.Status != LineCalculated ||
		mid.Base.Amount != "200.000000" || *mid.IndicativeAmount != "4.980000" {
		t.Fatalf("trecho vigente incorreto: %+v", mid)
	}
	if whole.Outcome != "partial" {
		t.Fatalf("outcome %q, esperava partial", whole.Outcome)
	}

	// Mesma entrada, mesma versão do motor: mesmo hash e mesmo resultado (BR-015).
	again := e.analyze("2026-02-28", "2026-04-01")
	if again.InputHash != whole.InputHash || again.EngineVersion != EngineVersion || len(again.Lines) != len(whole.Lines) {
		t.Fatalf("análise não reproduzível: %s vs %s", again.InputHash, whole.InputHash)
	}
}

// BR-083: regra não verificada ou contestada gera alerta, nunca número. Sem dado, nunca zero.
func TestUnverifiedRuleProducesNoNumber(t *testing.T) {
	e := newEnv(t)
	e.profile(e.fx, "lucro_real", "2020-01-01")
	rule := e.rule(e.ruleInput("pendente", "2026-01-01", nil, "0.38"), false)
	e.sale("1000.00", "2026-05-10")

	l := e.linesOf(e.analyze("2026-05-01", "2026-05-31"), rule.RuleKey)[0]
	assertNoNumber(t, l)
	if *l.Reason != ReasonRuleUnverified || len(l.Alerts) == 0 {
		t.Fatalf("esperava alerta de verificação pendente: %+v", l)
	}

	if _, err := e.service.VerifyRule(e.ctx, rule.ID, "disputed", "", e.actor); !isValidation(err, "note") {
		t.Fatalf("contestar sem motivo deveria falhar na validação: %v", err)
	}
	if _, err := e.service.VerifyRule(e.ctx, rule.ID, "disputed", "Fonte divergente", e.actor); err != nil {
		t.Fatal(err)
	}
	l = e.linesOf(e.analyze("2026-05-01", "2026-05-31"), rule.RuleKey)[0]
	assertNoNumber(t, l)
	if *l.Reason != ReasonRuleDisputed {
		t.Fatalf("motivo %q, esperava %q", *l.Reason, ReasonRuleDisputed)
	}

	if _, err := e.service.VerifyRule(e.ctx, rule.ID, "verified", "", e.actor); err != nil {
		t.Fatal(err)
	}
	l = e.linesOf(e.analyze("2026-05-01", "2026-05-31"), rule.RuleKey)[0]
	if l.Status != LineCalculated || *l.IndicativeAmount != "3.800000" {
		t.Fatalf("regra verificada deveria calcular 3.800000: %+v", l)
	}
	// Mês sem transações: sem conclusão por falta de dado, não zero.
	l = e.linesOf(e.analyze("2026-06-01", "2026-06-30"), rule.RuleKey)[0]
	assertNoNumber(t, l)
	if *l.Reason != ReasonNoData {
		t.Fatalf("motivo %q, esperava %q", *l.Reason, ReasonNoData)
	}

	// Regra sem alíquota estruturada: citada, sem número.
	info := e.rule(e.ruleInput("informativa", "2026-01-01", nil, ""), true)
	l = e.linesOf(e.analyze("2026-05-01", "2026-05-31"), info.RuleKey)[0]
	if l.Status != LineInformational || l.IndicativeAmount != nil || l.Base != nil {
		t.Fatalf("regra informativa não deveria ter número: %+v", l)
	}

	// Transação cancelada e de outro tipo ficam fora da base de vendas; moedas não se somam.
	e.transaction(e.fx, "500.00", "2026-05-11", "sale", "BRL", "canceled")
	e.transaction(e.fx, "700.00", "2026-05-12", "transfer", "BRL", "settled")
	e.transaction(e.fx, "50.00", "2026-05-13", "sale", "USD", "settled")
	lines := e.linesOf(e.analyze("2026-05-01", "2026-05-31"), rule.RuleKey)
	if len(lines) != 2 || lines[0].Base.Currency != "BRL" || lines[0].Base.Amount != "1000.000000" ||
		lines[1].Base.Currency != "USD" || *lines[1].IndicativeAmount != "0.190000" {
		t.Fatalf("base por moeda incorreta: %+v", lines)
	}
}

// Critério de aceite: nenhum regime tributário presumido.
func TestRegimeIsNeverPresumed(t *testing.T) {
	e := newEnv(t)
	rule := e.rule(e.ruleInput("regime", "2020-01-01", nil, "2.49"), true)
	e.sale("100.00", "2026-05-10")

	// O cadastro da empresa até pode dizer um regime (Fase 4); sem perfil com vigência, a análise não o adota.
	if _, err := e.admin.Exec(e.ctx, `UPDATE companies SET tax_regime = 'lucro_real' WHERE id = $1`, e.fx.CompanyID); err != nil {
		t.Fatal(err)
	}
	current, err := e.service.CurrentProfile(e.ctx, e.fx.Scope(), e.fx.CompanyID, "")
	if err != nil {
		t.Fatal(err)
	}
	if current.Profile != nil || current.Regime != RegimeUndefined || current.Reason == nil || current.On != testToday {
		t.Fatalf("sem perfil o regime deve ser undefined com motivo: %+v", current)
	}
	analysis := e.analyze("2026-05-01", "2026-05-31")
	if analysis.Outcome != "no_conclusion" || len(analysis.Lines) != 1 {
		t.Fatalf("sem perfil a análise não conclui: %+v", analysis)
	}
	assertNoNumber(t, analysis.Lines[0])
	if *analysis.Lines[0].Reason != ReasonRegimeUndefined || len(e.linesOf(analysis, rule.RuleKey)) != 0 {
		t.Fatalf("esperava só a linha regime_undefined: %+v", analysis.Lines)
	}

	// Definir regime exige motivo, declarante e documento de origem.
	_, err = e.service.SaveProfile(e.ctx, e.fx.Scope(), ProfileInput{Mode: "create", CompanyID: e.fx.CompanyID,
		Regime: "simples_nacional", EffectiveFrom: "2026-01-01"}, e.actor)
	for _, field := range []string{"reason", "declared_by_name", "source_document_id"} {
		if !isValidation(err, field) {
			t.Fatalf("faltou recusar ausência de %s: %v", field, err)
		}
	}
	// A restrição vale também no banco, para qualquer caminho de escrita.
	err = e.app.InScope(e.ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_profiles (client_id, company_id, version, regime, effective_from, reason)
			VALUES ($1, $2, 99, 'lucro_real', DATE '2026-01-01', 'sem documento')`, e.fx.ClientID, e.fx.CompanyID)
		return err
	})
	if code, constraint := pgCode(err); code != "23514" || constraint != "tax_profiles_declared_check" {
		t.Fatalf("o banco deveria recusar regime sem documento e declarante: %v", err)
	}

	// Perfil sem regime (só inscrições) é aceito e continua "não definido".
	state := "sp"
	profile, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), ProfileInput{Mode: "create", CompanyID: e.fx.CompanyID,
		EffectiveFrom: "2026-01-01", ICMSState: &state, MainCNAE: ptr("6201-5/01"), Reason: "Cadastro das inscrições"}, e.actor)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Regime != RegimeUndefined || *profile.ICMSState != "SP" || *profile.MainCNAE != "6201501" {
		t.Fatalf("perfil sem regime gravado errado: %+v", profile)
	}
	analysis = e.analyze("2026-05-01", "2026-05-31")
	if analysis.Outcome != "no_conclusion" || *analysis.Lines[0].Reason != ReasonRegimeUndefined {
		t.Fatalf("perfil sem regime não pode concluir: %+v", analysis.Lines)
	}
	// O cadastro volta a undefined: o regime lá não tinha lastro em perfil.
	var regime string
	if err := e.admin.QueryRow(e.ctx, `SELECT tax_regime FROM companies WHERE id = $1`, e.fx.CompanyID).Scan(&regime); err != nil {
		t.Fatal(err)
	}
	if regime != RegimeUndefined {
		t.Fatalf("companies.tax_regime deveria refletir o perfil (undefined), está %q", regime)
	}
	// Período anterior ao perfil: sem cobertura, sem conclusão.
	analysis = e.analyze("2025-12-01", "2026-01-31")
	if len(analysis.Lines) < 2 || analysis.Lines[0].ProfileID != nil || *analysis.Lines[0].Reason != ReasonRegimeUndefined {
		t.Fatalf("trecho sem perfil deveria ficar sem conclusão: %+v", analysis.Lines)
	}
}

// Histórico com vigência, sobreposição recusada e integração com companies.tax_regime.
func TestProfileVersioningAndCompanySync(t *testing.T) {
	e := newEnv(t)
	first := e.profile(e.fx, "simples_nacional", "2024-01-01")
	if first.Version != 1 || !first.InForce || first.SourceDocumentTitle == nil {
		t.Fatalf("primeiro perfil: %+v", first)
	}
	regimeOf := func() string {
		var regime string
		if err := e.admin.QueryRow(e.ctx, `SELECT tax_regime FROM companies WHERE id = $1`, e.fx.CompanyID).Scan(&regime); err != nil {
			t.Fatal(err)
		}
		return regime
	}
	if regimeOf() != "simples_nacional" {
		t.Fatalf("cadastro da empresa não refletiu o perfil: %q", regimeOf())
	}
	var logs int
	if err := e.admin.QueryRow(e.ctx,
		`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = 'companies.tax_regime_changed'
		    AND after->>'tax_regime' = 'simples_nacional' AND after->>'reason' <> ''`, e.fx.ClientID).Scan(&logs); err != nil {
		t.Fatal(err)
	}
	if logs != 1 {
		t.Fatalf("esperava 1 registro companies.tax_regime_changed com motivo, há %d", logs)
	}

	doc := e.document(e.fx)
	name := "João Contador"
	next := ProfileInput{CompanyID: e.fx.CompanyID, Regime: "lucro_presumido", DeclaredByName: &name,
		Reason: "Opção pelo lucro presumido", SourceDocumentID: &doc}

	// Segundo "create" é recusado; sobreposição direta também.
	next.Mode, next.EffectiveFrom = "create", "2025-01-01"
	if _, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor); !errors.Is(err, ErrProfileExists) {
		t.Fatalf("esperava ErrProfileExists: %v", err)
	}
	err := e.app.InScope(e.ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_profiles (client_id, company_id, version, effective_from, reason)
			VALUES ($1, $2, 50, DATE '2025-06-01', 'sobreposta')`, e.fx.ClientID, e.fx.CompanyID)
		return err
	})
	if !errors.Is(translateWrite(err), ErrOverlap) {
		t.Fatalf("o banco deveria recusar vigência sobreposta: %v", err)
	}

	// Sucessão: a anterior é encerrada na véspera, sem ser apagada.
	next.Mode, next.EffectiveFrom = "supersede", "2026-07-01"
	second, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor)
	if err != nil {
		t.Fatal(err)
	}
	history, err := e.service.ListProfiles(e.ctx, e.fx.Scope(), e.fx.CompanyID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].ID != second.ID || history[1].EffectiveTo == nil || *history[1].EffectiveTo != "2026-06-30" ||
		history[1].InForce || !history[0].InForce {
		t.Fatalf("histórico após sucessão: %+v", history)
	}
	if regimeOf() != "lucro_presumido" {
		t.Fatalf("cadastro deveria refletir o novo regime: %q", regimeOf())
	}
	// Bordas da vigência do perfil: último dia do antigo e primeiro do novo.
	for date, want := range map[string]string{"2026-06-30": "simples_nacional", "2026-07-01": "lucro_presumido", "2023-12-31": RegimeUndefined} {
		current, err := e.service.CurrentProfile(e.ctx, e.fx.Scope(), e.fx.CompanyID, date)
		if err != nil || current.Regime != want {
			t.Fatalf("regime em %s: %+v (%v), esperava %s", date, current, err, want)
		}
	}
	// Sucessão com início não posterior ao da anterior é recusada.
	next.EffectiveFrom = "2026-07-01"
	if _, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor); !isValidation(err, "effective_from") {
		t.Fatalf("esperava recusa de sucessão sem avanço de vigência: %v", err)
	}

	// Correção que reabriria a vigência da primeira versão sobre a segunda: recusada, nada muda.
	next.Mode, next.TargetID, next.EffectiveFrom, next.EffectiveTo = "correct", &first.ID, "2024-01-01", nil
	if _, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor); !errors.Is(err, ErrOverlap) {
		t.Fatalf("esperava ErrOverlap na correção sobreposta: %v", err)
	}
	// Correção válida: a versão alvo fica marcada como substituída e permanece no histórico.
	next.Regime, next.EffectiveTo = "lucro_real", ptr("2026-06-30")
	fixed, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor)
	if err != nil {
		t.Fatal(err)
	}
	history, _ = e.service.ListProfiles(e.ctx, e.fx.Scope(), e.fx.CompanyID)
	if len(history) != 3 {
		t.Fatalf("a correção não pode apagar versões: %d", len(history))
	}
	for _, p := range history {
		if p.ID == first.ID && (p.ReplacedAt == nil || p.ReplacedByID == nil || *p.ReplacedByID != fixed.ID) {
			t.Fatalf("versão corrigida sem marcação de substituição: %+v", p)
		}
	}
	if _, err := e.service.SaveProfile(e.ctx, e.fx.Scope(), next, e.actor); !errors.Is(err, ErrReplaced) {
		t.Fatalf("corrigir versão já substituída deveria falhar: %v", err)
	}
	current, _ := e.service.CurrentProfile(e.ctx, e.fx.Scope(), e.fx.CompanyID, "2025-03-01")
	if current.Regime != "lucro_real" {
		t.Fatalf("a consulta por data deve usar a versão corrigida: %+v", current)
	}
}

// Alteração legislativa: nova versão e correção marcam as análises que usaram a regra,
// registram tax_updates e notificam.
func TestRuleChangeMarksAnalysesAndNotifies(t *testing.T) {
	e := newEnv(t)
	e.profile(e.fx, "lucro_presumido", "2020-01-01")
	in := e.ruleInput("alterada", "2026-01-01", nil, "2.00")
	rule := e.rule(in, true)
	e.sale("100.00", "2026-02-10")
	e.sale("100.00", "2026-08-10")

	early := e.analyze("2026-02-01", "2026-02-28") // termina antes da nova vigência
	late := e.analyze("2026-02-01", "2026-08-31")  // alcança a nova vigência

	// Identificador repetido e vigência sobreposta são recusados.
	if _, err := e.service.CreateRule(e.ctx, in, e.actor); !errors.Is(err, ErrRuleKeyTaken) {
		t.Fatalf("esperava ErrRuleKeyTaken: %v", err)
	}
	err := e.app.InScope(e.ctx, e.fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_rules (rule_key, version, title, legal_citation, summary, scope, tax_type,
			source, official_url, published_at, valid_from) VALUES ($1, 77, 'x', 'x', 'x', 'federal', 'other', 'planalto',
			'https://example.invalid/x', DATE '2026-01-01', DATE '2026-06-01')`, rule.RuleKey)
		return err
	})
	if !errors.Is(translateWrite(err), ErrOverlap) {
		t.Fatalf("o banco deveria recusar regra com vigência sobreposta: %v", err)
	}

	next := in
	next.Mode, next.ValidFrom, next.Rate = "supersede", "2026-07-01", ptr("3.00")
	if _, err := e.service.AddRuleVersion(e.ctx, rule.ID, next, e.actor); !isValidation(err, "change_reason") {
		t.Fatalf("nova versão sem motivo deveria falhar: %v", err)
	}
	next.ChangeReason = "Alíquota alterada pela norma de teste nº 2"
	v2, err := e.service.AddRuleVersion(e.ctx, rule.ID, next, e.actor)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.VerificationStatus != "unverified" || v2.PreviousRuleID == nil || *v2.PreviousRuleID != rule.ID ||
		v2.ChangeKind != "superseded" {
		t.Fatalf("nova versão: %+v", v2)
	}
	detail, err := e.service.GetRule(e.ctx, e.fx.Scope(), rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ValidTo == nil || *detail.ValidTo != "2026-06-30" || detail.Rate == nil || *detail.Rate != "2.00000000" ||
		len(detail.Versions) != 2 || detail.ReplacedAt != nil {
		t.Fatalf("a versão anterior deve ser encerrada na véspera e preservada: %+v", detail.Rule)
	}

	reload := func(id uuid.UUID) *Analysis {
		a, err := e.service.GetAnalysis(e.ctx, e.fx.Scope(), id)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := reload(early.ID); a.Stale {
		t.Fatal("análise de período anterior à nova vigência não deveria ser marcada")
	}
	if a := reload(late.ID); !a.Stale || a.StaleReason == nil || a.StaleAt == nil {
		t.Fatalf("análise que alcança a nova vigência deveria estar desatualizada: %+v", a)
	}

	updates, _, err := e.service.ListUpdates(e.ctx, e.fx.Unrestricted(), UpdateFilter{RuleID: &rule.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].ChangeType != "superseded" || updates[0].TaxRuleID != v2.ID ||
		len(updates[0].AffectedCompanies) != 1 || updates[0].AffectedCompanies[0].ID != e.fx.CompanyID ||
		updates[0].AffectedAnalysisCount == nil || *updates[0].AffectedAnalysisCount != 1 || updates[0].NotificationSentAt == nil {
		t.Fatalf("tax_updates da sucessão: %+v", updates)
	}
	var global, perClient int
	if err := e.admin.QueryRow(e.ctx,
		`SELECT count(*) FILTER (WHERE client_id IS NULL), count(*) FILTER (WHERE client_id = $2)
		   FROM notifications WHERE kind = 'tax.rule_changed' AND entity_id = $1`, v2.ID.String(), e.fx.ClientID).
		Scan(&global, &perClient); err != nil {
		t.Fatal(err)
	}
	if global != 1 || perClient != 1 {
		t.Fatalf("notificações: %d global e %d do cliente, esperava 1 e 1", global, perClient)
	}

	// Refeita, a análise separa os trechos: versão 1 calcula; versão 2, não verificada, não produz número.
	lines := e.linesOf(e.analyze("2026-02-01", "2026-08-31"), rule.RuleKey)
	if len(lines) != 2 || lines[0].Rule.Version != 1 || *lines[0].IndicativeAmount != "2.000000" || lines[0].SegmentEnd != "2026-06-30" {
		t.Fatalf("trechos após a sucessão: %+v", lines)
	}
	assertNoNumber(t, lines[1])
	if lines[1].Rule.Version != 2 || *lines[1].Reason != ReasonRuleUnverified {
		t.Fatalf("a nova versão não verificada não pode calcular: %+v", lines[1])
	}

	// Sucessão só sobre a versão mais recente.
	next.ValidFrom = "2026-09-01"
	if _, err := e.service.AddRuleVersion(e.ctx, rule.ID, next, e.actor); !errors.Is(err, ErrNotLatest) {
		t.Fatalf("esperava ErrNotLatest: %v", err)
	}

	// Correção da versão 1: toda análise que a usou é marcada, inclusive a de período antigo.
	fix := in
	fix.Mode, fix.ValidTo, fix.Rate, fix.ChangeReason = "correct", ptr("2026-06-30"), ptr("2.5"), "Alíquota digitada errada"
	overlap := fix
	overlap.ValidTo = nil
	if _, err := e.service.AddRuleVersion(e.ctx, rule.ID, overlap, e.actor); !errors.Is(err, ErrOverlap) {
		t.Fatalf("correção que se sobrepõe à versão 2 deveria falhar: %v", err)
	}
	v3, err := e.service.AddRuleVersion(e.ctx, rule.ID, fix, e.actor)
	if err != nil {
		t.Fatal(err)
	}
	if a := reload(early.ID); !a.Stale {
		t.Fatal("correção deveria marcar a análise que usou a versão corrigida")
	}
	detail, _ = e.service.GetRule(e.ctx, e.fx.Scope(), rule.ID)
	if detail.ReplacedAt == nil || detail.ReplacedByID == nil || *detail.ReplacedByID != v3.ID ||
		detail.VerificationStatus != "superseded" || *detail.Rate != "2.00000000" || len(detail.Versions) != 3 {
		t.Fatalf("a versão corrigida deve ficar preservada e marcada: %+v", detail.Rule)
	}
	if _, err := e.service.VerifyRule(e.ctx, rule.ID, "verified", "", e.actor); !errors.Is(err, ErrReplaced) {
		t.Fatalf("versão substituída não pode ser verificada: %v", err)
	}
	history, err := e.service.RuleHistory(e.ctx, e.fx.Scope(), v3.ID)
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]int{}
	for _, h := range history {
		types[h.ChangeType]++
	}
	if types["created"] != 1 || types["superseded"] != 1 || types["corrected"] != 1 || types["validity_closed"] != 1 || types["verification_changed"] != 1 {
		t.Fatalf("histórico de alterações incompleto: %v", types)
	}

	// Mudança de verificação de regra já usada também vira alteração e marca as análises.
	fresh := e.analyze("2026-02-01", "2026-02-28") // v3 não verificada: citada, sem número
	if _, err := e.service.VerifyRule(e.ctx, v3.ID, "verified", "", e.actor); err != nil {
		t.Fatal(err)
	}
	if a := reload(fresh.ID); !a.Stale {
		t.Fatal("mudança de verificação deveria marcar a análise que citou a regra")
	}
	updates, _, _ = e.service.ListUpdates(e.ctx, e.fx.Unrestricted(), UpdateFilter{RuleID: &rule.ID})
	if len(updates) != 3 {
		t.Fatalf("esperava 3 alterações (sucessão, correção, verificação), há %d", len(updates))
	}

	// Avaliação de impacto: obrigatória, com autor, e única.
	if _, err := e.service.AssessUpdate(e.ctx, e.fx.Scope(), updates[0].ID, " ", e.actor); !isValidation(err, "impact_assessment") {
		t.Fatalf("avaliação vazia deveria falhar: %v", err)
	}
	assessed, err := e.service.AssessUpdate(e.ctx, e.fx.Scope(), updates[0].ID, "Sem impacto material.", e.actor)
	if err != nil || assessed.ReviewedAt == nil || assessed.ReviewedBy == nil || *assessed.ReviewedBy != e.fx.UserID {
		t.Fatalf("avaliação: %+v (%v)", assessed, err)
	}
	if _, err := e.service.AssessUpdate(e.ctx, e.fx.Scope(), updates[0].ID, "Outra", e.actor); !errors.Is(err, ErrAlreadyAssessed) {
		t.Fatalf("esperava ErrAlreadyAssessed: %v", err)
	}
}

func TestDetectExpiredIsIdempotent(t *testing.T) {
	e := newEnv(t)
	expired := e.rule(e.ruleInput("expirada", "2026-01-01", ptr("2026-12-21"), ""), true)
	lastDay := e.rule(e.ruleInput("ultimo-dia", "2026-01-01", ptr(testToday), ""), true)
	// Regra encerrada com sucessora em vigor não é expiração.
	old := e.rule(e.ruleInput("sucedida", "2025-01-01", nil, ""), true)
	next := e.ruleInput("sucedida", "2026-06-01", nil, "")
	next.Mode, next.ChangeReason = "supersede", "Nova norma de teste"
	if _, err := e.service.AddRuleVersion(e.ctx, old.ID, next, e.actor); err != nil {
		t.Fatal(err)
	}

	if _, err := e.service.DetectExpired(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.service.DetectExpired(e.ctx); err != nil {
		t.Fatal(err)
	}
	count := func(id uuid.UUID) (updates, notifications int) {
		if err := e.admin.QueryRow(e.ctx,
			`SELECT (SELECT count(*) FROM tax_updates WHERE tax_rule_id = $1 AND change_type = 'expired'),
			        (SELECT count(*) FROM notifications WHERE kind = 'tax.rule_changed' AND entity_id = $1::text)`, id).
			Scan(&updates, &notifications); err != nil {
			t.Fatal(err)
		}
		return
	}
	if u, n := count(expired.ID); u != 1 || n != 1 {
		t.Fatalf("regra expirada: %d alteração(ões) e %d notificação(ões), esperava 1 e 1", u, n)
	}
	// No último dia de vigência a regra ainda vale: não expirou.
	if u, _ := count(lastDay.ID); u != 0 {
		t.Fatal("regra no último dia de vigência foi tratada como expirada")
	}
	if u, _ := count(old.ID); u != 0 {
		t.Fatal("regra com versão sucessora foi tratada como expirada")
	}
}

// Precisão decimal: percentuais sobre valores de borda, sem float e sem arredondar no caminho.
func TestDecimalPrecision(t *testing.T) {
	cases := []struct{ base, rate, want string }{
		{"0.01", "2.49", "0.000249"},
		{"0.005", "2.49", "0.0001245"},
		{"999999999999.999999", "2.49", "24899999999.9999999751"},
		{"0.01", "0.38", "0.000038"},
		{"0.005", "0.38", "0.000019"},
		{"999999999999.999999", "0.38", "3799999999.9999999962"},
		{"100", "2.49", "2.490000"},
		{"0.000001", "0.00000001", "0.0000000000000001"},
		{"0.1", "30", "0.030000"},
	}
	for _, c := range cases {
		got := money(indicative(decimal.RequireFromString(c.base), decimal.RequireFromString(c.rate)))
		if got != c.want {
			t.Errorf("%s × %s%% = %s, esperava %s", c.base, c.rate, got, c.want)
		}
	}

	// Ponta a ponta no PostgreSQL: a soma dos valores de borda é exata e as duas alíquotas também.
	e := newEnv(t)
	e.profile(e.fx, "lucro_real", "2020-01-01")
	a := e.rule(e.ruleInput("p249", "2026-01-01", nil, "2.49"), true)
	b := e.rule(e.ruleInput("p038", "2026-01-01", nil, "0.38"), true)
	for _, amount := range []string{"0.01", "0.005", "999999999999.999999"} {
		e.sale(amount, "2026-05-10")
	}
	analysis := e.analyze("2026-05-01", "2026-05-31")
	for key, want := range map[string]string{a.RuleKey: "24900000000.0003734751", b.RuleKey: "3800000000.0000569962"} {
		l := e.linesOf(analysis, key)[0]
		if l.Base.Amount != "1000000000000.014999" || l.Base.TransactionCount != 3 || *l.IndicativeAmount != want {
			t.Fatalf("%s: base %s, indicativo %s; esperava 1000000000000.014999 e %s", key, l.Base.Amount, *l.IndicativeAmount, want)
		}
	}
	if _, ok := parseRate("2.123456789"); ok {
		t.Fatal("alíquota com mais de 8 casas deveria ser recusada, não arredondada")
	}
	if _, ok := parseRate("-1"); ok {
		t.Fatal("alíquota negativa deveria ser recusada")
	}
}

// Isolamento entre clientes: perfil, análise e documento de outro cliente não existem para o escopo.
func TestClientIsolation(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	e.profile(e.fx, "lucro_real", "2020-01-01")
	e.profile(other, "simples_nacional", "2020-01-01")
	mine := e.analyze("2026-05-01", "2026-05-31")
	theirs, err := e.service.RunAnalysis(e.ctx, other.Scope(),
		AnalysisInput{CompanyID: other.CompanyID, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31"}, Actor{UserID: &other.UserID})
	if err != nil {
		t.Fatal(err)
	}

	scope := e.fx.Scope()
	if _, err := e.service.GetAnalysis(e.ctx, scope, theirs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("análise de outro cliente deveria ser 404: %v", err)
	}
	if _, err := e.service.ListProfiles(e.ctx, scope, other.CompanyID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("perfil de outro cliente deveria ser 404: %v", err)
	}
	if _, err := e.service.CurrentProfile(e.ctx, scope, other.CompanyID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("perfil vigente de outro cliente deveria ser 404: %v", err)
	}
	if _, err := e.service.RunAnalysis(e.ctx, scope,
		AnalysisInput{CompanyID: other.CompanyID, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31"}, e.actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("analisar empresa de outro cliente deveria ser 404: %v", err)
	}
	list, _, err := e.service.ListAnalyses(e.ctx, scope, AnalysisFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("a lista vazou ou perdeu análises: %+v", list)
	}
	list, _, _ = e.service.ListAnalyses(e.ctx, scope, AnalysisFilter{CompanyID: &other.CompanyID})
	if len(list) != 0 {
		t.Fatal("filtro por empresa alheia devolveu dados")
	}
	// Documento de outro cliente não serve de origem, nem o perfil de lá pode ser escrito daqui.
	foreignDoc := e.document(other)
	name := "Fulano"
	in := ProfileInput{Mode: "supersede", CompanyID: e.fx.CompanyID, Regime: "lucro_presumido", EffectiveFrom: "2026-01-01",
		DeclaredByName: &name, Reason: "teste", SourceDocumentID: &foreignDoc}
	if _, err := e.service.SaveProfile(e.ctx, scope, in, e.actor); !isValidation(err, "source_document_id") {
		t.Fatalf("documento de outro cliente deveria ser recusado: %v", err)
	}
	in.CompanyID = other.CompanyID
	if _, err := e.service.SaveProfile(e.ctx, scope, in, e.actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("escrever perfil de outro cliente deveria ser 404: %v", err)
	}

	// Alteração de regra usada pelos dois clientes: cada carteira só vê a própria empresa afetada.
	rule := e.rule(e.ruleInput("compartilhada", "2026-01-01", nil, ""), true)
	e.analyze("2026-05-01", "2026-05-31")
	if _, err := e.service.RunAnalysis(e.ctx, other.Scope(),
		AnalysisInput{CompanyID: other.CompanyID, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31"}, Actor{UserID: &other.UserID}); err != nil {
		t.Fatal(err)
	}
	fix := e.ruleInput("compartilhada", "2026-01-01", nil, "")
	fix.Mode, fix.ChangeReason = "correct", "Texto corrigido"
	if _, err := e.service.AddRuleVersion(e.ctx, rule.ID, fix, e.actor); err != nil {
		t.Fatal(err)
	}
	updates, _, err := e.service.ListUpdates(e.ctx, scope, UpdateFilter{RuleID: &rule.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || len(updates[0].AffectedCompanies) != 1 || updates[0].AffectedCompanies[0].ID != e.fx.CompanyID ||
		updates[0].AffectedAnalysisCount != nil {
		t.Fatalf("carteira restrita enxergou empresa ou contagem alheia: %+v", updates)
	}
	// A marcação alcançou as análises dos dois clientes, mesmo com o autor restrito a um.
	var stale int
	if err := e.admin.QueryRow(e.ctx,
		`SELECT count(*) FROM tax_analyses a JOIN tax_analysis_rules ar ON ar.analysis_id = a.id
		  WHERE ar.tax_rule_id = $1 AND a.stale`, rule.ID).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 2 {
		t.Fatalf("esperava 2 análises marcadas (uma por cliente), há %d", stale)
	}
}

// O papel da aplicação não altera o conteúdo de uma versão de regra nem apaga nada do módulo.
func TestAppRoleCannotRewriteHistory(t *testing.T) {
	e := newEnv(t)
	e.profile(e.fx, "lucro_real", "2020-01-01")
	rule := e.rule(e.ruleInput("imutavel", "2026-01-01", nil, "2.49"), true)
	analysis := e.analyze("2026-05-01", "2026-05-31")

	statements := map[string][]any{
		`UPDATE tax_rules SET rate = 9 WHERE id = $1`:                              {rule.ID},
		`UPDATE tax_rules SET title = 'outro' WHERE id = $1`:                       {rule.ID},
		`UPDATE tax_rules SET valid_from = DATE '2020-01-01' WHERE id = $1`:        {rule.ID},
		`UPDATE tax_rules SET official_url = 'https://x.invalid' WHERE id = $1`:    {rule.ID},
		`DELETE FROM tax_rules WHERE id = $1`:                                      {rule.ID},
		`DELETE FROM tax_rule_history WHERE tax_rule_id = $1`:                      {rule.ID},
		`UPDATE tax_rule_history SET reason = 'x' WHERE tax_rule_id = $1`:          {rule.ID},
		`DELETE FROM tax_updates WHERE tax_rule_id = $1`:                           {rule.ID},
		`DELETE FROM tax_analyses WHERE id = $1`:                                   {analysis.ID},
		`UPDATE tax_analyses SET result = '{}'::jsonb WHERE id = $1`:               {analysis.ID},
		`UPDATE tax_analyses SET disclaimer = 'x' WHERE id = $1`:                   {analysis.ID},
		`DELETE FROM tax_analysis_rules WHERE analysis_id = $1`:                    {analysis.ID},
		`DELETE FROM tax_profiles WHERE company_id = $1`:                           {e.fx.CompanyID},
		`UPDATE tax_profiles SET regime = 'lucro_presumido' WHERE company_id = $1`: {e.fx.CompanyID},
	}
	for statement, args := range statements {
		err := e.app.InScope(e.ctx, e.fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, statement, args...)
			return err
		})
		if code, _ := pgCode(err); code != "42501" {
			t.Errorf("%s deveria ser negado ao papel da aplicação (42501), veio: %v", statement, err)
		}
	}
}
