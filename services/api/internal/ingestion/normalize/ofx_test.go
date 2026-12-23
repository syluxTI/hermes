package normalize

import (
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func TestEntryCreditoEDebito(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	statement := parsed.Statement{BankID: "001", AccountID: "12345", Currency: "BRL"}

	credit := parsed.StatementEntry{
		FITID: " 2026121500001 ", Type: "credit", PostedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, brt),
		Amount: "1234.56", Name: "PIX RECEBIDO", Memo: "JOAO DA SILVA", CheckNum: "000123", RefNum: "REF9",
		Raw: map[string]string{"DTPOSTED": "20261215000000[-3:BRT]"},
	}
	// A conta de destino aceita ser informada em qualquer caixa.
	opts := Options{Target: model.TargetTransactions, Now: testNow, AccountCurrency: "brl"}
	got, issues := Entry(statement, credit, opts)
	expectNoIssues(t, "crédito", issues)
	if got.Target != model.TargetBankStatement {
		t.Errorf("o destino do OFX é sempre bank_statement: %q", got.Target)
	}
	if got.Direction != DirectionInflow || got.Amount != "1234.560000" || got.Currency != "BRL" {
		t.Errorf("crédito: %+v", got)
	}
	if got.OccurredAt != "2026-12-15T03:00:00Z" || got.CompetenceDate != "2026-12-15" {
		t.Errorf("datas: %q %q", got.OccurredAt, got.CompetenceDate)
	}
	if got.MovementType != "CREDIT" || got.Description != "PIX RECEBIDO - JOAO DA SILVA" {
		t.Errorf("tipo e descrição: %q %q", got.MovementType, got.Description)
	}
	if str(got.ExternalID) != "2026121500001" || str(got.DocumentNumber) != "000123" {
		t.Errorf("identificadores: %q %q", str(got.ExternalID), str(got.DocumentNumber))
	}
	if got.BalanceAfter != nil || got.Kind != "" || got.Status != "" || got.NetAmount != nil {
		t.Errorf("campos que o OFX não informa: %+v", got)
	}

	debit := parsed.StatementEntry{
		FITID: "2", Type: "DEBIT", PostedAt: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Amount: "-99999999999999.999999", Memo: "TARIFA", RefNum: "REF9",
	}
	got, issues = Entry(statement, debit, opts)
	expectNoIssues(t, "débito", issues)
	if got.Direction != DirectionOutflow || got.Amount != "99999999999999.999999" || got.Description != "TARIFA" {
		t.Errorf("débito: %+v", got)
	}
	if str(got.DocumentNumber) != "REF9" || got.CompetenceDate != "2026-12-15" {
		t.Errorf("REFNUM e data: %q %q", str(got.DocumentNumber), got.CompetenceDate)
	}
}

func TestEntryDataCivilComoEscrita(t *testing.T) {
	statement := parsed.Statement{Currency: "BRL"}
	// O leitor entregou o instante em UTC, mas o arquivo dizia 15/12 às 23:30 no fuso −3.
	entry := parsed.StatementEntry{
		PostedAt: time.Date(2026, 12, 16, 2, 30, 0, 0, time.UTC), Amount: "10.00",
		Raw: map[string]string{"dtposted": "20261215233000[-3:BRT]"},
	}
	got, issues := Entry(statement, entry, Options{Now: testNow})
	expectNoIssues(t, "data civil", issues)
	if got.OccurredAt != "2026-12-16T02:30:00Z" || got.CompetenceDate != "2026-12-15" {
		t.Errorf("datas: %q %q", got.OccurredAt, got.CompetenceDate)
	}
	if got.ExternalID != nil || got.DocumentNumber != nil || got.Description != "" || got.MovementType != "" {
		t.Errorf("campos ausentes ficam vazios: %+v", got)
	}
}

