package tax

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// env reúne o que os testes de banco usam. As regras tributárias são globais: cada teste cria as
// suas com um prefixo único em rule_key e as remove pela conexão administrativa ao fim.
type env struct {
	t       *testing.T
	ctx     context.Context
	app     *db.DB
	admin   *pgxpool.Pool
	fx      dbtest.Fixture
	service *Service
	prefix  string
	actor   Actor
}

// testToday é o "hoje" fixo dos testes, para que as bordas de vigência não dependam do relógio.
const testToday = "2026-12-22"

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	fx := dbtest.NewFixture(t, admin)
	service := NewService(NewRepository(app))
	service.now = func() time.Time { return time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC) }
	e := &env{t: t, ctx: context.Background(), app: app, admin: admin, fx: fx, service: service,
		prefix: "t" + uuid.NewString()[:8] + "-", actor: Actor{UserID: &fx.UserID, RequestID: "teste"}}
	t.Cleanup(e.purgeRules)
	return e
}

func (e *env) purgeRules() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pattern := e.prefix + "%"
	err := pgx.BeginFunc(ctx, e.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			return err
		}
		for _, statement := range []string{
			`DELETE FROM notifications WHERE entity_type = 'tax_rule' AND entity_id IN (SELECT id::text FROM tax_rules WHERE rule_key LIKE $1)`,
			`DELETE FROM activity_logs WHERE entity_type = 'tax_rule' AND entity_id IN (SELECT id::text FROM tax_rules WHERE rule_key LIKE $1)`,
			`DELETE FROM activity_logs WHERE entity_type = 'tax_update' AND entity_id IN (SELECT id::text FROM tax_updates WHERE rule_key LIKE $1)`,
			`DELETE FROM tax_analysis_rules WHERE rule_key LIKE $1`,
			`DELETE FROM tax_updates WHERE rule_key LIKE $1`,
			`DELETE FROM tax_rule_history WHERE rule_key LIKE $1`,
			`DELETE FROM tax_rules WHERE rule_key LIKE $1`,
		} {
			if _, err := tx.Exec(ctx, statement, pattern); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		e.t.Logf("limpeza das regras de teste não concluída: %v", err)
	}
}

// document cria um documento mínimo do cliente da fixture, para servir de origem ao perfil.
func (e *env) document(fx dbtest.Fixture) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(e.ctx,
		`INSERT INTO documents (client_id, company_id, doc_type, title, retention_basis)
		 VALUES ($1, $2, 'tax_doc', 'Declaração de regime (teste)', 'fiscal') RETURNING id`,
		fx.ClientID, fx.CompanyID).Scan(&id)
	if err != nil {
		e.t.Fatalf("documento de teste: %v", err)
	}
	return id
}

// transaction grava uma transação real de entrada na competência informada.
func (e *env) transaction(fx dbtest.Fixture, amount, competence, kind, currency, status string) {
	e.t.Helper()
	ref := uuid.NewString()
	sum := sha256.Sum256([]byte(ref))
	err := pgx.BeginFunc(e.ctx, e.admin, func(tx pgx.Tx) error {
		var raw uuid.UUID
		if err := tx.QueryRow(e.ctx,
			`INSERT INTO raw_records (client_id, source_kind, provider_key, record_type, payload, payload_hash)
			 VALUES ($1, 'manual', 'teste', 'transaction', '{}'::jsonb, $2) RETURNING id`,
			fx.ClientID, hex.EncodeToString(sum[:])).Scan(&raw); err != nil {
			return err
		}
		_, err := tx.Exec(e.ctx,
			`INSERT INTO transactions (client_id, company_id, source_kind, source_system, source_record_id, raw_record_id,
			        direction, kind, gross_amount, currency, occurred_at, competence_date, status, idempotency_key, justification)
			 VALUES ($1, $2, 'manual', 'teste', $3, $4, 'inflow', $5, $6::numeric, $7, $8::date, $8::date, $9, $3, 'massa de teste')`,
			fx.ClientID, fx.CompanyID, ref, raw, kind, amount, currency, competence, status)
		return err
	})
	if err != nil {
		e.t.Fatalf("transação de teste: %v", err)
	}
}

