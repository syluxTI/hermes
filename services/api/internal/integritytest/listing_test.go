package integritytest

import (
	"net/url"

	"github.com/sylux/hermes/services/api/internal/audits"
	"github.com/sylux/hermes/services/api/internal/disputes"
	"github.com/sylux/hermes/services/api/internal/leakage"
	"github.com/sylux/hermes/services/api/internal/ledger"
	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/reconciliation"
)

// As funções abaixo percorrem, página a página, as mesmas listagens que as telas usam. É por elas
// que cada número exibido é reproduzido: nenhuma lê o banco por fora do serviço.

func (w *world) transactions(q url.Values) []ledger.Transaction {
	w.t.Helper()
	filter, errs := txfilter.FromQuery(q)
	if len(errs) > 0 {
		w.t.Fatalf("filtro de transações inválido %v: %+v", q, errs)
	}
	var out []ledger.Transaction
	cursor := ""
	for {
		items, page, err := w.ledger.ListTransactions(w.ctx(), w.scope(), filter, "", 200, cursor)
		if err != nil {
			w.t.Fatalf("listagem de transações: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		cursor = page.NextCursor
	}
}

func (w *world) movements(q url.Values) []ledger.Movement {
	w.t.Helper()
	filter, errs := ledger.MovementFilterFromQuery(q)
	if len(errs) > 0 {
		w.t.Fatalf("filtro de movimentações inválido %v: %+v", q, errs)
	}
	var out []ledger.Movement
	cursor := ""
	for {
		items, page, err := w.ledger.ListMovements(w.ctx(), w.scope(), filter, 200, cursor)
		if err != nil {
			w.t.Fatalf("listagem de movimentações: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		cursor = page.NextCursor
	}
}

func (w *world) fees(q url.Values) []ledger.PaymentFeeItem {
	w.t.Helper()
	filter, errs := ledger.FeeFilterFromQuery(q)
	if len(errs) > 0 {
		w.t.Fatalf("filtro de taxas inválido %v: %+v", q, errs)
	}
	var out []ledger.PaymentFeeItem
	cursor := ""
	for {
		items, page, err := w.ledger.ListPaymentFees(w.ctx(), w.scope(), filter, 200, cursor)
		if err != nil {
			w.t.Fatalf("listagem de taxas: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		cursor = page.NextCursor
	}
}

func (w *world) reconItems(f reconciliation.ItemFilter) []reconciliation.Item {
	w.t.Helper()
	var out []reconciliation.Item
	for {
		f.Limit = 200
		items, page, err := w.recon.ListItems(w.ctx(), w.scope(), f)
		if err != nil {
			w.t.Fatalf("listagem de resultados de conciliação: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		f.Cursor = page.NextCursor
	}
}

func (w *world) auditFindings(f audits.FindingFilter) []audits.Finding {
	w.t.Helper()
	var out []audits.Finding
	for {
		f.Limit = 200
		items, page, err := w.audits.ListFindings(w.ctx(), w.scope(), f)
		if err != nil {
			w.t.Fatalf("listagem de achados: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		f.Cursor = page.NextCursor
	}
}

func (w *world) leakFindings(f leakage.Filter) []leakage.Finding {
	w.t.Helper()
	var out []leakage.Finding
	for {
		f.Limit = 200
		items, page, err := w.leak.ListFindings(w.ctx(), w.scope(), f)
		if err != nil {
			w.t.Fatalf("listagem de achados de vazamento: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		f.Cursor = page.NextCursor
	}
}

func (w *world) disputeList(f disputes.Filter) []disputes.Dispute {
	w.t.Helper()
	var out []disputes.Dispute
	for {
		f.Limit = 200
		items, page, err := w.disputes.List(w.ctx(), w.scope(), f)
		if err != nil {
			w.t.Fatalf("listagem de contestações: %v", err)
		}
		out = append(out, items...)
		if !page.HasMore {
			return out
		}
		f.Cursor = page.NextCursor
	}
}
