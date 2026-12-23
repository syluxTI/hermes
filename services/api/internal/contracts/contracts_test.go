package contracts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// Critério de aceite: alteração de cláusula sinaliza os dependentes (BR-075).
func TestClauseChangeFlagsDependents(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Adquirente Alfa")

	t.Run("correção sinaliza todos os usos da versão substituída", func(t *testing.T) {
		wrong := e.clause(e.fx, contract.ID, rateClause("2.94", "2025-01-01", func(in *ClauseInput) { in.Modality = set("credito") }))
		other := e.clause(e.fx, contract.ID, rateClause("1.10", "2025-01-01", func(in *ClauseInput) { in.Modality = set("debito") }))
		e.use(e.fx, wrong.ID, "achado-1", ptr(day(t, "2025-03-10")))
		e.use(e.fx, wrong.ID, "achado-2", nil)
		e.use(e.fx, other.ID, "achado-3", ptr(day(t, "2025-03-10")))
		// Registrar de novo não duplica.
		e.use(e.fx, wrong.ID, "achado-1", ptr(day(t, "2025-03-10")))
		if n := e.count(`SELECT count(*) FROM contract_clause_usages WHERE clause_id = $1`, wrong.ID); n != 2 {
			t.Fatalf("usos da cláusula = %d, esperado 2 (registro idempotente)", n)
		}

		fixed, err := e.svc.NewVersion(ctx, e.fx.Scope(), wrong.ID, VersionInput{
			Mode: "correct", ChangeReason: "taxa digitada invertida", Fields: ClauseInput{ValueRate: set(Decimal("2.49"))},
		}, actorOf(e.fx))
		if err != nil {
			t.Fatalf("correção falhou: %v", err)
		}
		if fixed.Version != 2 || fixed.LineageID != wrong.LineageID || fixed.PreviousVersionID == nil ||
			*fixed.PreviousVersionID != wrong.ID || fixed.ChangeKind != "corrected" || fixed.ValidationStatus != "pending" {
			t.Fatalf("nova versão inesperada: %+v", fixed)
		}
		if fixed.ValidFrom != wrong.ValidFrom || *fixed.ValueRate != "2.49000000" {
			t.Fatalf("correção deveria herdar a vigência e trocar a taxa: %+v", fixed)
		}
		for _, id := range []string{"achado-1", "achado-2"} {
			stale := e.staleUses(e.fx, id)
			if len(stale) != 1 || !stale[0].Stale || stale[0].StaleCauseClauseID == nil || *stale[0].StaleCauseClauseID != fixed.ID ||
				!strings.Contains(*stale[0].StaleReason, "taxa digitada invertida") {
				t.Fatalf("%s deveria estar sinalizado pela correção: %+v", id, stale)
			}
		}
		if stale := e.staleUses(e.fx, "achado-3"); len(stale) != 0 {
			t.Fatalf("uso de outra cláusula não deveria ser sinalizado: %+v", stale)
		}
		if n := e.count(`SELECT count(*) FROM notifications WHERE client_id = $1 AND kind = 'contracts.clause_changed'
			AND severity = 'warning' AND entity_id = $2 AND link = $3`, e.fx.ClientID, contract.ID.String(), "/contratos/"+contract.ID.String()); n != 1 {
			t.Fatalf("notificações de cláusula alterada = %d, esperado 1", n)
		}
		var after []byte
		if err := e.admin.QueryRow(ctx, `SELECT after FROM activity_logs WHERE client_id = $1
			AND action = 'contracts.clause_dependents_flagged' AND entity_id = $2`, e.fx.ClientID, contract.ID.String()).Scan(&after); err != nil {
			t.Fatalf("trilha da sinalização ausente: %v", err)
		}
		var logged struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(after, &logged); err != nil || logged.Count != 2 {
			t.Fatalf("trilha deveria registrar 2 dependentes: %s", after)
		}
		if n := e.count(`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = 'contracts.clause_corrected'
			AND entity_id = $2 AND actor_user_id = $3`, e.fx.ClientID, fixed.ID.String(), e.fx.UserID); n != 1 {
			t.Fatalf("trilha da correção = %d, esperado 1", n)
		}

		// A lista de dependentes do contrato mostra os dois; resolver tira da pendência sem apagar.
		stale := true
		deps, err := e.svc.ListDependents(ctx, e.fx.Scope(), contract.ID, &stale)
		if err != nil || len(deps) != 2 {
			t.Fatalf("dependentes desatualizados = %d (%v), esperado 2", len(deps), err)
		}
		err = e.app.InScope(ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			return ResolveStaleUseTx(ctx, tx, deps[0].ID, &e.fx.UserID, "reavaliado com a taxa corrigida")
		})
		if err != nil {
			t.Fatalf("resolução falhou: %v", err)
		}
		if deps, _ = e.svc.ListDependents(ctx, e.fx.Scope(), contract.ID, &stale); len(deps) != 1 {
			t.Fatalf("após resolver um, restam %d pendentes, esperado 1", len(deps))
		}
		if n := e.count(`SELECT count(*) FROM contract_clause_usages WHERE clause_id = $1 AND stale`, wrong.ID); n != 2 {
			t.Fatalf("o histórico da sinalização não pode ser apagado: %d", n)
		}
		got, err := e.svc.Get(ctx, e.fx.Scope(), contract.ID)
		if err != nil || got.StaleDependentCount != 1 {
			t.Fatalf("contagem de dependentes no contrato = %d (%v), esperado 1", got.StaleDependentCount, err)
		}
	})

	t.Run("sucessão sinaliza só os usos a partir da nova vigência", func(t *testing.T) {
		base := e.clause(e.fx, contract.ID, rateClause("3.10", "2025-01-01", func(in *ClauseInput) { in.Modality = set("parcelado") }))
		e.use(e.fx, base.ID, "antes", ptr(day(t, "2025-06-30")))
		e.use(e.fx, base.ID, "no-dia", ptr(day(t, "2025-07-01")))
		e.use(e.fx, base.ID, "depois", ptr(day(t, "2025-08-15")))
		e.use(e.fx, base.ID, "sem-data", nil)
		next, err := e.svc.NewVersion(ctx, e.fx.Scope(), base.ID, VersionInput{
			Mode: "supersede", ChangeReason: "primeiro aditivo",
			Fields: ClauseInput{ValueRate: set(Decimal("2.90")), ValidFrom: set("2025-07-01")},
		}, actorOf(e.fx))
		if err != nil {
			t.Fatalf("sucessão falhou: %v", err)
		}
		for id, want := range map[string]int{"antes": 0, "no-dia": 1, "depois": 1, "sem-data": 1} {
			stale := e.staleUses(e.fx, id)
			if len(stale) != want {
				t.Fatalf("uso %q: %d sinalizações, esperado %d", id, len(stale), want)
			}
			if want == 1 && *stale[0].StaleCauseClauseID != next.ID {
				t.Fatalf("uso %q deveria apontar a nova versão como causa", id)
			}
		}
	})

	t.Run("rejeição sinaliza os usos e uso de versão fora de vigor nasce sinalizado", func(t *testing.T) {
		k := e.clause(e.fx, contract.ID, rateClause("0.99", "2025-01-01", func(in *ClauseInput) { in.Modality = set("pix") }))
		e.use(e.fx, k.ID, "pix-1", ptr(day(t, "2025-02-01")))
		if _, err := e.svc.ValidateClause(ctx, e.fx.Scope(), k.ID, "reject", "não consta no contrato", actorOf(e.fx)); err != nil {
			t.Fatalf("rejeição falhou: %v", err)
		}
		if stale := e.staleUses(e.fx, "pix-1"); len(stale) != 1 {
			t.Fatalf("uso de cláusula rejeitada deveria ser sinalizado: %+v", stale)
		}
		e.use(e.fx, k.ID, "pix-2", nil)
		if stale := e.staleUses(e.fx, "pix-2"); len(stale) != 1 {
			t.Fatalf("uso registrado sobre versão rejeitada deveria nascer sinalizado: %+v", stale)
		}
	})
}

