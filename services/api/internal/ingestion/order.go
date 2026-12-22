package ingestion

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Ordem cronológica das linhas de uma tabela do arquivo, como comprovada pelo próprio arquivo.
// Vazio significa que não foi possível decidir.
const (
	orderAscending  = "ascending"  // do mais antigo para o mais recente
	orderDescending = "descending" // do mais recente para o mais antigo
)

// sequenceTableFactor separa as tabelas de um mesmo arquivo na sequência de origem.
const sequenceTableFactor = 1_000_000_000

// sourceSequence é a posição da linha no arquivo, com sinal: dentro da mesma importação, sequência
// maior é sempre lançamento posterior. Em arquivo que lista do mais recente para o mais antigo a
// posição entra negativa; sem ordem comprovada, entra positiva (a ordem do arquivo é mantida, mas
// o extrato fica sem entry_order e o saldo de fim de dia não se apoia nela).
func sourceSequence(tableIndex, rowNumber int, order string) int64 {
	position := int64(tableIndex)*sequenceTableFactor + int64(rowNumber)
	if order == orderDescending {
		return -position
	}
	return position
}

func nullableOrder(order string) *string {
	if order == "" {
		return nil
	}
	return &order
}

// orderProbe acumula, linha a linha na ordem do arquivo, as duas evidências de ordem cronológica.
type orderProbe struct {
	started bool
	at      time.Time
	balance *decimal.Decimal
	signed  decimal.Decimal

	later, earlier    int // pares consecutivos em que o instante avança ou recua
	pairs             int // pares consecutivos em que as duas linhas informam saldo
	ascFits, descFits int // pares em que saldo anterior ± valor = saldo fecha em cada sentido
}

func (p *orderProbe) add(at time.Time, signed decimal.Decimal, balance *decimal.Decimal) {
	if p.started {
		switch {
		case at.After(p.at):
			p.later++
		case at.Before(p.at):
			p.earlier++
		}
		if balance != nil && p.balance != nil {
			p.pairs++
			if p.balance.Add(signed).Equal(*balance) {
				p.ascFits++
			}
			if balance.Add(p.signed).Equal(*p.balance) {
				p.descFits++
			}
		}
	}
	p.started, p.at, p.balance, p.signed = true, at, balance, signed
}

// order decide a ordem cronológica da tabela.
//
// A coerência do saldo (saldo da linha anterior ± valor = saldo da linha) é a evidência mais
// forte: vale quando um único sentido fecha em todos os pares, ou quando só um dos sentidos fecha
// em algum par (há lacunas quando uma linha intermediária é inválida). Sem saldo conclusivo, vale
// a ordem das datas do extrato inteiro, desde que elas só avancem ou só recuem. Evidências que se
// contradizem, ou nenhuma evidência, deixam a ordem indefinida: ela nunca é presumida.
func (p *orderProbe) order() string {
	byBalance := ""
	switch {
	case p.pairs > 0 && p.ascFits == p.pairs && p.descFits < p.pairs:
		byBalance = orderAscending
	case p.pairs > 0 && p.descFits == p.pairs && p.ascFits < p.pairs:
		byBalance = orderDescending
	case p.ascFits > 0 && p.descFits == 0:
		byBalance = orderAscending
	case p.descFits > 0 && p.ascFits == 0:
		byBalance = orderDescending
	}
	byDate := ""
	switch {
	case p.later > 0 && p.earlier == 0:
		byDate = orderAscending
	case p.earlier > 0 && p.later == 0:
		byDate = orderDescending
	}
	switch {
	case byBalance != "" && byDate != "" && byBalance != byDate:
		return ""
	case byBalance != "":
		return byBalance
	}
	return byDate
}

// detectEntryOrders lê todas as linhas legíveis do staging (inclusive as duplicadas, que também
// são linhas do arquivo) e devolve a ordem cronológica de cada tabela.
func detectEntryOrders(ctx context.Context, tx pgx.Tx, ingestionID uuid.UUID) (map[int]string, error) {
	rows, err := tx.Query(ctx,
		`SELECT table_index, normalized->>'occurred_at', normalized->>'direction', normalized->>'amount',
			normalized->>'balance_after'
		 FROM staging_records
		 WHERE ingestion_id = $1 AND validation_status IN ('valid', 'warning', 'duplicate') AND normalized IS NOT NULL
		 ORDER BY table_index, row_number`, ingestionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	probes := map[int]*orderProbe{}
	for rows.Next() {
		var table int
		var occurredAt, direction, amount, balance *string
		if err := rows.Scan(&table, &occurredAt, &direction, &amount, &balance); err != nil {
			return nil, err
		}
		if occurredAt == nil || direction == nil || amount == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, *occurredAt)
		if err != nil {
			continue
		}
		signed, err := decimal.NewFromString(*amount)
		if err != nil {
			continue
		}
		if *direction == "outflow" {
			signed = signed.Neg()
		}
		var after *decimal.Decimal
		if balance != nil {
			if value, err := decimal.NewFromString(*balance); err == nil {
				after = &value
			}
		}
		probe := probes[table]
		if probe == nil {
			probe = &orderProbe{}
			probes[table] = probe
		}
		probe.add(at, signed, after)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	orders := make(map[int]string, len(probes))
	for table, probe := range probes {
		orders[table] = probe.order()
	}
	return orders, nil
}
