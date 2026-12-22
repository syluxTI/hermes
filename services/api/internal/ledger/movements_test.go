package ledger

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

func (e *env) allMovements(query string, limit int) []Movement {
	e.t.Helper()
	filter, errs := MovementFilterFromQuery(mustQuery(e.t, query))
	if len(errs) > 0 {
		e.t.Fatalf("filtro %q inválido: %v", query, errs)
	}
	var out []Movement
	seen := map[uuid.UUID]bool{}
	cursor := ""
	for page := 0; page < 1000; page++ {
		items, info, err := e.repo.ListMovements(ctxT(e.t), e.fx.Scope(), filter, limit, cursor)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, item := range items {
			if seen[item.ID] {
				e.t.Fatalf("movimentação %s repetida", item.ID)
			}
			seen[item.ID] = true
			out = append(out, item)
		}
		if !info.HasMore {
			return out
		}
		cursor = info.NextCursor
	}
	e.t.Fatal("paginação não terminou")
	return nil
}

func TestMovementsFiltersPaginationAndSummary(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	foreign := e.seedMovement(other, movementSeed{})

	ing := e.seedIngestion(e.fx, "extrato-dez.ofx")
	statement := e.seedStatement(e.fx, strp("2026-12-01"), strp("2026-12-31"), nil, nil, 0)
	linkedTx := e.seedTx(e.fx, txSeed{})
	account2 := e.insert(`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name)
		VALUES ($1, $2, 'bank_account', 'Segunda Conta', 'Banco Teste') RETURNING id`, e.fx.ClientID, e.fx.CompanyID)

	ids := map[string]uuid.UUID{
		"base":      e.seedMovement(e.fx, movementSeed{Ingestion: &ing}),
		"statement": e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &statement}),
		"linked":    e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Transaction: &linkedTx}),
		"out":       e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Direction: "outflow", Amount: "0.1"}),
		"out2":      e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Direction: "outflow", Amount: "0.1"}),
		"out3":      e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Direction: "outflow", Amount: "0.1"}),
		"big":       e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Amount: "99999999999999.999999"}),
		"usd":       e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Currency: "USD", Amount: "3"}),
		"desc":      e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Description: "PIX RECEBIDO João"}),
		"doc":       e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Document: strp("DOC-778899")}),
		"party":     e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Counterparty: strp("Padaria Central")}),
		"account2":  e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Account: account2}),
		"edge_nov":  e.seedMovement(e.fx, movementSeed{Ingestion: &ing, OccurredAt: time.Date(2026, 12, 1, 2, 59, 59, 0, time.UTC)}),
		"edge_dec":  e.seedMovement(e.fx, movementSeed{Ingestion: &ing, OccurredAt: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}),
		"other_ing": e.seedMovement(e.fx, movementSeed{}),
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"client_id=" + other.ClientID.String(), nil},
		{"bank_statement_id=" + statement.String(), []string{"statement"}},
		{"financial_account_id=" + account2.String(), []string{"account2"}},
		{"linked=true", []string{"linked"}},
		{"direction=outflow", []string{"out", "out2", "out3"}},
		{"min_amount=1000", []string{"big"}},
		{"max_amount=0.1", []string{"out", "out2", "out3"}},
		{"q=pix recebido", []string{"desc"}},
		{"q=778899", []string{"doc"}},
		{"q=padaria", []string{"party"}},
		{"date_to=2026-11-30", []string{"edge_nov"}},
		{"date_from=2026-12-01&date_to=2026-12-01", []string{"edge_dec"}},
		{"date_from=2026-12-01T02:59:59Z&date_to=2026-12-01T03:00:00Z", []string{"edge_nov"}},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			got := e.allMovements(tc.query, 2)
			if len(got) != len(tc.want) {
				t.Fatalf("listou %d; esperado %d", len(got), len(tc.want))
			}
			have := map[uuid.UUID]bool{}
			for _, m := range got {
				have[m.ID] = true
			}
			for _, name := range tc.want {
				if !have[ids[name]] {
					t.Fatalf("movimentação %q ausente", name)
				}
			}
		})
	}

	t.Run("percurso completo sem repetição nem lacuna, com empates", func(t *testing.T) {
		got := e.allMovements("", 4)
		if len(got) != len(ids) {
			t.Fatalf("percorreu %d; esperado %d", len(got), len(ids))
		}
		for i := 1; i < len(got); i++ {
			prev, cur := got[i-1], got[i]
			if cur.OccurredAt.After(prev.OccurredAt) ||
				(cur.OccurredAt.Equal(prev.OccurredAt) && compareUUID(cur.ID, prev.ID) > 0) {
				t.Fatal("movimentações fora de ordem")
			}
		}
		if got := e.allMovements("ingestion_id="+ing.String()+"&linked=false", 3); len(got) != len(ids)-2 {
			t.Fatalf("ingestion_id + linked=false: %d", len(got))
		}
	})

	t.Run("resumo por moeda e sentido", func(t *testing.T) {
		filter, _ := MovementFilterFromQuery(mustQuery(t, "direction=outflow"))
		summary, err := e.repo.SummarizeMovements(ctx, e.fx.Scope(), filter)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Count != 3 || len(summary.Totals) != 1 || summary.Totals[0].Inflow != nil ||
			summary.Totals[0].Outflow.Amount != "0.300000" {
			t.Fatalf("três saídas de 0.1 devem somar 0.300000: %+v", summary)
		}
		all, err := e.repo.SummarizeMovements(ctx, e.fx.Scope(), MovementFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if all.Count != int64(len(ids)) || len(all.Totals) != 2 || all.Totals[0].Currency != "BRL" ||
			all.Totals[1].Currency != "USD" || all.Totals[1].Inflow.Amount != "3.000000" {
			t.Fatalf("resumo geral: %+v", all)
		}
		// 10 entradas de 10 + a de borda.
		if all.Totals[0].Inflow.Count != 11 || all.Totals[0].Inflow.Amount != "100000000000099.999999" {
			t.Fatalf("entradas BRL: %+v", all.Totals[0].Inflow)
		}
		none, err := e.repo.SummarizeMovements(ctx, e.fx.Scope(), MovementFilter{ClientID: &other.ClientID})
		if err != nil {
			t.Fatal(err)
		}
		if none.Count != 0 || len(none.Totals) != 0 || none.Totals == nil {
			t.Fatalf("resumo sem registros: %+v", none)
		}
	})

	t.Run("detalhe, prova e isolamento", func(t *testing.T) {
		m, err := e.repo.GetMovement(ctx, e.fx.Scope(), ids["big"])
		if err != nil {
			t.Fatal(err)
		}
		if m.Amount != "99999999999999.999999" || m.BalanceAfter != nil || m.Company.LegalName == "" ||
			m.FinancialAccount == nil || m.FinancialAccount.ID != e.fx.AccountID {
			t.Fatalf("detalhe: %+v", m)
		}
		source, err := e.repo.MovementSource(ctx, e.fx.Scope(), ids["big"])
		if err != nil {
			t.Fatal(err)
		}
		if source.Integrity != IntegrityVerified || source.Ingestion == nil || source.Ingestion.ID != ing ||
			source.Ingestion.RowNumber != nil {
			t.Fatalf("prova da movimentação: %+v", source)
		}
		if _, err := e.repo.GetMovement(ctx, e.fx.Scope(), foreign); !errors.Is(err, ErrNotFound) {
			t.Fatalf("movimentação alheia lida: %v", err)
		}
		if _, err := e.repo.MovementSource(ctx, e.fx.Scope(), foreign); !errors.Is(err, ErrNotFound) {
			t.Fatalf("prova alheia lida: %v", err)
		}
	})

	t.Run("filtros inválidos", func(t *testing.T) {
		_, errs := MovementFilterFromQuery(mustQuery(t,
			"client_id=x&direction=up&date_from=ontem&min_amount=-1&linked=talvez&bank_statement_id=1"))
		got := map[string]string{}
		for _, e := range errs {
			got[e.Field] = e.Code
		}
		want := map[string]string{"client_id": "invalid_uuid", "direction": "invalid_value", "date_from": "invalid_date",
			"min_amount": "invalid_amount", "linked": "invalid_value", "bank_statement_id": "invalid_uuid"}
		for field, code := range want {
			if got[field] != code {
				t.Fatalf("%s: %q; esperado %q", field, got[field], code)
			}
		}
		f, _ := MovementFilterFromQuery(mustQuery(t, "date_from=2026-12-01&date_to=2026-12-31&linked=false&direction=inflow"))
		canonical := f.Canonical()
		if canonical["date_from"] != "2026-12-01" || canonical["date_to"] != "2026-12-31" || canonical["linked"] != false || len(canonical) != 4 {
			t.Fatalf("filtros canônicos: %v", canonical)
		}
	})
}