// Bordas de vigência: primeiro e último dia valem; a véspera e o dia seguinte, não.
func TestClauseAtValidityEdges(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Adquirente Bordas")
	first := e.clause(e.fx, contract.ID, rateClause("2.49", "2025-03-01", func(in *ClauseInput) { in.ValidTo = set("2025-05-31") }))

	for date, want := range map[string]string{
		"2025-02-28": OutcomeNoClause,
		"2025-03-01": OutcomeFound,
		"2025-05-31": OutcomeFound,
		"2025-06-01": OutcomeNoClause,
	} {
		res := e.at(e.fx, contract.ID, date)
		if res.Outcome != want {
			t.Fatalf("%s: resultado %q, esperado %q", date, res.Outcome, want)
		}
		if want == OutcomeFound && (res.Clause == nil || res.Clause.ID != first.ID || res.Contract == nil || res.Contract.ID != contract.ID) {
			t.Fatalf("%s: cláusula ou contrato inesperado: %+v", date, res)
		}
		if want != OutcomeFound && (res.Clause != nil || res.Reason == "") {
			t.Fatalf("%s: sem cláusula deve vir sem valor e com motivo: %+v", date, res)
		}
	}
	// Antes do início do contrato não há contrato em vigor.
	if res := e.at(e.fx, contract.ID, "2024-12-31"); res.Outcome != OutcomeContractNotInForce {
		t.Fatalf("antes do contrato: %q", res.Outcome)
	}

	// Sucessão em D: D-1 devolve a antiga, D devolve a nova, e a antiga não foi alterada no conteúdo.
	open := e.clause(e.fx, contract.ID, rateClause("1.80", "2025-01-01", func(in *ClauseInput) { in.Modality = set("debito") }))
	next, err := e.svc.NewVersion(ctx, e.fx.Scope(), open.ID, VersionInput{
		Mode: "supersede", ChangeReason: "aditivo de reajuste",
		Fields: ClauseInput{ValueRate: set(Decimal("1.65")), ValidFrom: set("2025-09-01")},
	}, actorOf(e.fx))
	if err != nil {
		t.Fatalf("sucessão falhou: %v", err)
	}
	modality := func(q *ClauseQuery) { q.Criteria.Modality = " DEBITO " }
	if res := e.at(e.fx, contract.ID, "2025-08-31", modality); res.Outcome != OutcomeFound || res.Clause.ID != open.ID || *res.Clause.ValueRate != "1.80000000" {
		t.Fatalf("véspera da sucessão deveria devolver a versão antiga: %+v", res)
	}
	if res := e.at(e.fx, contract.ID, "2025-09-01", modality); res.Outcome != OutcomeFound || res.Clause.ID != next.ID || *res.Clause.ValueRate != "1.65000000" {
		t.Fatalf("dia da sucessão deveria devolver a versão nova: %+v", res)
	}
	old, err := e.svc.GetClause(ctx, e.fx.Scope(), open.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *old.ValidTo != "2025-08-31" || *old.ValueRate != "1.80000000" || old.ReplacedAt != nil {
		t.Fatalf("a versão anterior deve ser encerrada na véspera, com o conteúdo intacto: %+v", old)
	}
	history, err := e.svc.ClauseHistory(ctx, e.fx.Scope(), next.ID)
	if err != nil || len(history) != 2 || history[0].ID != open.ID || history[1].ID != next.ID {
		t.Fatalf("histórico da linhagem inesperado (%v): %+v", err, history)
	}
	// Sucessão com data não posterior ao início da atual é recusada.
	_, err = e.svc.NewVersion(ctx, e.fx.Scope(), next.ID, VersionInput{Mode: "supersede", ChangeReason: "x",
		Fields: ClauseInput{ValidFrom: set("2025-09-01")}}, actorOf(e.fx))
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields[0].Code != "not_after_current" {
		t.Fatalf("sucessão sem avanço de data deveria ser recusada: %v", err)
	}

	// Listagem "em" uma data traz só o que valia nela.
	on := day(t, "2025-08-31")
	list, err := e.svc.ListClauses(ctx, e.fx.Scope(), contract.ID, ClauseFilter{On: &on})
	if err != nil || len(list) != 1 || list[0].ID != open.ID {
		t.Fatalf("cláusulas vigentes em 2025-08-31 (%v): %+v", err, list)
	}
}

// Sobreposição recusada: pelo banco (via papel da aplicação) e como 409 no HTTP.
func TestOverlapRefused(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Adquirente Sobreposta")
	base := e.clause(e.fx, contract.ID, rateClause("2.49", "2025-01-01", func(in *ClauseInput) { in.ValidTo = set("2025-12-31") }))

	t.Run("restrição do banco", func(t *testing.T) {
		err := e.app.InScope(ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx,
				`INSERT INTO contract_clauses (client_id, contract_id, lineage_id, version, clause_type, label, unit, value_rate, valid_from)
				 VALUES ($1, $2, gen_random_uuid(), 1, 'fee_rate', 'MDR duplicado', 'percent', 3, DATE '2025-12-31')`,
				e.fx.ClientID, contract.ID)
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23P01" || pgErr.ConstraintName != "contract_clauses_no_overlap" {
			t.Fatalf("o banco deveria recusar a sobreposição no último dia: %v", err)
		}
	})

	t.Run("409 no HTTP e adjacência aceita", func(t *testing.T) {
		router := newRouter(e.svc, principalFor(e.fx, allPermissions...))
		body := map[string]any{"clause_type": "fee_rate", "label": "MDR", "unit": "percent", "value_rate": "2.10",
			"valid_from": "2025-06-01"}
		res := call(t, router, "POST", "/contracts/"+contract.ID.String()+"/clauses", body)
		expectStatus(t, res, 409)
		if !strings.HasSuffix(res.body["type"].(string), "/clause_overlap") {
			t.Fatalf("tipo do erro = %v, esperado clause_overlap", res.body["type"])
		}
		// No dia seguinte ao fim não há sobreposição.
		body["valid_from"] = "2026-01-01"
		expectStatus(t, call(t, router, "POST", "/contracts/"+contract.ID.String()+"/clauses", body), 201)
		// Critério diferente (outra modalidade) convive no mesmo período.
		body["valid_from"], body["modality"] = "2025-06-01", "debito"
		expectStatus(t, call(t, router, "POST", "/contracts/"+contract.ID.String()+"/clauses", body), 201)
	})

	t.Run("versão rejeitada ou substituída libera o período", func(t *testing.T) {
		if _, err := e.svc.ValidateClause(ctx, e.fx.Scope(), base.ID, "reject", "cláusula não existe no contrato", actorOf(e.fx)); err != nil {
			t.Fatal(err)
		}
		e.clause(e.fx, contract.ID, rateClause("2.20", "2025-03-01", func(in *ClauseInput) { in.ValidTo = set("2025-12-31") }))
	})
}

