package tenancy

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/platform/db"
)

// KeyCount é a contagem de registros de um mesmo valor de classificação (kind ou status).
type KeyCount struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// MovementTotal soma movimentações de uma única moeda e direção. Moedas nunca são somadas entre si.
type MovementTotal struct {
	Currency  string `json:"currency"`
	Direction string `json:"direction"`
	Count     int64  `json:"count"`
	Amount    string `json:"amount"`
}

// TransactionTotal soma o valor bruto das transações de uma única moeda, direção e situação.
type TransactionTotal struct {
	Currency    string `json:"currency"`
	Direction   string `json:"direction"`
	Status      string `json:"status"`
	Count       int64  `json:"count"`
	GrossAmount string `json:"gross_amount"`
}

type Overview struct {
	Client    Client `json:"client"`
	Companies struct {
		Total    int64      `json:"total"`
		ByStatus []KeyCount `json:"by_status"`
	} `json:"companies"`
	FinancialAccounts struct {
		Total  int64      `json:"total"`
		ByKind []KeyCount `json:"by_kind"`
	} `json:"financial_accounts"`
	Ingestions struct {
		Total    int64      `json:"total"`
		ByStatus []KeyCount `json:"by_status"`
	} `json:"ingestions"`
	Transactions struct {
		Count           int64              `json:"count"`
		FirstOccurredAt *time.Time         `json:"first_occurred_at"`
		LastOccurredAt  *time.Time         `json:"last_occurred_at"`
		Totals          []TransactionTotal `json:"totals"`
	} `json:"transactions"`
	Movements struct {
		Count           int64           `json:"count"`
		FirstOccurredAt *time.Time      `json:"first_occurred_at"`
		LastOccurredAt  *time.Time      `json:"last_occurred_at"`
		Totals          []MovementTotal `json:"totals"`
	} `json:"movements"`
}

// Overview apura a visão 360° do cliente direto do banco. Contagem zero é fato apurado;
// sem registros não há total monetário, por isso as listas de totais vêm vazias em vez de "0.00".
func (r *Repository) Overview(ctx context.Context, scope db.Scope, id uuid.UUID) (*Overview, error) {
	var out Overview
	err := r.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		client, err := getClient(ctx, tx, id, false)
		if err != nil {
			return err
		}
		out.Client = *client

		if out.Companies.ByStatus, out.Companies.Total, err = keyCounts(ctx, tx,
			`SELECT status, count(*) FROM companies WHERE client_id = $1 AND deleted_at IS NULL
			 GROUP BY status ORDER BY status`, id); err != nil {
			return err
		}
		if out.FinancialAccounts.ByKind, out.FinancialAccounts.Total, err = keyCounts(ctx, tx,
			`SELECT kind, count(*) FROM financial_accounts WHERE client_id = $1 AND deleted_at IS NULL
			 GROUP BY kind ORDER BY kind`, id); err != nil {
			return err
		}
		if out.Ingestions.ByStatus, out.Ingestions.Total, err = keyCounts(ctx, tx,
			`SELECT status, count(*) FROM ingestions WHERE client_id = $1
			 GROUP BY status ORDER BY status`, id); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx,
			`SELECT count(*), min(occurred_at), max(occurred_at)
			   FROM transactions WHERE client_id = $1 AND deleted_at IS NULL`, id).
			Scan(&out.Transactions.Count, &out.Transactions.FirstOccurredAt, &out.Transactions.LastOccurredAt); err != nil {
			return err
		}
		out.Transactions.Totals = []TransactionTotal{}
		rows, err := tx.Query(ctx,
			`SELECT currency::text, direction, status, count(*), sum(gross_amount)::text
			   FROM transactions WHERE client_id = $1 AND deleted_at IS NULL
			  GROUP BY currency, direction, status ORDER BY currency, direction, status`, id)
		if err != nil {
			return err
		}
		out.Transactions.Totals, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (TransactionTotal, error) {
			var t TransactionTotal
			err := row.Scan(&t.Currency, &t.Direction, &t.Status, &t.Count, &t.GrossAmount)
			return t, err
		})
		if err != nil {
			return err
		}

		if err := tx.QueryRow(ctx,
			`SELECT count(*), min(occurred_at), max(occurred_at)
			   FROM financial_movements WHERE client_id = $1`, id).
			Scan(&out.Movements.Count, &out.Movements.FirstOccurredAt, &out.Movements.LastOccurredAt); err != nil {
			return err
		}
		rows, err = tx.Query(ctx,
			`SELECT currency::text, direction, count(*), sum(amount)::text
			   FROM financial_movements WHERE client_id = $1
			  GROUP BY currency, direction ORDER BY currency, direction`, id)
		if err != nil {
			return err
		}
		out.Movements.Totals, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (MovementTotal, error) {
			var t MovementTotal
			err := row.Scan(&t.Currency, &t.Direction, &t.Count, &t.Amount)
			return t, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if out.Transactions.Totals == nil {
		out.Transactions.Totals = []TransactionTotal{}
	}
	if out.Movements.Totals == nil {
		out.Movements.Totals = []MovementTotal{}
	}
	return &out, nil
}

func keyCounts(ctx context.Context, tx pgx.Tx, query string, clientID uuid.UUID) ([]KeyCount, int64, error) {
	rows, err := tx.Query(ctx, query, clientID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []KeyCount{}
	var total int64
	for rows.Next() {
		var item KeyCount
		if err := rows.Scan(&item.Key, &item.Count); err != nil {
			return nil, 0, err
		}
		total += item.Count
		out = append(out, item)
	}
	return out, total, rows.Err()
}