func TestBankStatementBalanceCheck(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	ing := e.seedIngestion(e.fx, "extrato.ofx")

	fill := func(statement uuid.UUID) {
		e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &statement, Amount: "0.1"})
		e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &statement, Amount: "0.1"})
		e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &statement, Amount: "0.1"})
		e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &statement, Direction: "outflow", Amount: "1000.25"})
	}

	// −500 + 0,3 − 1000,25 = −1499,95
	consistent := e.seedStatement(e.fx, strp("2026-11-01"), strp("2026-11-30"), strp("-500"), strp("-1499.95"), 4)
	fill(consistent)
	divergent := e.seedStatement(e.fx, strp("2026-10-01"), strp("2026-10-31"), strp("-500"), strp("-1499.949999"), 9)
	fill(divergent)
	noOpening := e.seedStatement(e.fx, strp("2026-09-01"), strp("2026-09-30"), nil, strp("10"), 0)
	noBalances := e.seedStatement(e.fx, nil, nil, nil, nil, 0)
	empty := e.seedStatement(e.fx, strp("2026-08-01"), strp("2026-08-31"), strp("42.5"), strp("42.5"), 0)
	mixed := e.seedStatement(e.fx, strp("2026-07-01"), strp("2026-07-31"), strp("0"), strp("10"), 2)
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &mixed, Amount: "10"})
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Statement: &mixed, Amount: "10", Currency: "USD"})
	foreign := e.seedStatement(other, strp("2026-11-01"), strp("2026-11-30"), strp("1"), strp("1"), 0)

	get := func(id uuid.UUID) *BankStatementDetail {
		t.Helper()
		detail, err := e.repo.GetStatement(ctx, e.fx.Scope(), id)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}

	d := get(consistent)
	if d.Movements.Count != 4 || d.Movements.InflowCount != 3 || *d.Movements.InflowAmount != "0.300000" ||
		d.Movements.OutflowCount != 1 || *d.Movements.OutflowAmount != "1000.250000" || !d.Movements.MatchesDeclared {
		t.Fatalf("resumo das movimentações: %+v", d.Movements)
	}
	if d.BalanceCheck.Status != BalanceConsistent || *d.BalanceCheck.ExpectedClosing != "-1499.950000" ||
		*d.BalanceCheck.InformedClosing != "-1499.950000" || *d.BalanceCheck.Difference != "0.000000" {
		t.Fatalf("conferência consistente: %+v", d.BalanceCheck)
	}
	if *d.OpeningBalance != "-500.000000" || *d.PeriodStart != "2026-11-01" || d.FinancialAccount == nil {
		t.Fatalf("extrato: %+v", d.BankStatement)
	}

	d = get(divergent)
	if d.BalanceCheck.Status != BalanceDivergent || *d.BalanceCheck.Difference != "0.000001" ||
		*d.BalanceCheck.ExpectedClosing != "-1499.950000" || d.BalanceCheck.Reason == nil || d.Movements.MatchesDeclared {
		t.Fatalf("conferência divergente: %+v / %+v", d.BalanceCheck, d.Movements)
	}

	d = get(noOpening)
	if d.BalanceCheck.Status != BalanceUnavailable || d.BalanceCheck.ExpectedClosing != nil || d.BalanceCheck.Difference != nil ||
		d.BalanceCheck.Reason == nil || *d.BalanceCheck.InformedClosing != "10.000000" || d.OpeningBalance != nil {
		t.Fatalf("sem saldo inicial: %+v", d.BalanceCheck)
	}
	d = get(noBalances)
	if d.BalanceCheck.Status != BalanceUnavailable || d.BalanceCheck.InformedClosing != nil || d.PeriodStart != nil ||
		d.Movements.InflowAmount != nil || d.Movements.OutflowAmount != nil {
		t.Fatalf("sem saldos: %+v / %+v", d.BalanceCheck, d.Movements)
	}
	d = get(empty)
	if d.BalanceCheck.Status != BalanceConsistent || *d.BalanceCheck.ExpectedClosing != "42.500000" || d.Movements.Count != 0 {
		t.Fatalf("extrato sem movimentações e saldos iguais: %+v", d.BalanceCheck)
	}
	d = get(mixed)
	if d.BalanceCheck.Status != BalanceUnavailable || d.Movements.OtherCurrencyCount != 1 || *d.Movements.InflowAmount != "10.000000" {
		t.Fatalf("moedas misturadas não podem ser somadas: %+v / %+v", d.BalanceCheck, d.Movements)
	}

	if _, err := e.repo.GetStatement(ctx, e.fx.Scope(), foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("extrato alheio lido: %v", err)
	}

	// Listagem: período mais recente primeiro, extrato sem período por último, sem repetição.
	list := func(query string, limit int) []BankStatement {
		t.Helper()
		filter, errs := StatementFilterFromQuery(mustQuery(t, query))
		if len(errs) > 0 {
			t.Fatalf("filtro inválido: %v", errs)
		}
		var out []BankStatement
		seen := map[uuid.UUID]bool{}
		cursor := ""
		for {
			items, page, err := e.repo.ListStatements(ctx, e.fx.Scope(), filter, limit, cursor)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if seen[item.ID] {
					t.Fatalf("extrato %s repetido", item.ID)
				}
				seen[item.ID] = true
				out = append(out, item)
			}
			if !page.HasMore {
				return out
			}
			cursor = page.NextCursor
		}
	}
	all := list("", 2)
	if len(all) != 6 || all[0].ID != consistent || all[5].ID != noBalances {
		t.Fatalf("listagem de extratos: %d itens", len(all))
	}
	if got := list("date_from=2026-10-15&date_to=2026-11-10", 50); len(got) != 2 {
		t.Fatalf("período cruzando dois extratos: %d", len(got))
	}
	if got := list("financial_account_id="+other.AccountID.String(), 50); len(got) != 0 {
		t.Fatalf("conta alheia: %d", len(got))
	}
	if _, errs := StatementFilterFromQuery(mustQuery(t, "date_from=2026-12-31&date_to=2026-12-01")); len(errs) != 1 {
		t.Fatalf("período invertido aceito: %v", errs)
	}
}