// Especificidade, ambiguidade e exigência de validação na resolução.
func TestClauseAtSpecificityAndAmbiguity(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Adquirente Específica", func(in *ContractInput) {
		in.CounterpartyTaxID = ptr("12.345.678/0001-95")
		in.FinancialAccountID = &e.fx.AccountID
	})
	generic := e.clause(e.fx, contract.ID, rateClause("3.00", "2025-01-01"))
	credit := e.clause(e.fx, contract.ID, rateClause("2.50", "2025-01-01", func(in *ClauseInput) { in.Modality = set("Crédito") }))
	visa := e.clause(e.fx, contract.ID, rateClause("2.30", "2025-01-01", func(in *ClauseInput) {
		in.Modality, in.Brand = set("crédito"), set("VISA")
	}))
	installments := e.clause(e.fx, contract.ID, rateClause("3.90", "2025-01-01", func(in *ClauseInput) {
		in.Modality, in.Brand = set("crédito"), set("visa")
		in.InstallmentsMin, in.InstallmentsMax = set(2), set(6)
	}))
	if credit.Modality != "crédito" || visa.Brand != "visa" {
		t.Fatalf("critérios deveriam ser normalizados em minúsculas: %q %q", credit.Modality, visa.Brand)
	}

	cases := []struct {
		name string
		crit Criteria
		want uuid.UUID
	}{
		{"sem critério casa só a curinga", Criteria{}, generic.ID},
		{"modalidade", Criteria{Modality: "crédito"}, credit.ID},
		{"modalidade e bandeira", Criteria{Modality: "crédito", Brand: "visa"}, visa.ID},
		{"bandeira sem cláusula própria cai na modalidade", Criteria{Modality: "crédito", Brand: "elo"}, credit.ID},
		{"parcelas dentro da faixa", Criteria{Modality: "crédito", Brand: "visa", Installments: ptr(6)}, installments.ID},
		{"parcelas fora da faixa", Criteria{Modality: "crédito", Brand: "visa", Installments: ptr(7)}, visa.ID},
		{"modalidade sem cláusula cai na curinga", Criteria{Modality: "boleto"}, generic.ID},
	}
	for _, tc := range cases {
		res := e.at(e.fx, contract.ID, "2025-04-10", func(q *ClauseQuery) { q.Criteria = tc.crit })
		if res.Outcome != OutcomeFound || res.Clause.ID != tc.want {
			t.Fatalf("%s: resultado %q cláusula %+v", tc.name, res.Outcome, res.Clause)
		}
	}

	// Mesma resposta pelos três identificadores de contraparte.
	for name, ref := range map[string]CounterpartyRef{
		"cnpj":  {TaxID: "12345678000195"},
		"nome":  {Name: "ADQUIRENTE  específica"},
		"conta": {FinancialAccountID: &e.fx.AccountID},
	} {
		res, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: e.fx.CompanyID, Counterparty: ref,
			ClauseType: "fee_rate", Date: day(t, "2025-04-10")})
		if err != nil || res.Outcome != OutcomeFound || res.Clause.ID != generic.ID {
			t.Fatalf("contraparte por %s: %v %+v", name, err, res)
		}
	}
	if res, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: e.fx.CompanyID,
		Counterparty: CounterpartyRef{Name: "Outra Adquirente"}, ClauseType: "fee_rate", Date: day(t, "2025-04-10")}); err != nil || res.Outcome != OutcomeNoContract {
		t.Fatalf("contraparte sem contrato: %v %+v", err, res)
	}
	if _, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: e.fx.CompanyID, ClauseType: "fee_rate",
		Date: day(t, "2025-04-10")}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("consulta sem contraparte deveria ser inválida: %v", err)
	}

	// BR-046: exigindo validação, cláusula vigente não validada não é devolvida como fundamento,
	// nem trocada em silêncio por uma mais genérica validada.
	e.validate(e.fx, generic.ID)
	only := func(q *ClauseQuery) { q.OnlyValidated = true; q.Criteria = Criteria{Modality: "crédito"} }
	res := e.at(e.fx, contract.ID, "2025-04-10", only)
	if res.Outcome != OutcomeNotValidated || res.Clause != nil || len(res.Candidates) != 1 || res.Candidates[0].ID != credit.ID {
		t.Fatalf("cláusula não validada deveria resultar em clause_not_validated: %+v", res)
	}
	validated := e.validate(e.fx, credit.ID)
	if !validated.Validated || validated.ValidatedBy == nil || validated.ValidatedBy.ID != e.fx.UserID || validated.ValidatedAt == nil {
		t.Fatalf("validação deve registrar autor e instante: %+v", validated)
	}
	if res := e.at(e.fx, contract.ID, "2025-04-10", only); res.Outcome != OutcomeFound || !res.Clause.Validated {
		t.Fatalf("depois de validada, deveria ser encontrada: %+v", res)
	}

	// Ambiguidade: faixas de parcelas diferentes que cobrem o mesmo número não se sobrepõem na restrição
	// do banco, e a resolução se recusa a escolher.
	e.clause(e.fx, contract.ID, rateClause("4.10", "2025-01-01", func(in *ClauseInput) {
		in.Modality, in.Brand = set("crédito"), set("visa")
		in.InstallmentsMin, in.InstallmentsMax = set(4), set(12)
	}))
	amb := e.at(e.fx, contract.ID, "2025-04-10", func(q *ClauseQuery) {
		q.Criteria = Criteria{Modality: "crédito", Brand: "visa", Installments: ptr(5)}
	})
	if amb.Outcome != OutcomeAmbiguous || amb.Clause != nil || len(amb.Candidates) != 2 {
		t.Fatalf("faixas concorrentes deveriam ser ambíguas, sem cláusula escolhida: %+v", amb)
	}

	// Dois contratos vigentes com a mesma contraparte: a decisão é humana.
	second := e.contract(e.fx, "Adquirente Específica", func(in *ContractInput) { in.Title = "Segundo contrato" })
	e.clause(e.fx, second.ID, rateClause("2.00", "2025-01-01", func(in *ClauseInput) { in.Modality = set("crédito") }))
	two, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: e.fx.CompanyID,
		Counterparty: CounterpartyRef{Name: "Adquirente Específica"}, ClauseType: "fee_rate",
		Criteria: Criteria{Modality: "crédito"}, Date: day(t, "2025-04-10")})
	if err != nil || two.Outcome != OutcomeAmbiguous || two.Contract != nil {
		t.Fatalf("dois contratos com cláusula aplicável deveriam ser ambíguos: %v %+v", err, two)
	}
}