func (e *env) sale(amount, competence string) {
	e.transaction(e.fx, amount, competence, "sale", "BRL", "settled")
}

// profile registra o primeiro perfil da empresa da fixture com regime definido.
func (e *env) profile(fx dbtest.Fixture, regime, from string) *Profile {
	e.t.Helper()
	doc := e.document(fx)
	name := "Maria Declarante"
	profile, err := e.service.SaveProfile(e.ctx, fx.Scope(), ProfileInput{Mode: "create", CompanyID: fx.CompanyID,
		Regime: regime, EffectiveFrom: from, DeclaredByName: &name, Reason: "Declaração do cliente (teste)",
		SourceDocumentID: &doc}, Actor{UserID: &fx.UserID})
	if err != nil {
		e.t.Fatalf("perfil de teste: %v", err)
	}
	return profile
}

// ruleInput devolve uma regra de TESTE, fictícia de propósito: existe só nesta suíte.
func (e *env) ruleInput(name, from string, to *string, rate string) RuleInput {
	in := RuleInput{RuleKey: e.prefix + name, Title: "Regra fictícia de teste " + name,
		LegalCitation: "Norma de teste, art. 1º", Summary: "Regra fictícia usada apenas na suíte automatizada.",
		Scope: "federal", TaxType: "other", Source: "planalto", OfficialURL: "https://example.invalid/norma-de-teste",
		PublishedAt: "2020-01-01", ValidFrom: from, ValidTo: to, CalculationBase: "none"}
	if rate != "" {
		in.Rate = &rate
		in.CalculationBase = "sales_gross"
	}
	return in
}

func (e *env) rule(in RuleInput, verified bool) *Rule {
	e.t.Helper()
	rule, err := e.service.CreateRule(e.ctx, in, e.actor)
	if err != nil {
		e.t.Fatalf("regra de teste: %v", err)
	}
	if verified {
		if rule, err = e.service.VerifyRule(e.ctx, rule.ID, "verified", "Conferida (teste)", e.actor); err != nil {
			e.t.Fatalf("verificação da regra de teste: %v", err)
		}
	}
	return rule
}

func (e *env) analyze(from, to string) *Analysis {
	e.t.Helper()
	analysis, err := e.service.RunAnalysis(e.ctx, e.fx.Scope(),
		AnalysisInput{CompanyID: e.fx.CompanyID, PeriodStart: from, PeriodEnd: to}, e.actor)
	if err != nil {
		e.t.Fatalf("análise %s..%s: %v", from, to, err)
	}
	if analysis.Disclaimer != Disclaimer {
		e.t.Fatalf("análise sem a ressalva de apoio: %q", analysis.Disclaimer)
	}
	return analysis
}

// linesOf devolve só as linhas das regras deste teste (ou sem regra), ignorando regras alheias na base.
func (e *env) linesOf(a *Analysis, ruleKey string) []Line {
	out := []Line{}
	for _, l := range a.Lines {
		if l.Rule != nil && l.Rule.RuleKey == ruleKey {
			out = append(out, l)
		}
	}
	return out
}

func assertNoNumber(t *testing.T, l Line) {
	t.Helper()
	if l.Status != LineNoConclusion {
		t.Fatalf("esperava linha sem conclusão, veio %s (%s)", l.Status, l.Message)
	}
	if l.IndicativeAmount != nil || l.Base != nil || l.Currency != nil {
		t.Fatalf("linha sem conclusão carregou número: %+v", l)
	}
	if l.Reason == nil || l.Message == "" {
		t.Fatalf("linha sem conclusão sem motivo: %+v", l)
	}
}

func ptr(value string) *string { return &value }

func isValidation(err error, field string) bool {
	var validation *ValidationError
	if !errors.As(err, &validation) {
		return false
	}
	for _, f := range validation.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}