func TestPaymentFeesListAndSummary(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	e.seedFee(other, e.seedTx(other, txSeed{}), "mdr", "9", "BRL", nil, "none")

	ing := e.seedIngestion(e.fx, "vendas.csv")
	dec := e.seedTx(e.fx, txSeed{Ingestion: &ing})
	nov := e.seedTx(e.fx, txSeed{Ingestion: &ing, OccurredAt: time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)})
	usd := e.seedTx(e.fx, txSeed{Ingestion: &ing, Currency: "USD"})
	gone := e.seedTx(e.fx, txSeed{Ingestion: &ing, Deleted: true})
	e.seedFee(e.fx, dec, "mdr", "0.1", "BRL", nil, "none")
	e.seedFee(e.fx, nov, "mdr", "0.1", "BRL", nil, "none")
	withBasis := e.seedFee(e.fx, dec, "anticipation", "0.1", "BRL", strp("0.09"), "contract")
	e.seedFee(e.fx, nov, "gateway", "2", "BRL", strp("2"), "fee_table")
	e.seedFee(e.fx, usd, "mdr", "1", "USD", nil, "none")
	e.seedFee(e.fx, gone, "mdr", "500", "BRL", nil, "none")

	list := func(query string, limit int) []PaymentFeeItem {
		t.Helper()
		filter, errs := FeeFilterFromQuery(mustQuery(t, query))
		if len(errs) > 0 {
			t.Fatalf("filtro inválido: %v", errs)
		}
		var out []PaymentFeeItem
		seen := map[uuid.UUID]bool{}
		cursor := ""
		for {
			items, page, err := e.repo.ListPaymentFees(ctx, e.fx.Scope(), filter, limit, cursor)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if seen[item.ID] {
					t.Fatalf("taxa %s repetida", item.ID)
				}
				seen[item.ID] = true
				out = append(out, item)
			}
			if !page.HasMore {
				return out
			}
			cursor = page.NextCursor
		}
	}

	if got := list("", 2); len(got) != 5 {
		t.Fatalf("taxas visíveis: %d; esperado 5 (a de transação excluída e a alheia ficam fora)", len(got))
	}
	without := list("has_expected=false", 50)
	if len(without) != 3 {
		t.Fatalf("sem base documental: %d", len(without))
	}
	for _, fee := range without {
		if fee.ExpectedAmount != nil || fee.ExpectedSource != "none" {
			t.Fatalf("taxa sem base com valor esperado: %+v", fee)
		}
	}
	with := list("has_expected=true&fee_type=anticipation", 50)
	if len(with) != 1 || with[0].ID != withBasis || *with[0].ExpectedAmount != "0.090000" || with[0].ChargedAmount != "0.100000" {
		t.Fatalf("com base documental: %+v", with)
	}
	if got := list("transaction_id="+nov.String(), 50); len(got) != 2 {
		t.Fatalf("por transação: %d", len(got))
	}
	if got := list("date_from=2026-11-01&date_to=2026-11-30", 50); len(got) != 2 {
		t.Fatalf("período pela data da transação: %d", len(got))
	}
	if got := list("client_id="+other.ClientID.String(), 50); len(got) != 0 {
		t.Fatalf("taxas alheias: %d", len(got))
	}

	summary, err := e.repo.SummarizePaymentFees(ctx, e.fx.Scope(), FeeFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Count != 5 || summary.WithoutBasisCount != 3 || len(summary.Totals) != 4 {
		t.Fatalf("resumo: %+v", summary)
	}
	byKey := map[string]FeeTotals{}
	for _, total := range summary.Totals {
		byKey[total.Currency+"/"+total.FeeType] = total
	}
	if mdr := byKey["BRL/mdr"]; mdr.Count != 2 || mdr.ChargedAmount != "0.200000" || mdr.WithoutBasisCount != 2 {
		t.Fatalf("BRL/mdr: %+v", mdr)
	}
	if ant := byKey["BRL/anticipation"]; ant.Count != 1 || ant.ChargedAmount != "0.100000" || ant.WithoutBasisCount != 0 {
		t.Fatalf("BRL/anticipation: %+v", ant)
	}
	if usdMdr := byKey["USD/mdr"]; usdMdr.Count != 1 || usdMdr.ChargedAmount != "1.000000" {
		t.Fatalf("USD/mdr não pode ser somado ao BRL: %+v", usdMdr)
	}
	none, err := e.repo.SummarizePaymentFees(ctx, e.fx.Scope(), FeeFilter{ClientID: &other.ClientID})
	if err != nil {
		t.Fatal(err)
	}
	if none.Count != 0 || none.Totals == nil || len(none.Totals) != 0 {
		t.Fatalf("resumo vazio: %+v", none)
	}
}