// BR-074: contrato encerrado continua consultável e é o gatilho de cobrança após encerramento.
func TestTerminatedContract(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Gateway Encerrado")
	k := e.clause(e.fx, contract.ID, rateClause("1.99", "2025-01-01"))
	e.use(e.fx, k.ID, "antes-do-fim", ptr(day(t, "2025-06-30")))
	e.use(e.fx, k.ID, "depois-do-fim", ptr(day(t, "2025-07-01")))

	_, err := e.svc.Terminate(ctx, e.fx.Scope(), contract.ID, TerminateInput{TerminatedAt: "2025-06-30"}, actorOf(e.fx))
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields[0].Field != "reason" {
		t.Fatalf("encerrar sem motivo deveria ser recusado: %v", err)
	}
	done, err := e.svc.Terminate(ctx, e.fx.Scope(), contract.ID,
		TerminateInput{TerminatedAt: "2025-06-30", Reason: "distrato assinado"}, actorOf(e.fx))
	if err != nil {
		t.Fatalf("encerramento falhou: %v", err)
	}
	if done.Status != "terminated" || *done.EffectiveTo != "2025-06-30" || *done.TerminatedAt != "2025-06-30" {
		t.Fatalf("contrato encerrado inesperado: %+v", done)
	}
	if res := e.at(e.fx, contract.ID, "2025-06-30"); res.Outcome != OutcomeFound {
		t.Fatalf("último dia do contrato ainda vale: %+v", res)
	}
	res := e.at(e.fx, contract.ID, "2025-07-01")
	if res.Outcome != OutcomeContractNotInForce || res.Clause != nil || res.Contract == nil ||
		res.Contract.TerminatedAt == nil || *res.Contract.TerminatedAt != "2025-06-30" {
		t.Fatalf("depois do encerramento: %+v", res)
	}
	if len(e.staleUses(e.fx, "depois-do-fim")) != 1 || len(e.staleUses(e.fx, "antes-do-fim")) != 0 {
		t.Fatal("só o uso posterior ao encerramento deveria ser sinalizado")
	}
	if _, err := e.svc.Terminate(ctx, e.fx.Scope(), contract.ID,
		TerminateInput{TerminatedAt: "2025-07-30", Reason: "de novo"}, actorOf(e.fx)); !isConflict(err) {
		t.Fatalf("encerrar duas vezes deveria ser conflito: %v", err)
	}
	if _, err := e.svc.Update(ctx, e.fx.Scope(), contract.ID,
		ContractPatch{EffectiveTo: Opt[string]{Set: true, Null: true}}, actorOf(e.fx)); !isConflict(err) {
		t.Fatalf("reabrir a vigência de contrato encerrado deveria ser conflito: %v", err)
	}
	// As cláusulas e o histórico continuam lá.
	list, err := e.svc.ListClauses(ctx, e.fx.Scope(), contract.ID, ClauseFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("cláusulas de contrato encerrado continuam consultáveis (%v): %d", err, len(list))
	}
}

func isConflict(err error) bool {
	var c *ConflictError
	return errors.As(err, &c)
}

// Precisão decimal: percentuais e valores de borda sem float, ida e volta banco → JSON sem perda.
func TestPercentPrecision(t *testing.T) {
	e := newEnv(t)
	contract := e.contract(e.fx, "Adquirente Decimal")
	k := e.clause(e.fx, contract.ID, rateClause("2.49", "2025-01-01"))
	if *k.ValueRate != "2.49000000" || k.ValueAmount != nil || k.ValueQuantity != nil {
		t.Fatalf("taxa deveria voltar com 8 casas e os demais valores nulos: %+v", k)
	}
	for base, want := range map[string]string{
		"0.01":                "0.000249",
		"0.005":               "0.0001245",
		"100.00":              "2.49",
		"999999999999.999999": "24899999999.9999999751",
		"0":                   "0",
	} {
		got, err := k.Apply(decimal.RequireFromString(base))
		if err != nil {
			t.Fatal(err)
		}
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Fatalf("2,49%% de %s = %s, esperado %s", base, got, want)
		}
	}

	// Taxa com as 8 casas e o maior inteiro que a coluna comporta.
	precise := e.clause(e.fx, contract.ID, rateClause("0.12345678", "2025-01-01", func(in *ClauseInput) { in.Modality = set("pix") }))
	if *precise.ValueRate != "0.12345678" {
		t.Fatalf("taxa com 8 casas perdeu precisão: %s", *precise.ValueRate)
	}
	got, _ := precise.Apply(decimal.RequireFromString("999999999999.999999"))
	if got.String() != "1234567799.9999999987654322" {
		t.Fatalf("0,12345678%% de 999999999999.999999 = %s", got)
	}

	// Dinheiro com 6 casas; JSON carrega strings, nunca número.
	fixed := e.clause(e.fx, contract.ID, ClauseInput{ClauseType: set("fixed_fee"), Label: set("Tarifa por transação"),
		Unit: set("currency"), ValueAmount: set(Decimal("99999999999999.999999")), ValueCurrency: set("brl"), ValidFrom: set("2025-01-01")})
	if *fixed.ValueAmount != "99999999999999.999999" || *fixed.ValueCurrency != "BRL" {
		t.Fatalf("valor monetário de borda perdeu precisão: %+v", fixed)
	}
	if amount, err := fixed.Apply(decimal.NewFromInt(1)); err != nil || amount.String() != "99999999999999.999999" {
		t.Fatalf("tarifa fixa: %v %s", err, amount)
	}
	raw, err := json.Marshal(fixed)
	if err != nil || !strings.Contains(string(raw), `"value_amount":"99999999999999.999999"`) {
		t.Fatalf("JSON deveria carregar o valor como string exata: %s", raw)
	}
	raw, _ = json.Marshal(k)
	if !strings.Contains(string(raw), `"value_rate":"2.49000000"`) || !strings.Contains(string(raw), `"value_amount":null`) {
		t.Fatalf("JSON da taxa inesperado: %s", raw)
	}

	// Entrada que não cabe ou que só um float aceitaria é recusada, por campo.
	router := newRouter(e.svc, principalFor(e.fx, allPermissions...))
	for name, body := range map[string]string{
		"nove casas":     `{"clause_type":"fee_rate","label":"x","unit":"percent","value_rate":"2.123456789","valid_from":"2025-01-01","modality":"a"}`,
		"notação e":      `{"clause_type":"fee_rate","label":"x","unit":"percent","value_rate":"1e2","valid_from":"2025-01-01","modality":"b"}`,
		"negativa":       `{"clause_type":"fee_rate","label":"x","unit":"percent","value_rate":"-1","valid_from":"2025-01-01","modality":"c"}`,
		"inteiro demais": `{"clause_type":"fee_rate","label":"x","unit":"percent","value_rate":"10000","valid_from":"2025-01-01","modality":"d"}`,
	} {
		res := call(t, router, "POST", "/contracts/"+contract.ID.String()+"/clauses", body)
		if res.status != 422 || res.errorFields()["value_rate"] != "invalid_decimal" {
			t.Fatalf("%s: status %d, erros %v", name, res.status, res.errorFields())
		}
	}
	// Literal numérico no JSON é lido como texto, sem passar por float.
	res := call(t, router, "POST", "/contracts/"+contract.ID.String()+"/clauses",
		`{"clause_type":"fee_rate","label":"x","unit":"percent","value_rate":0.10000001,"valid_from":"2025-01-01","modality":"literal"}`)
	expectStatus(t, res, 201)
	if res.body["value_rate"] != "0.10000001" {
		t.Fatalf("literal numérico perdeu precisão: %v", res.body["value_rate"])
	}
	// Unidade que não comporta cálculo direto não devolve número.
	monthly := e.clause(e.fx, contract.ID, ClauseInput{ClauseType: set("interest"), Label: set("Juros de mora"),
		Unit: set("percent_per_month"), ValueRate: set(Decimal("1")), ValidFrom: set("2025-01-01")})
	if _, err := monthly.Apply(decimal.NewFromInt(100)); !errors.Is(err, ErrNotApplicable) {
		t.Fatalf("juros ao mês não têm cálculo direto: %v", err)
	}
}