func TestEntryProblemas(t *testing.T) {
	posted := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		currency string
		account  string
		entry    parsed.StatementEntry
		code     string
		severity model.Severity
		field    model.Field
	}{
		{"valor vazio", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "  "}, model.CodeRequired, model.SeverityError, model.FieldAmount},
		{"valor com vírgula", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "1234,56"}, model.CodeInvalidAmount, model.SeverityError, model.FieldAmount},
		{"valor com milhar", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "1,234.56"}, model.CodeInvalidAmount, model.SeverityError, model.FieldAmount},
		{"valor em texto", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "abc"}, model.CodeInvalidAmount, model.SeverityError, model.FieldAmount},
		{"notação científica", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "1E3"}, model.CodeInvalidAmount, model.SeverityError, model.FieldAmount},
		{"sete casas", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "0.0000001"}, model.CodeTooManyDecimals, model.SeverityError, model.FieldAmount},
		{"fora da faixa", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "100000000000000"}, model.CodeOutOfRange, model.SeverityError, model.FieldAmount},
		{"valor zero", "BRL", "", parsed.StatementEntry{PostedAt: posted, Amount: "0.00"}, model.CodeZeroAmount, model.SeverityWarning, model.FieldAmount},
		{"data zero", "BRL", "", parsed.StatementEntry{Amount: "10.00"}, model.CodeRequired, model.SeverityError, model.FieldOccurredAt},
		{"data anterior a 1990", "BRL", "", parsed.StatementEntry{PostedAt: time.Date(1989, 12, 31, 0, 0, 0, 0, time.UTC), Amount: "10.00"}, model.CodeInvalidDate, model.SeverityError, model.FieldOccurredAt},
		{"data futura", "BRL", "", parsed.StatementEntry{PostedAt: time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC), Amount: "10.00"}, model.CodeFutureDate, model.SeverityWarning, model.FieldOccurredAt},
		{"moeda diverge da conta", "USD", "BRL", parsed.StatementEntry{PostedAt: posted, Amount: "10.00"}, model.CodeCurrencyMismatch, model.SeverityError, model.FieldCurrency},
		{"moeda inválida", "REAIS1", "", parsed.StatementEntry{PostedAt: posted, Amount: "10.00"}, model.CodeInvalidCurrency, model.SeverityError, model.FieldCurrency},
	}
	for _, c := range cases {
		got, issues := Entry(parsed.Statement{Currency: c.currency}, c.entry, Options{Now: testNow, AccountCurrency: c.account})
		expectIssue(t, c.name, issues, c.code, c.severity, c.field)
		if len(issues) != 1 {
			t.Errorf("%s: esperado um único problema, obtidos %+v", c.name, issues)
		}
		if c.severity == model.SeverityError {
			switch c.field {
			case model.FieldAmount:
				if got.Amount != "" || got.Direction != "" {
					t.Errorf("%s: valor inválido não pode ser gravado: %+v", c.name, got)
				}
			case model.FieldOccurredAt:
				if got.OccurredAt != "" || got.CompetenceDate != "" {
					t.Errorf("%s: data inválida não pode ser gravada: %+v", c.name, got)
				}
			case model.FieldCurrency:
				if got.Currency != "" {
					t.Errorf("%s: moeda inválida não pode ser gravada: %q", c.name, got.Currency)
				}
			}
		}
	}
}

func TestEntryMoedaAusente(t *testing.T) {
	entry := parsed.StatementEntry{PostedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), Amount: "10.00"}
	got, issues := Entry(parsed.Statement{}, entry, Options{Now: testNow, AccountCurrency: "USD"})
	expectNoIssues(t, "CURDEF ausente com conta", issues)
	if got.Currency != "USD" {
		t.Errorf("sem CURDEF vale a moeda da conta: %q", got.Currency)
	}
	got, issues = Entry(parsed.Statement{}, entry, Options{Now: testNow})
	expectNoIssues(t, "CURDEF ausente sem conta", issues)
	if got.Currency != "BRL" {
		t.Errorf("sem CURDEF e sem conta vale BRL: %q", got.Currency)
	}
}

func TestEntryNameEMemo(t *testing.T) {
	cases := []struct{ name, memo, want string }{
		{"PIX RECEBIDO", "PIX RECEBIDO", "PIX RECEBIDO"},
		{"PIX RECEBIDO", "pix recebido", "PIX RECEBIDO"},
		{"PIX", "PIX RECEBIDO JOAO", "PIX RECEBIDO JOAO"},
		{"PIX RECEBIDO JOÃO", "Recebido Joao", "PIX RECEBIDO JOÃO"},
		{"TED", "FORNECEDOR LTDA", "TED - FORNECEDOR LTDA"},
		{"", "SO MEMO", "SO MEMO"},
		{"SO NAME", "", "SO NAME"},
		{"  COM   ESPACOS ", "\tMEMO ", "COM ESPACOS - MEMO"},
		{"", "", ""},
	}
	for _, c := range cases {
		entry := parsed.StatementEntry{PostedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), Amount: "1.00", Name: c.name, Memo: c.memo}
		got, _ := Entry(parsed.Statement{Currency: "BRL"}, entry, Options{Now: testNow})
		if got.Description != c.want {
			t.Errorf("NAME %q + MEMO %q = %q, esperado %q", c.name, c.memo, got.Description, c.want)
		}
	}
}