func TestBalanceHistoryUsesOnlyRealData(t *testing.T) {
	e := newEnv(t)
	other := dbtest.NewFixture(t, e.admin)
	ctx := ctxT(t)
	day := BalanceHistoryParams{Granularity: "day"}

	// Conta sem nenhuma fonte de saldo: série vazia com o motivo.
	history, err := e.repo.BalanceHistory(ctx, e.fx.Scope(), e.fx.AccountID, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Data) != 0 || history.Data == nil || history.Meta.DataCompleteness.Status != "unavailable" ||
		history.Meta.DataCompleteness.Reason == nil || history.Meta.Currency != "BRL" {
		t.Fatalf("conta sem saldo: %+v", history)
	}

	ing := e.seedIngestion(e.fx, "extrato.ofx")
	// Movimentações sem saldo informado não geram ponto.
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Amount: "50", OccurredAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)})
	history, _ = e.repo.BalanceHistory(ctx, e.fx.Scope(), e.fx.AccountID, day)
	if len(history.Data) != 0 || history.Meta.DataCompleteness.Status != "unavailable" {
		t.Fatalf("saldo não pode ser reconstruído sem saldo inicial: %+v", history)
	}

	// Dois lançamentos no mesmo dia civil (fuso da instância): vale o último.
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, BalanceAfter: strp("100.10"), OccurredAt: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)})
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, BalanceAfter: strp("-20.5"), OccurredAt: time.Date(2026, 12, 6, 2, 30, 0, 0, time.UTC)})
	// 03:00 UTC já é dia 6 no fuso da instância.
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, BalanceAfter: strp("7"), OccurredAt: time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)})
	// Outra moeda não entra na série da conta.
	e.seedMovement(e.fx, movementSeed{Ingestion: &ing, Currency: "USD", BalanceAfter: strp("999"), OccurredAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)})
	// Extrato de novembro: abertura vira o fechamento de 31/10; fechamento em 30/11.
	e.seedStatement(e.fx, strp("2026-11-01"), strp("2026-11-30"), strp("10"), strp("30.000001"), 0)
	// Extrato cujo fechamento cai em dia que já tem saldo de movimentação: a movimentação prevalece.
	e.seedStatement(e.fx, strp("2026-12-01"), strp("2026-12-06"), nil, strp("8"), 0)

	history, err = e.repo.BalanceHistory(ctx, e.fx.Scope(), e.fx.AccountID, day)
	if err != nil {
		t.Fatal(err)
	}
	type point struct{ date, balance, source string }
	want := []point{
		{"2026-10-31", "10.000000", BalanceSourceStatementOpening},
		{"2026-11-30", "30.000001", BalanceSourceStatementClosing},
		{"2026-12-05", "-20.500000", BalanceSourceMovement},
		{"2026-12-06", "7.000000", BalanceSourceMovement},
	}
	if len(history.Data) != len(want) || history.Meta.DataCompleteness.Status != "informed" {
		t.Fatalf("série: %+v (%s)", history.Data, history.Meta.DataCompleteness.Status)
	}
	for i, w := range want {
		got := history.Data[i]
		if got.Date != w.date || got.Balance != w.balance || got.Source != w.source || got.Currency != "BRL" {
			t.Fatalf("ponto %d: %+v; esperado %+v", i, got, w)
		}
	}
	if history.Data[2].AsOf == nil || history.Data[0].AsOf != nil {
		t.Fatalf("as_of: %v / %v", history.Data[2].AsOf, history.Data[0].AsOf)
	}

	monthly, err := e.repo.BalanceHistory(ctx, e.fx.Scope(), e.fx.AccountID,
		BalanceHistoryParams{Granularity: "month", DateFrom: "2026-11-01", DateTo: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if len(monthly.Data) != 2 || monthly.Data[0].Date != "2026-11-30" || monthly.Data[1].Date != "2026-12-06" ||
		monthly.Data[1].Balance != "7.000000" || *monthly.Meta.DateFrom != "2026-11-01" {
		t.Fatalf("série mensal: %+v", monthly.Data)
	}
	outside, _ := e.repo.BalanceHistory(ctx, e.fx.Scope(), e.fx.AccountID,
		BalanceHistoryParams{Granularity: "day", DateFrom: "2027-01-01"})
	if len(outside.Data) != 0 || outside.Meta.DataCompleteness.Status != "unavailable" {
		t.Fatalf("período sem saldo: %+v", outside)
	}

	if _, err := e.repo.BalanceHistory(ctx, e.fx.Scope(), other.AccountID, day); !errors.Is(err, ErrNotFound) {
		t.Fatalf("conta alheia: %v", err)
	}

	// Série calculada: só com saldo inicial cadastrado e nenhuma fonte de saldo informado.
	computedAccount := e.insert(`INSERT INTO financial_accounts (client_id, company_id, kind, display_name, institution_name,
			opening_balance, opening_balance_date)
		VALUES ($1, $2, 'bank_account', 'Conta com saldo inicial', 'Banco Teste', 1000, '2026-12-01') RETURNING id`,
		e.fx.ClientID, e.fx.CompanyID)
	empty, err := e.repo.BalanceHistory(ctx, e.fx.Scope(), computedAccount, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Data) != 0 || empty.Meta.DataCompleteness.Status != "unavailable" {
		t.Fatalf("saldo inicial sem movimentações: %+v", empty)
	}
	for _, m := range []movementSeed{
		{Amount: "0.1", OccurredAt: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)},
		{Amount: "0.1", OccurredAt: time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC)},
		{Amount: "0.1", OccurredAt: time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)},
		{Direction: "outflow", Amount: "1500", OccurredAt: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)},
		// Anterior à data do saldo inicial: já está contida nele.
		{Amount: "777", OccurredAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)},
	} {
		m.Ingestion = &ing
		m.Account = computedAccount
		e.seedMovement(e.fx, m)
	}
	computed, err := e.repo.BalanceHistory(ctx, e.fx.Scope(), computedAccount, day)
	if err != nil {
		t.Fatal(err)
	}
	if computed.Meta.DataCompleteness.Status != "computed" || len(computed.Data) != 2 ||
		computed.Data[0].Date != "2026-12-02" || computed.Data[0].Balance != "1000.300000" ||
		computed.Data[1].Date != "2026-12-04" || computed.Data[1].Balance != "-499.700000" ||
		computed.Data[0].Source != BalanceSourceComputed {
		t.Fatalf("série calculada: %+v (%s)", computed.Data, computed.Meta.DataCompleteness.Status)
	}

	if _, errs := BalanceHistoryParamsFromQuery(mustQuery(t, "granularity=week&date_from=x")); len(errs) != 2 {
		t.Fatalf("parâmetros inválidos aceitos: %v", errs)
	}
}