// Cláusula a partir de extração: só de extração confirmada por humano, e a referência vem da extração.
func TestClauseFromExtractionRequiresConfirmed(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	documentID, versionID := e.document(e.fx)
	contract := e.contract(e.fx, "Adquirente Extraída", func(in *ContractInput) { in.DocumentID = &documentID })
	if contract.Document == nil || contract.Document.ID != documentID || contract.Document.Title != "Contrato de teste" {
		t.Fatalf("contrato deveria trazer o documento de origem resumido: %+v", contract.Document)
	}

	for i, status := range []string{"suggested", "rejected"} {
		extraction := e.extraction(e.fx, documentID, versionID, status)
		_, err := e.svc.CreateClause(ctx, e.fx.Scope(), contract.ID,
			rateClause("2.49", "2025-01-01", func(in *ClauseInput) {
				in.ExtractionID = set(extraction)
				in.Modality = set([]string{"a", "b"}[i])
			}), actorOf(e.fx))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields[0].Field != "extraction_id" || validation.Fields[0].Code != "extraction_not_confirmed" {
			t.Fatalf("extração %s não pode fundamentar cláusula: %v", status, err)
		}
	}
	confirmed := e.extraction(e.fx, documentID, versionID, "confirmed")
	k := e.clause(e.fx, contract.ID, rateClause("2.49", "2025-01-01", func(in *ClauseInput) {
		in.ExtractionID = set(confirmed)
		// O que o chamador disser sobre a fonte é ignorado: vale o que está na extração.
		in.TextExcerpt = set("trecho inventado")
		in.PageNumber = set(99)
	}))
	if k.ExtractionID == nil || *k.ExtractionID != confirmed || k.DocumentID == nil || *k.DocumentID != documentID ||
		k.PageNumber == nil || *k.PageNumber != 3 || *k.TextExcerpt != "A taxa de desconto será de 2,49% sobre o valor bruto." ||
		k.ExtractionMethod != "parser" || *k.Confidence != "0.9000" {
		t.Fatalf("cláusula deveria copiar documento, página, trecho, método e confiança da extração: %+v", k)
	}
	// Mesmo vinda de extração confirmada, a cláusula nasce pendente de validação.
	if k.ValidationStatus != "pending" || k.Validated {
		t.Fatalf("cláusula deveria nascer pendente: %+v", k)
	}
	missing := uuid.New()
	_, err := e.svc.CreateClause(ctx, e.fx.Scope(), contract.ID,
		rateClause("1", "2025-01-01", func(in *ClauseInput) { in.ExtractionID = set(missing); in.Modality = set("z") }), actorOf(e.fx))
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields[0].Code != "not_found" {
		t.Fatalf("extração inexistente: %v", err)
	}
}

// O conteúdo de uma versão nunca muda e nada é apagado: garantia de privilégio no papel da aplicação.
func TestClauseVersionIsImmutableForAppRole(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	contract := e.contract(e.fx, "Adquirente Imutável")
	k := e.clause(e.fx, contract.ID, rateClause("2.49", "2025-01-01"))
	amendment, err := e.svc.CreateAmendment(ctx, e.fx.Scope(), contract.ID,
		AmendmentInput{Title: "Primeiro aditivo", EffectiveFrom: "2025-06-01"}, actorOf(e.fx))
	if err != nil {
		t.Fatal(err)
	}
	e.use(e.fx, k.ID, "imutavel", nil)

	denied := map[string]string{
		"UPDATE de valor":           `UPDATE contract_clauses SET value_rate = 9 WHERE id = '` + k.ID.String() + `'`,
		"UPDATE de início":          `UPDATE contract_clauses SET valid_from = DATE '2024-01-01' WHERE id = '` + k.ID.String() + `'`,
		"UPDATE de critério":        `UPDATE contract_clauses SET modality = 'x', label = 'y' WHERE id = '` + k.ID.String() + `'`,
		"UPDATE de trecho":          `UPDATE contract_clauses SET text_excerpt = 'outro' WHERE id = '` + k.ID.String() + `'`,
		"DELETE de cláusula":        `DELETE FROM contract_clauses WHERE id = '` + k.ID.String() + `'`,
		"DELETE de contrato":        `DELETE FROM contracts WHERE id = '` + contract.ID.String() + `'`,
		"UPDATE de aditivo":         `UPDATE contract_amendments SET title = 'x' WHERE id = '` + amendment.ID.String() + `'`,
		"DELETE de aditivo":         `DELETE FROM contract_amendments WHERE id = '` + amendment.ID.String() + `'`,
		"DELETE de uso de cláusula": `DELETE FROM contract_clause_usages WHERE clause_id = '` + k.ID.String() + `'`,
	}
	for name, statement := range denied {
		err := e.app.InScope(ctx, e.fx.Unrestricted(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, statement)
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s deveria ser negado por privilégio (42501): %v", name, err)
		}
	}

	// Correção e sucessão deixam a linha antiga com o mesmo conteúdo.
	fixed, err := e.svc.NewVersion(ctx, e.fx.Scope(), k.ID, VersionInput{Mode: "correct", ChangeReason: "ajuste",
		Fields: ClauseInput{ValueRate: set(Decimal("2.39")), AmendmentID: set(amendment.ID)}}, actorOf(e.fx))
	if err != nil {
		t.Fatal(err)
	}
	if fixed.AmendmentNumber == nil || *fixed.AmendmentNumber != 1 {
		t.Fatalf("nova versão deveria apontar o aditivo nº 1: %+v", fixed)
	}
	old, err := e.svc.GetClause(ctx, e.fx.Scope(), k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *old.ValueRate != "2.49000000" || old.ValidFrom != "2025-01-01" || old.ValidTo != nil ||
		old.ReplacedAt == nil || *old.ReplacedByID != fixed.ID || old.State != "replaced" {
		t.Fatalf("versão corrigida deve permanecer intacta e marcada como substituída: %+v", old)
	}
	// Versão substituída não é mais versionada nem validada.
	if _, err := e.svc.NewVersion(ctx, e.fx.Scope(), k.ID, VersionInput{Mode: "correct", ChangeReason: "de novo"}, actorOf(e.fx)); !isConflict(err) {
		t.Fatalf("versionar versão substituída deveria ser conflito: %v", err)
	}
	if _, err := e.svc.ValidateClause(ctx, e.fx.Scope(), k.ID, "validate", "", actorOf(e.fx)); !isConflict(err) {
		t.Fatalf("validar versão substituída deveria ser conflito: %v", err)
	}
	// Por padrão a lista omite a substituída; com histórico, traz as duas.
	current, _ := e.svc.ListClauses(ctx, e.fx.Scope(), contract.ID, ClauseFilter{})
	all, _ := e.svc.ListClauses(ctx, e.fx.Scope(), contract.ID, ClauseFilter{IncludeHistory: true})
	if len(current) != 1 || current[0].ID != fixed.ID || len(all) != 2 {
		t.Fatalf("listas: em vigor %d, com histórico %d", len(current), len(all))
	}
}

// Isolamento entre clientes: fora do escopo não existe.
func TestIsolationBetweenClients(t *testing.T) {
	e := newEnv(t)
	ctx := ctxT(t)
	other := dbtest.NewFixture(t, e.admin)
	mine := e.contract(e.fx, "Banco Compartilhado")
	theirs := e.contract(other, "Banco Compartilhado")
	theirClause := e.clause(other, theirs.ID, rateClause("5.00", "2025-01-01"))
	e.use(other, theirClause.ID, "achado-alheio", nil)
	theirDoc, theirVersion := e.document(other)
	theirExtraction := e.extraction(other, theirDoc, theirVersion, "confirmed")

	if _, err := e.svc.Get(ctx, e.fx.Scope(), theirs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("contrato de outro cliente deveria ser inexistente: %v", err)
	}
	if _, err := e.svc.GetClause(ctx, e.fx.Scope(), theirClause.ID); !errors.Is(err, ErrClauseNotFound) {
		t.Fatalf("cláusula de outro cliente deveria ser inexistente: %v", err)
	}
	if _, err := e.svc.NewVersion(ctx, e.fx.Scope(), theirClause.ID,
		VersionInput{Mode: "correct", ChangeReason: "invasão"}, actorOf(e.fx)); !errors.Is(err, ErrClauseNotFound) {
		t.Fatalf("versionar cláusula de outro cliente: %v", err)
	}
	if _, err := e.svc.ValidateClause(ctx, e.fx.Scope(), theirClause.ID, "validate", "", actorOf(e.fx)); !errors.Is(err, ErrClauseNotFound) {
		t.Fatalf("validar cláusula de outro cliente: %v", err)
	}
	if _, err := e.svc.Create(ctx, e.fx.Scope(), ContractInput{CompanyID: other.CompanyID, Title: "x",
		CounterpartyName: "y", CounterpartyKind: "bank", EffectiveFrom: "2025-01-01"}, actorOf(e.fx)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("criar contrato em empresa de outro cliente: %v", err)
	}
	list, _, err := e.svc.List(ctx, e.fx.Scope(), ContractFilter{})
	if err != nil || len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("lista deveria trazer só o contrato do próprio cliente (%v): %d", err, len(list))
	}
	// Filtrar pelo cliente alheio não abre nada.
	if list, _, _ = e.svc.List(ctx, e.fx.Scope(), ContractFilter{ClientID: &other.ClientID}); len(list) != 0 {
		t.Fatalf("filtro por cliente fora do escopo devolveu %d contratos", len(list))
	}

	// ClauseAt não enxerga o contrato alheio — nem pelo id, nem pela empresa, nem pelo nome.
	res := e.at(e.fx, theirs.ID, "2025-03-01")
	if res.Outcome != OutcomeNoContract || res.Clause != nil {
		t.Fatalf("ClauseAt por id de contrato alheio: %+v", res)
	}
	byName, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: other.CompanyID,
		Counterparty: CounterpartyRef{Name: "Banco Compartilhado"}, ClauseType: "fee_rate", Date: day(t, "2025-03-01")})
	if err != nil || byName.Outcome != OutcomeNoContract {
		t.Fatalf("ClauseAt por empresa alheia: %v %+v", err, byName)
	}
	// No próprio cliente a contraparte homônima resolve só o próprio contrato (sem cláusula ainda).
	own, err := e.svc.ClauseAt(ctx, e.fx.Scope(), ClauseQuery{CompanyID: e.fx.CompanyID,
		Counterparty: CounterpartyRef{Name: "Banco Compartilhado"}, ClauseType: "fee_rate", Date: day(t, "2025-03-01")})
	if err != nil || own.Outcome != OutcomeNoClause || own.Contract == nil || own.Contract.ID != mine.ID {
		t.Fatalf("ClauseAt no próprio cliente: %v %+v", err, own)
	}

	// Extração, documento e conta de outro cliente são recusados como inexistentes.
	_, err = e.svc.CreateClause(ctx, e.fx.Scope(), mine.ID,
		rateClause("1", "2025-01-01", func(in *ClauseInput) { in.ExtractionID = set(theirExtraction) }), actorOf(e.fx))
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields[0].Field != "extraction_id" || validation.Fields[0].Code != "not_found" {
		t.Fatalf("extração de outro cliente: %v", err)
	}
	_, err = e.svc.Update(ctx, e.fx.Scope(), mine.ID, ContractPatch{DocumentID: set(theirDoc),
		FinancialAccountID: set(other.AccountID)}, actorOf(e.fx))
	if !errors.As(err, &validation) || len(validation.Fields) != 2 {
		t.Fatalf("documento e conta de outro cliente: %v", err)
	}
	// Mesmo com escopo irrestrito, a FK composta impede cruzar clientes.
	_, err = e.svc.Update(ctx, e.fx.Unrestricted(), mine.ID, ContractPatch{DocumentID: set(theirDoc)}, actorOf(e.fx))
	if !errors.As(err, &validation) || validation.Fields[0].Field != "document_id" {
		t.Fatalf("documento de outro cliente com escopo irrestrito: %v", err)
	}

	// Usos: registrar sobre cláusula alheia falha; consultar não enxerga.
	err = e.app.InScope(ctx, e.fx.Scope(), func(ctx context.Context, tx pgx.Tx) error {
		return RegisterClauseUseTx(ctx, tx, ClauseUse{ClauseID: theirClause.ID, EntityType: "example_finding", EntityID: "x"})
	})
	if !errors.Is(err, ErrClauseNotFound) {
		t.Fatalf("registrar uso de cláusula alheia: %v", err)
	}
	if _, err := e.svc.ListDependents(ctx, e.fx.Scope(), theirs.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dependentes de contrato alheio: %v", err)
	}

	// HTTP: 404, não 403.
	router := newRouter(e.svc, principalFor(e.fx, allPermissions...))
	for _, path := range []string{
		"/contracts/" + theirs.ID.String(), "/contracts/" + theirs.ID.String() + "/clauses",
		"/contracts/" + theirs.ID.String() + "/amendments", "/contracts/" + theirs.ID.String() + "/dependents",
		"/contracts/" + theirs.ID.String() + "/clause-at?type=fee_rate&date=2025-03-01",
		"/clauses/" + theirClause.ID.String(), "/clauses/" + theirClause.ID.String() + "/history",
	} {
		expectStatus(t, call(t, router, "GET", path, nil), 404)
	}
	expectStatus(t, call(t, router, "POST", "/contracts/"+theirs.ID.String()+"/terminate",
		map[string]any{"terminated_at": "2025-06-30", "reason": "x"}), 404)
}

func TestHTTPContract(t *testing.T) {
	e := newEnv(t)
	full := newRouter(e.svc, principalFor(e.fx, allPermissions...))
	reader := newRouter(e.svc, principalFor(e.fx, "contracts.read"))
	writer := newRouter(e.svc, principalFor(e.fx, "contracts.read", "contracts.write"))

	// Sem autenticação e sem permissão.
	expectStatus(t, call(t, newRouter(e.svc, nil), "GET", "/contracts", nil), 401)
	expectStatus(t, call(t, newRouter(e.svc, principalFor(e.fx)), "GET", "/contracts", nil), 403)
	expectStatus(t, call(t, reader, "POST", "/contracts", map[string]any{}), 403)

	// 422 com os campos.
	res := call(t, full, "POST", "/contracts", map[string]any{"company_id": e.fx.CompanyID, "counterparty_kind": "banco",
		"effective_from": "01/01/2025", "effective_to": "x", "counterparty_tax_id": "123"})
	expectStatus(t, res, 422)
	fields := res.errorFields()
	for field, code := range map[string]string{"title": "required", "counterparty_name": "required",
		"counterparty_kind": "invalid_value", "effective_from": "invalid_date", "effective_to": "invalid_date",
		"counterparty_tax_id": "invalid_format"} {
		if fields[field] != code {
			t.Fatalf("erro de %s = %q, esperado %q (todos: %v)", field, fields[field], code, fields)
		}
	}
	expectStatus(t, call(t, full, "POST", "/contracts", `{"title":`), 400)

	res = call(t, full, "POST", "/contracts", map[string]any{"company_id": e.fx.CompanyID, "title": "Contrato de adquirência",
		"counterparty_name": "Adquirente São João S.A.", "counterparty_tax_id": "12.345.678/0001-95",
		"counterparty_kind": "acquirer", "effective_from": "2025-01-01", "effective_to": "2026-12-31",
		"financial_account_id": e.fx.AccountID})
	expectStatus(t, res, 201)
	id := res.body["id"].(string)
	if res.body["counterparty_tax_id"] != "12345678000195" || res.body["status"] != "active" ||
		res.body["effective_from"] != "2025-01-01" || res.body["document"] != nil || res.body["client_name"] == nil ||
		res.body["financial_account"].(map[string]any)["id"] != e.fx.AccountID.String() {
		t.Fatalf("contrato criado inesperado: %s", res.raw)
	}
	if n := e.count(`SELECT count(*) FROM contracts WHERE id = $1 AND counterparty_key = 'adquirentesaojoaosa'`, id); n != 1 {
		t.Fatal("counterparty_key deveria ser o nome normalizado")
	}

	// Lista: data é sempre array; filtros e busca; paginação por cursor.
	res = call(t, full, "GET", "/contracts?q=sao+joao&status=active&counterparty_kind=acquirer&company_id="+e.fx.CompanyID.String(), nil)
	expectStatus(t, res, 200)
	if data := res.body["data"].([]any); len(data) != 1 {
		t.Fatalf("busca sem acento deveria achar o contrato: %s", res.raw)
	}
	res = call(t, full, "GET", "/contracts?status=terminated", nil)
	if data, ok := res.body["data"].([]any); !ok || len(data) != 0 {
		t.Fatalf("lista vazia deve ser []: %s", res.raw)
	}
	expectStatus(t, call(t, full, "GET", "/contracts?status=x&limit=0&client_id=abc", nil), 422)
	e.contract(e.fx, "Segunda Contraparte")
	page1 := call(t, full, "GET", "/contracts?limit=1", nil)
	page := page1.body["page"].(map[string]any)
	if len(page1.body["data"].([]any)) != 1 || page["has_more"] != true || page["next_cursor"] == "" {
		t.Fatalf("primeira página inesperada: %s", page1.raw)
	}
	page2 := call(t, full, "GET", "/contracts?limit=1&cursor="+page["next_cursor"].(string), nil)
	if len(page2.body["data"].([]any)) != 1 || page2.body["page"].(map[string]any)["has_more"] != false ||
		page2.body["data"].([]any)[0].(map[string]any)["id"] == page1.body["data"].([]any)[0].(map[string]any)["id"] {
		t.Fatalf("segunda página inesperada: %s", page2.raw)
	}
	expectStatus(t, call(t, full, "GET", "/contracts?cursor=lixo", nil), 422)

	// PATCH com trilha before/after.
	res = call(t, full, "PATCH", "/contracts/"+id, map[string]any{"notes": "renovação automática", "status": "suspended"})
	expectStatus(t, res, 200)
	if res.body["notes"] != "renovação automática" || res.body["status"] != "suspended" {
		t.Fatalf("PATCH não aplicado: %s", res.raw)
	}
	if n := e.count(`SELECT count(*) FROM activity_logs WHERE action = 'contracts.updated' AND entity_id = $1
		AND before->>'status' = 'active' AND after->>'status' = 'suspended'`, id); n != 1 {
		t.Fatal("trilha do PATCH com before/after ausente")
	}
	expectStatus(t, call(t, full, "PATCH", "/contracts/"+id, map[string]any{"status": "terminated"}), 422)

	// Cláusulas: unidade × valor por campo.
	clauses := "/contracts/" + id + "/clauses"
	res = call(t, full, "POST", clauses, map[string]any{"clause_type": "fee_rate", "label": "MDR", "unit": "percent",
		"value_amount": "10.00", "valid_from": "2025-01-01"})
	expectStatus(t, res, 422)
	if f := res.errorFields(); f["value_rate"] != "required" || f["value_amount"] != "not_applicable" {
		t.Fatalf("unidade percentual sem taxa: %v", f)
	}
	res = call(t, full, "POST", clauses, map[string]any{"clause_type": "x", "label": "", "unit": "currency",
		"value_amount": "10.00", "valid_from": "2025-01-01", "installments_min": 3, "installments_max": 2})
	if f := res.errorFields(); res.status != 422 || f["clause_type"] != "invalid_value" || f["label"] != "required" ||
		f["value_currency"] != "required" || f["installments_max"] != "invalid_value" {
		t.Fatalf("validação de cláusula: %d %v", res.status, f)
	}
	res = call(t, full, "POST", clauses, map[string]any{"clause_type": "cancellation", "label": "Cancelamento", "unit": "text",
		"valid_from": "2025-01-01"})
	if res.status != 422 || res.errorFields()["terms"] != "required" {
		t.Fatalf("cláusula textual sem termos: %d %v", res.status, res.errorFields())
	}
	// Vigência fora do contrato.
	res = call(t, full, "POST", clauses, map[string]any{"clause_type": "fee_rate", "label": "MDR", "unit": "percent",
		"value_rate": "2.49", "valid_from": "2024-12-31", "valid_to": "2027-01-01"})
	if f := res.errorFields(); res.status != 422 || f["valid_from"] != "outside_contract" || f["valid_to"] != "outside_contract" {
		t.Fatalf("vigência fora do contrato: %d %v", res.status, f)
	}
	res = call(t, full, "POST", clauses, map[string]any{"clause_type": "settlement_deadline", "label": "Prazo de repasse",
		"unit": "business_days", "value_quantity": 30, "valid_from": "2025-01-01"})
	expectStatus(t, res, 201)
	clauseID := res.body["id"].(string)
	if res.body["value_quantity"] != float64(30) || res.body["value_rate"] != nil || res.body["validation_status"] != "pending" ||
		res.body["validated"] != false || res.body["version"] != float64(1) {
		t.Fatalf("cláusula de prazo inesperada: %s", res.raw)
	}

	// Validar exige contracts.validate; rejeitar exige nota.
	expectStatus(t, call(t, writer, "POST", "/clauses/"+clauseID+"/validate", map[string]any{"decision": "validate"}), 403)
	res = call(t, full, "POST", "/clauses/"+clauseID+"/validate", map[string]any{"decision": "reject"})
	if res.status != 422 || res.errorFields()["note"] != "required" {
		t.Fatalf("rejeitar sem nota: %d %v", res.status, res.errorFields())
	}
	res = call(t, full, "POST", "/clauses/"+clauseID+"/validate", map[string]any{"decision": "validate", "note": "cláusula 7.2"})
	expectStatus(t, res, 200)
	if res.body["validated"] != true || res.body["validated_by"].(map[string]any)["id"] != e.fx.UserID.String() {
		t.Fatalf("validação inesperada: %s", res.raw)
	}
	expectStatus(t, call(t, full, "POST", "/clauses/"+clauseID+"/validate", map[string]any{"decision": "validate"}), 409)

	// Nova versão: motivo obrigatório; nasce pendente; histórico com as duas.
	res = call(t, full, "POST", "/clauses/"+clauseID+"/versions", map[string]any{"mode": "supersede", "value_quantity": 2})
	if f := res.errorFields(); res.status != 422 || f["change_reason"] != "required" || f["valid_from"] != "required" {
		t.Fatalf("nova versão sem motivo e sem data: %d %v", res.status, f)
	}
	res = call(t, full, "POST", "/contracts/"+id+"/amendments", map[string]any{"title": "Aditivo 1", "effective_from": "2025-07-01"})
	expectStatus(t, res, 201)
	if res.body["number"] != float64(1) {
		t.Fatalf("numeração do aditivo: %s", res.raw)
	}
	amendmentID := res.body["id"].(string)
	res = call(t, full, "POST", "/clauses/"+clauseID+"/versions", map[string]any{"mode": "supersede",
		"change_reason": "Aditivo 1 reduz o prazo", "amendment_id": amendmentID, "value_quantity": 2, "unit": "days",
		"valid_from": "2025-07-01"})
	expectStatus(t, res, 201)
	if res.body["version"] != float64(2) || res.body["validation_status"] != "pending" || res.body["unit"] != "days" ||
		res.body["amendment_number"] != float64(1) || res.body["previous_version_id"] != clauseID {
		t.Fatalf("nova versão inesperada: %s", res.raw)
	}
	res = call(t, full, "GET", "/clauses/"+clauseID+"/history", nil)
	if data := res.body["data"].([]any); len(data) != 2 || data[0].(map[string]any)["valid_to"] != "2025-06-30" {
		t.Fatalf("histórico inesperado: %s", res.raw)
	}
	res = call(t, full, "GET", "/contracts/"+id+"/amendments", nil)
	if data := res.body["data"].([]any); len(data) != 1 {
		t.Fatalf("aditivos: %s", res.raw)
	}

	// Cláusula vigente em data, pelas duas rotas.
	res = call(t, full, "GET", "/contracts/"+id+"/clause-at?type=settlement_deadline&date=2025-06-30", nil)
	expectStatus(t, res, 200)
	if res.body["outcome"] != "found" || res.body["clause"].(map[string]any)["id"] != clauseID || res.body["date"] != "2025-06-30" {
		t.Fatalf("clause-at na véspera: %s", res.raw)
	}
	res = call(t, full, "GET", "/contracts/"+id+"/clause-at?type=settlement_deadline&date=2025-07-01&only_validated=true", nil)
	if res.body["outcome"] != "clause_not_validated" || res.body["clause"] != nil || len(res.body["candidates"].([]any)) != 1 {
		t.Fatalf("clause-at exigindo validação: %s", res.raw)
	}
	res = call(t, full, "GET", "/contracts/clause-at?company_id="+e.fx.CompanyID.String()+
		"&counterparty_tax_id=12345678000195&type=settlement_deadline&date=2027-01-01", nil)
	if res.body["outcome"] != "contract_not_in_force" || res.body["clause"] != nil || res.body["reason"] == "" {
		t.Fatalf("clause-at fora da vigência do contrato: %s", res.raw)
	}
	res = call(t, full, "GET", "/contracts/clause-at?type=nada&date=ontem", nil)
	if f := res.errorFields(); res.status != 422 || f["type"] != "invalid_value" || f["date"] != "invalid_date" ||
		f["company_id"] != "required" || f["counterparty_tax_id"] != "required" {
		t.Fatalf("clause-at inválido: %d %v", res.status, f)
	}

	// Dependentes e encerramento.
	res = call(t, full, "GET", "/contracts/"+id+"/dependents?stale=true", nil)
	if data, ok := res.body["data"].([]any); res.status != 200 || !ok || len(data) != 0 {
		t.Fatalf("dependentes vazios devem ser []: %s", res.raw)
	}
	res = call(t, full, "POST", "/contracts/"+id+"/terminate", map[string]any{"terminated_at": "2024-01-01", "reason": "x"})
	if res.status != 422 || res.errorFields()["terminated_at"] != "before_effective_from" {
		t.Fatalf("encerramento anterior ao início: %d %v", res.status, res.errorFields())
	}
	res = call(t, full, "POST", "/contracts/"+id+"/terminate", map[string]any{"terminated_at": "2025-12-31", "reason": "distrato"})
	expectStatus(t, res, 200)
	if res.body["status"] != "terminated" || res.body["effective_to"] != "2025-12-31" {
		t.Fatalf("encerramento inesperado: %s", res.raw)
	}
	expectStatus(t, call(t, full, "POST", "/contracts/"+id+"/amendments",
		map[string]any{"title": "tardio", "effective_from": "2025-08-01"}), 409)
	expectStatus(t, call(t, full, "GET", "/contracts/"+id, nil), 200)
	expectStatus(t, call(t, full, "GET", "/contracts/não-é-uuid", nil), 400)
	expectStatus(t, call(t, full, "GET", "/contracts/"+uuid.NewString(), nil), 404)
}

func TestPureHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"Adquirente São João S.A.": "adquirentesaojoaosa",
		"  BANCO  Itaú-Unibanco ":  "bancoitauunibanco",
		"---":                      "",
	} {
		if got := CounterpartyKey(in); got != want {
			t.Fatalf("CounterpartyKey(%q) = %q, esperado %q", in, got, want)
		}
	}
	for in, ok := range map[string]bool{"2.49": true, "0": true, "9999.99999999": true, "10000": false,
		"2.123456789": false, "-1": false, "1e2": false, "": false, "abc": false, "1,5": false} {
		if _, got := parseDecimal(in, 4, 8); got != ok {
			t.Fatalf("parseDecimal(%q) = %v, esperado %v", in, got, ok)
		}
	}
	var d Decimal
	if err := json.Unmarshal([]byte(`0.10000000000000000001`), &d); err != nil || d != "0.10000000000000000001" {
		t.Fatalf("Decimal deveria preservar o literal: %q %v", d, err)
	}
	k := Clause{Modality: "credito", InstallmentsMin: ptr(2)}
	if _, ok := specificity(k, Criteria{Modality: "credito"}); ok {
		t.Fatal("cláusula com faixa de parcelas não casa fato sem parcelas informadas")
	}
	if score, ok := specificity(k, Criteria{Modality: "credito", Installments: ptr(12)}); !ok || score != 2 {
		t.Fatalf("faixa aberta acima: %d %v", score, ok)
	}
}
