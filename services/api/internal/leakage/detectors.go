package leakage

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

// Fontes de dados de que um detector depende.
const (
	requiresLedger         = "ledger"
	requiresReconciliation = "reconciliation"
	requiresAudit          = "audit"
)

// Detector descreve um dos treze detectores de BR §5.1. Cada um tem chave, versão, método declarado e
// limitações conhecidas (BR-060).
type Detector struct {
	Key         string
	Label       string
	Description string
	Method      string
	Limitations string
	Version     string
	Requires    string
	detect      func(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error)
}

type detectInput struct {
	clientID  uuid.UUID
	companyID *uuid.UUID
	start     string
	end       string
	rs        Ruleset
}

// candidate é o que um detector aponta: um fato, os registros envolvidos e o valor, se quantificável.
type candidate struct {
	detector   string
	factKey    string
	companyID  uuid.UUID
	occurredOn string
	txIDs      []uuid.UUID
	movIDs     []uuid.UUID
	amount     *decimal.Decimal
	currency   string
	estimate   bool
	method     string
	confidence string
	rationale  string
	details    map[string]any
	findingID  *uuid.UUID
	auditID    *uuid.UUID
	recurring  bool
}

// Detectors lista os treze, na ordem de prioridade com que disputam um mesmo registro: o primeiro que
// aponta o registro é o detector principal do achado; os seguintes entram como sinais (BR-065).
var Detectors = []Detector{
	{Key: "charge_after_termination", Label: "Cobrança após encerramento de contrato", Version: "1.0.0", Requires: requiresAudit,
		Description: "Taxas e tarifas cobradas depois do término do contrato com a contraparte.",
		Method:      "Achados de auditoria vigentes cuja data do fato é posterior ao fim da vigência do contrato localizado para a contraparte; o valor é o cobrado.",
		Limitations: "Só enxerga cobranças que passaram por auditoria e contrapartes com contrato cadastrado.",
		detect:      detectChargeAfterTermination},
	{Key: "excess_fee", Label: "Taxa excedente", Version: "1.0.0", Requires: requiresAudit,
		Description: "Cobranças acima do valor esperado segundo a fonte documental localizada.",
		Method:      "Achados de auditoria vigentes com impacto financeiro positivo (cobrado − esperado); o valor é o impacto apurado pelo motor de auditoria.",
		Limitations: "Depende de auditoria executada e de fonte documental para o valor esperado. Divergência não é irregularidade: a conclusão é da revisão humana.",
		detect:      detectExcessFee},
	{Key: "duplicate_charge", Label: "Cobrança duplicada", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Saídas apontadas pela conciliação como duplicidade de outro registro.",
		Method:      "Resultados de conciliação vigentes no estado \"duplicada\" cujos registros são saídas; o valor é o do registro duplicado.",
		Limitations: "A duplicidade é um indício da conciliação (mesmo valor, contraparte e data) e precisa de confirmação humana.",
		detect:      detectDuplicateCharge},
	{Key: "partial_receipt", Label: "Recebimento parcial", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Entradas conciliadas em que o valor recebido em conta é menor que o valor bruto da transação.",
		Method:      "Resultados de conciliação vigentes divergentes, comparados pelo valor bruto, em que o extrato traz menos que a transação; o valor é a diferença.",
		Limitations: "Não distingue pagamento parcial acordado de inadimplência.",
		detect:      detectReceiptShortfall("partial_receipt")},
	{Key: "settlement_divergence", Label: "Divergência de liquidação", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Entradas em que o valor liquidado em conta é menor que o líquido informado pelo provedor.",
		Method:      "Resultados de conciliação vigentes divergentes, comparados pelo valor líquido, em que o extrato traz menos que o líquido da transação; o valor é a diferença.",
		Limitations: "Só cobre transações cujo valor líquido é conhecido.",
		detect:      detectReceiptShortfall("settlement_divergence")},
	{Key: "sale_without_receipt", Label: "Venda sem recebimento", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Vendas e cobranças que a conciliação deixou sem correspondência no extrato depois do prazo de carência.",
		Method:      "Entradas dos tipos venda e cobrança, não canceladas nem estornadas, com estado de conciliação \"sem correspondência\" e mais antigas que a carência configurada. O valor é o líquido quando conhecido; senão, o bruto, como estimativa.",
		Limitations: "Depende da cobertura dos extratos importados: conta sem extrato no período parece venda sem recebimento.",
		detect:      detectSaleWithoutReceipt},
	{Key: "missing_refund", Label: "Estorno ausente", Version: "1.0.0", Requires: requiresLedger,
		Description: "Pagamentos marcados como estornados sem o crédito de estorno correspondente.",
		Method:      "Saídas com situação \"estornada\", mais antigas que a carência, sem entrada do tipo estorno com a mesma referência externa ou com mesmo valor e contraparte em data posterior.",
		Limitations: "Estorno recebido com valor diferente ou sem referência e sem contraparte identificada não é reconhecido.",
		detect:      detectMissingRefund},
	{Key: "withheld_amount", Label: "Valor retido", Version: "1.0.0", Requires: requiresLedger,
		Description: "Entradas em que o líquido informado é menor que o bruto menos taxas, impostos e descontos informados.",
		Method:      "Para entradas com líquido e taxa conhecidos: bruto − taxa − imposto − desconto − líquido, quando maior que a tolerância. Imposto ou desconto não informado torna o valor uma estimativa.",
		Limitations: "Não identifica a causa da retenção (reserva, chargeback, garantia).",
		detect:      detectWithheld(false)},
	{Key: "inconsistent_advance", Label: "Antecipação inconsistente", Version: "1.0.0", Requires: requiresLedger,
		Description: "Antecipações em que o valor creditado não fecha com o bruto menos o custo informado.",
		Method:      "Para transações do tipo antecipação com líquido e taxa conhecidos: bruto − taxa − imposto − desconto − líquido, quando maior que a tolerância.",
		Limitations: "Não recalcula o custo da antecipação pelo prazo: o sistema ainda não registra a agenda de recebíveis antecipados (datas originais de vencimento).",
		detect:      detectWithheld(true)},
	{Key: "recurring_tariff", Label: "Tarifa recorrente", Version: "1.0.0", Requires: requiresLedger,
		Description: "Tarifas que se repetem mês a mês na mesma conta, sem auditoria que as tenha considerado regulares.",
		Method:      "Lançamentos de taxa e saídas de extrato com descrição de tarifa, agrupados por conta, descrição e moeda, presentes em pelo menos o número mínimo de meses distintos configurado. O valor é a soma das ocorrências do período.",
		Limitations: "O reconhecimento é pela descrição do lançamento. Tarifa recorrente não é cobrança indevida: é um ponto de verificação contra o contrato.",
		detect:      detectRecurringTariff},
	{Key: "unidentified_payment", Label: "Pagamento não identificado", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Saídas do extrato que a conciliação deixou sem transação correspondente.",
		Method:      "Movimentações de saída em resultados de conciliação vigentes no estado \"sem correspondência\"; o valor é o da movimentação.",
		Limitations: "Depende de as transações do período terem sido importadas ou sincronizadas.",
		detect:      detectUnmatchedMovement("unidentified_payment", "outflow")},
	{Key: "unregistered_revenue", Label: "Receita não registrada", Version: "1.0.0", Requires: requiresReconciliation,
		Description: "Entradas do extrato que a conciliação deixou sem venda ou recebível correspondente.",
		Method:      "Movimentações de entrada em resultados de conciliação vigentes no estado \"sem correspondência\"; o valor é o da movimentação.",
		Limitations: "Transferências entre contas próprias e aportes aparecem aqui até serem identificados.",
		detect:      detectUnmatchedMovement("unregistered_revenue", "inflow")},
	{Key: "unclassified_expense", Label: "Despesa não classificada", Version: "1.0.0", Requires: requiresLedger,
		Description: "Saídas registradas sem tipo definido, que por isso não entram em nenhuma análise por tipo.",
		Method:      "Transações de saída do tipo \"outro\", não canceladas; o valor é o bruto.",
		Limitations: "Aponta falta de classificação, não uma perda apurada.",
		detect:      detectUnclassifiedExpense},
}

func detectorByKey(key string) *Detector {
	for i := range Detectors {
		if Detectors[i].Key == key {
			return &Detectors[i]
		}
	}
	return nil
}

// DetectorKeys devolve as treze chaves, na ordem de prioridade.
func DetectorKeys() []string {
	keys := make([]string, len(Detectors))
	for i, d := range Detectors {
		keys[i] = d.Key
	}
	return keys
}

// availability diz se a fonte de que o detector depende existe para o cliente no período.
func availability(ctx context.Context, tx pgx.Tx, requires string, clientID uuid.UUID, start, end string) (bool, string, error) {
	var ok bool
	switch requires {
	case requiresReconciliation:
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM reconciliation_runs
			WHERE client_id = $1 AND status = 'completed' AND period_start <= $3::date AND period_end >= $2::date)`,
			clientID, start, end).Scan(&ok)
		if err != nil || ok {
			return ok, "", err
		}
		return false, "nenhuma execução de conciliação concluída cobre o período; sem conciliação não há como saber o que ficou sem correspondência", nil
	case requiresAudit:
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audits
			WHERE client_id = $1 AND status IN ('in_review', 'validated', 'approved', 'closed')
			  AND period_start <= $3::date AND period_end >= $2::date)`, clientID, start, end).Scan(&ok)
		if err != nil || ok {
			return ok, "", err
		}
		return false, "nenhuma auditoria executada cobre o período; sem auditoria não há valor esperado nem vigência de contrato apurados", nil
	}
	return true, "", nil
}

func dec(value string) decimal.Decimal { return decimal.RequireFromString(value) }

func amountText(d decimal.Decimal, currency string) string { return currency + " " + d.StringFixed(2) }

func detectSaleWithoutReceipt(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.id, t.company_id, (t.occurred_at AT TIME ZONE $5)::date::text, t.gross_amount::text, t.net_amount::text, t.currency
		  FROM transactions t
		 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND t.direction = 'inflow' AND t.kind IN ('sale', 'charge') AND t.status NOT IN ('canceled', 'refunded')
		   AND t.reconciliation_status = 'unmatched'
		   AND (t.occurred_at AT TIME ZONE $5)::date <= $6::date - $7::int
		 ORDER BY t.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone, in.rs.AsOf, in.rs.ReceiptGraceDays)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var id, company uuid.UUID
		var day, gross, currency string
		var net *string
		if err := rows.Scan(&id, &company, &day, &gross, &net, &currency); err != nil {
			return nil, err
		}
		c := candidate{detector: "sale_without_receipt", factKey: "sale_without_receipt:tx:" + id.String(), companyID: company,
			occurredOn: day, txIDs: []uuid.UUID{id}, currency: currency, confidence: "0.8"}
		if net != nil {
			v := dec(*net)
			c.amount = &v
			c.rationale = fmt.Sprintf("Venda de %s (líquido esperado %s) sem recebimento correspondente no extrato após %d dias.",
				amountText(dec(gross), currency), amountText(v, currency), in.rs.ReceiptGraceDays)
		} else {
			v := dec(gross)
			c.amount, c.estimate = &v, true
			c.method = "Valor bruto da venda: o líquido esperado não é conhecido, então o valor a receber pode ser menor (taxas ainda não descontadas)."
			c.rationale = fmt.Sprintf("Venda de %s sem recebimento correspondente no extrato após %d dias. O valor é uma estimativa pelo bruto.",
				amountText(v, currency), in.rs.ReceiptGraceDays)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// detectReceiptShortfall cobre recebimento parcial (base bruta) e divergência de liquidação (base líquida).
func detectReceiptShortfall(key string) func(context.Context, pgx.Tx, detectInput) ([]candidate, error) {
	return func(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
		basis := "coalesce(i.amount_basis, 'gross') = 'gross'"
		if key == "settlement_divergence" {
			basis = "i.amount_basis = 'net'"
		}
		rows, err := tx.Query(ctx, `
			SELECT i.id, i.currency, i.transaction_amount::text, i.movement_amount::text,
			       array_agg(DISTINCT m.transaction_id) FILTER (WHERE m.transaction_id IS NOT NULL),
			       array_agg(DISTINCT m.movement_id) FILTER (WHERE m.movement_id IS NOT NULL),
			       (array_agg(t.company_id ORDER BY t.id) FILTER (WHERE t.id IS NOT NULL))[1],
			       min((t.occurred_at AT TIME ZONE $5)::date)::text
			  FROM reconciliation_items i
			  JOIN reconciliation_item_members m ON m.item_id = i.id AND m.active
			  LEFT JOIN transactions t ON t.id = m.transaction_id
			 WHERE i.client_id = $1 AND i.active AND i.status IN ('divergent', 'critical_inconsistency')
			   AND i.transaction_amount IS NOT NULL AND i.movement_amount IS NOT NULL
			   AND i.transaction_amount > i.movement_amount AND `+basis+`
			 GROUP BY i.id
			HAVING count(t.id) > 0 AND bool_and(t.direction = 'inflow' OR t.id IS NULL)
			   AND bool_and($2::uuid IS NULL OR t.company_id = $2 OR t.id IS NULL)
			   AND min((t.occurred_at AT TIME ZONE $5)::date) BETWEEN $3::date AND $4::date
			 ORDER BY i.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []candidate
		for rows.Next() {
			var item, company uuid.UUID
			var currency, expected, received, day string
			var txIDs, movIDs []uuid.UUID
			if err := rows.Scan(&item, &currency, &expected, &received, &txIDs, &movIDs, &company, &day); err != nil {
				return nil, err
			}
			sortIDs(txIDs)
			sortIDs(movIDs)
			diff := dec(expected).Sub(dec(received))
			what := "valor bruto"
			if key == "settlement_divergence" {
				what = "valor líquido informado"
			}
			out = append(out, candidate{detector: key, factKey: key + ":tx:" + txIDs[0].String(), companyID: company, occurredOn: day,
				txIDs: txIDs, movIDs: movIDs, amount: &diff, currency: currency, confidence: "0.9",
				rationale: fmt.Sprintf("O extrato traz %s para um %s de %s: faltam %s.", amountText(dec(received), currency), what,
					amountText(dec(expected), currency), amountText(diff, currency)),
				details: map[string]any{"reconciliation_item_id": item}})
		}
		return out, rows.Err()
	}
}

func sortIDs(ids []uuid.UUID) {
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
}

func detectDuplicateCharge(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT i.id, i.currency, sum(m.amount)::text,
		       array_agg(DISTINCT m.transaction_id) FILTER (WHERE m.transaction_id IS NOT NULL),
		       array_agg(DISTINCT m.movement_id) FILTER (WHERE m.movement_id IS NOT NULL),
		       (array_agg(coalesce(t.company_id, mv.company_id) ORDER BY m.id))[1],
		       min((coalesce(t.occurred_at, mv.occurred_at) AT TIME ZONE $5)::date)::text
		  FROM reconciliation_items i
		  JOIN reconciliation_item_members m ON m.item_id = i.id AND m.active
		  LEFT JOIN transactions t ON t.id = m.transaction_id
		  LEFT JOIN financial_movements mv ON mv.id = m.movement_id
		 WHERE i.client_id = $1 AND i.active AND i.status = 'duplicate'
		 GROUP BY i.id
		HAVING bool_and(coalesce(t.direction, mv.direction) = 'outflow')
		   AND bool_and($2::uuid IS NULL OR coalesce(t.company_id, mv.company_id) = $2)
		   AND min((coalesce(t.occurred_at, mv.occurred_at) AT TIME ZONE $5)::date) BETWEEN $3::date AND $4::date
		 ORDER BY i.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var item, company uuid.UUID
		var currency, amount, day string
		var txIDs, movIDs []uuid.UUID
		if err := rows.Scan(&item, &currency, &amount, &txIDs, &movIDs, &company, &day); err != nil {
			return nil, err
		}
		sortIDs(txIDs)
		sortIDs(movIDs)
		key := "duplicate_charge:"
		if len(txIDs) > 0 {
			key += "tx:" + txIDs[0].String()
		} else {
			key += "mov:" + movIDs[0].String()
		}
		v := dec(amount)
		out = append(out, candidate{detector: "duplicate_charge", factKey: key, companyID: company, occurredOn: day,
			txIDs: txIDs, movIDs: movIDs, amount: &v, currency: currency, confidence: "0.7",
			rationale: fmt.Sprintf("A conciliação apontou esta saída de %s como duplicidade de outro registro (mesmo valor, contraparte e data).",
				amountText(v, currency)),
			details: map[string]any{"reconciliation_item_id": item}})
	}
	return out, rows.Err()
}

func detectUnmatchedMovement(key, direction string) func(context.Context, pgx.Tx, detectInput) ([]candidate, error) {
	return func(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
		rows, err := tx.Query(ctx, `
			SELECT mv.id, mv.company_id, (mv.occurred_at AT TIME ZONE $5)::date::text, mv.amount::text, mv.currency, mv.description
			  FROM reconciliation_items i
			  JOIN reconciliation_item_members m ON m.item_id = i.id AND m.active AND m.movement_id IS NOT NULL
			  JOIN financial_movements mv ON mv.id = m.movement_id
			 WHERE i.client_id = $1 AND i.active AND i.status = 'unmatched' AND mv.direction = $6
			   AND ($2::uuid IS NULL OR mv.company_id = $2)
			   AND (mv.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
			 ORDER BY mv.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone, direction)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []candidate
		for rows.Next() {
			var id, company uuid.UUID
			var day, amount, currency, description string
			if err := rows.Scan(&id, &company, &day, &amount, &currency, &description); err != nil {
				return nil, err
			}
			v := dec(amount)
			rationale := fmt.Sprintf("Saída de %s no extrato sem transação correspondente na conciliação.", amountText(v, currency))
			if direction == "inflow" {
				rationale = fmt.Sprintf("Entrada de %s no extrato sem venda ou recebível correspondente na conciliação.", amountText(v, currency))
			}
			out = append(out, candidate{detector: key, factKey: key + ":mov:" + id.String(), companyID: company, occurredOn: day,
				movIDs: []uuid.UUID{id}, amount: &v, currency: currency, confidence: "0.6", rationale: rationale,
				details: map[string]any{"description": description}})
		}
		return out, rows.Err()
	}
}

func detectMissingRefund(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.id, t.company_id, (t.occurred_at AT TIME ZONE $5)::date::text, t.gross_amount::text, t.currency
		  FROM transactions t
		 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND t.direction = 'outflow' AND t.status = 'refunded' AND t.kind NOT IN ('refund', 'chargeback')
		   AND (t.occurred_at AT TIME ZONE $5)::date <= $6::date - $7::int
		   AND NOT EXISTS (
		       SELECT 1 FROM transactions r
		        WHERE r.client_id = t.client_id AND r.deleted_at IS NULL AND r.direction = 'inflow'
		          AND r.kind IN ('refund', 'chargeback') AND r.currency = t.currency AND r.occurred_at >= t.occurred_at
		          AND ((t.external_reference IS NOT NULL AND r.external_reference = t.external_reference)
		               OR (r.gross_amount = t.gross_amount
		                   AND coalesce(t.counterparty_tax_id, t.counterparty_name) IS NOT NULL
		                   AND coalesce(r.counterparty_tax_id, r.counterparty_name) = coalesce(t.counterparty_tax_id, t.counterparty_name))))
		 ORDER BY t.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone, in.rs.AsOf, in.rs.ReceiptGraceDays)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var id, company uuid.UUID
		var day, gross, currency string
		if err := rows.Scan(&id, &company, &day, &gross, &currency); err != nil {
			return nil, err
		}
		v := dec(gross)
		out = append(out, candidate{detector: "missing_refund", factKey: "missing_refund:tx:" + id.String(), companyID: company,
			occurredOn: day, txIDs: []uuid.UUID{id}, amount: &v, currency: currency, confidence: "0.7",
			rationale: fmt.Sprintf("Pagamento de %s marcado como estornado, sem crédito de estorno correspondente após %d dias.",
				amountText(v, currency), in.rs.ReceiptGraceDays)})
	}
	return out, rows.Err()
}

// detectWithheld cobre valor retido (entradas em geral) e antecipação inconsistente (tipo antecipação).
func detectWithheld(advance bool) func(context.Context, pgx.Tx, detectInput) ([]candidate, error) {
	return func(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
		key, kinds := "withheld_amount", "t.kind IN ('sale', 'charge', 'payment', 'settlement')"
		if advance {
			key, kinds = "inconsistent_advance", "t.kind = 'advance'"
		}
		rows, err := tx.Query(ctx, `
			SELECT t.id, t.company_id, (t.occurred_at AT TIME ZONE $5)::date::text, t.gross_amount::text, t.net_amount::text,
			       t.fee_amount::text, t.tax_amount::text, t.discount_amount::text, t.currency
			  FROM transactions t
			 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND ($2::uuid IS NULL OR t.company_id = $2)
			   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
			   AND t.direction = 'inflow' AND t.status <> 'canceled' AND `+kinds+`
			   AND t.net_amount IS NOT NULL AND t.fee_amount IS NOT NULL
			   AND t.gross_amount - t.fee_amount - coalesce(t.tax_amount, 0) - coalesce(t.discount_amount, 0) - t.net_amount > $6::numeric
			 ORDER BY t.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone, in.rs.AmountTolerance.String())
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []candidate
		for rows.Next() {
			var id, company uuid.UUID
			var day, gross, net, fee, currency string
			var tax, discount *string
			if err := rows.Scan(&id, &company, &day, &gross, &net, &fee, &tax, &discount, &currency); err != nil {
				return nil, err
			}
			retained := dec(gross).Sub(dec(fee)).Sub(dec(net))
			var unknown []string
			if tax != nil {
				retained = retained.Sub(dec(*tax))
			} else {
				unknown = append(unknown, "imposto")
			}
			if discount != nil {
				retained = retained.Sub(dec(*discount))
			} else {
				unknown = append(unknown, "desconto")
			}
			c := candidate{detector: key, factKey: key + ":tx:" + id.String(), companyID: company, occurredOn: day,
				txIDs: []uuid.UUID{id}, amount: &retained, currency: currency, confidence: "0.9",
				rationale: fmt.Sprintf("Bruto %s − taxa %s − líquido %s deixa %s sem explicação nos valores informados.",
					amountText(dec(gross), currency), amountText(dec(fee), currency), amountText(dec(net), currency),
					amountText(retained, currency))}
			if len(unknown) > 0 {
				c.estimate = true
				c.confidence = "0.6"
				c.method = "Bruto − taxa − líquido, sem abater " + strings.Join(unknown, " nem ") +
					", que a origem não informou: se houver, o valor real é menor."
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
}

var tariffWords = []string{"tarifa", "tar ", "cesta", "pacote de servico", "manutencao de conta", "anuidade", "mensalidade"}

// tariffKey normaliza a descrição de um lançamento (sem acento, sem dígitos, minúsculas) e diz se ela
// parece uma tarifa.
func tariffKey(description string) (string, bool) {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(description)) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	key := strings.Join(strings.Fields(b.String()), " ")
	padded := key + " "
	for _, word := range tariffWords {
		if strings.Contains(padded, word) {
			return key, true
		}
	}
	return key, false
}

func detectRecurringTariff(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT 't', t.id, t.company_id, t.financial_account_id, (t.occurred_at AT TIME ZONE $5)::date::text,
		       t.gross_amount::text, t.currency, t.description, true
		  FROM transactions t
		 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND t.kind = 'fee' AND t.direction = 'outflow' AND t.status <> 'canceled'
		   AND NOT EXISTS (SELECT 1 FROM audit_findings f
		                    WHERE f.transaction_id = t.id AND f.active AND f.classification = 'regular')
		UNION ALL
		SELECT 'm', mv.id, mv.company_id, mv.financial_account_id, (mv.occurred_at AT TIME ZONE $5)::date::text,
		       mv.amount::text, mv.currency, mv.description, false
		  FROM financial_movements mv
		 WHERE mv.client_id = $1 AND ($2::uuid IS NULL OR mv.company_id = $2)
		   AND (mv.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND mv.direction = 'outflow' AND mv.transaction_id IS NULL
		 ORDER BY 5, 2`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type group struct {
		c      candidate
		months map[string]bool
		total  decimal.Decimal
		count  int
	}
	groups := map[string]*group{}
	var order []string
	for rows.Next() {
		var kind, day, amount, currency, description string
		var id, company uuid.UUID
		var account *uuid.UUID
		var isFee bool
		if err := rows.Scan(&kind, &id, &company, &account, &day, &amount, &currency, &description, &isFee); err != nil {
			return nil, err
		}
		key, tariff := tariffKey(description)
		if !tariff && !isFee {
			continue
		}
		if key == "" {
			key = "sem descricao"
		}
		accountText := "sem-conta"
		if account != nil {
			accountText = account.String()
		}
		factKey := "recurring_tariff:" + accountText + ":" + currency + ":" + key + ":" + in.start + ":" + in.end
		g, ok := groups[factKey]
		if !ok {
			g = &group{months: map[string]bool{}, c: candidate{detector: "recurring_tariff", factKey: factKey, companyID: company,
				occurredOn: day, currency: currency, confidence: "0.7", recurring: true,
				details: map[string]any{"description_key": key, "financial_account_id": account}}}
			groups[factKey] = g
			order = append(order, factKey)
		}
		if kind == "t" {
			g.c.txIDs = append(g.c.txIDs, id)
		} else {
			g.c.movIDs = append(g.c.movIDs, id)
		}
		g.months[day[:7]] = true
		g.total = g.total.Add(dec(amount))
		g.count++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []candidate
	for _, factKey := range order {
		g := groups[factKey]
		if len(g.months) < in.rs.RecurrenceMinMonths {
			continue
		}
		total := g.total
		g.c.amount = &total
		g.c.rationale = fmt.Sprintf("Tarifa \"%s\" cobrada %d vez(es) em %d meses distintos do período, somando %s. Não há auditoria que a tenha considerado regular: confira a base contratual.",
			g.c.details["description_key"], g.count, len(g.months), amountText(total, g.c.currency))
		g.c.details["occurrences"], g.c.details["months"] = g.count, len(g.months)
		out = append(out, g.c)
	}
	return out, nil
}

func detectUnclassifiedExpense(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.id, t.company_id, (t.occurred_at AT TIME ZONE $5)::date::text, t.gross_amount::text, t.currency
		  FROM transactions t
		 WHERE t.client_id = $1 AND t.deleted_at IS NULL AND ($2::uuid IS NULL OR t.company_id = $2)
		   AND (t.occurred_at AT TIME ZONE $5)::date BETWEEN $3::date AND $4::date
		   AND t.direction = 'outflow' AND t.kind = 'other' AND t.status <> 'canceled'
		 ORDER BY t.id`, in.clientID, in.companyID, in.start, in.end, in.rs.Timezone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var id, company uuid.UUID
		var day, gross, currency string
		if err := rows.Scan(&id, &company, &day, &gross, &currency); err != nil {
			return nil, err
		}
		v := dec(gross)
		out = append(out, candidate{detector: "unclassified_expense", factKey: "unclassified_expense:tx:" + id.String(),
			companyID: company, occurredOn: day, txIDs: []uuid.UUID{id}, amount: &v, currency: currency, confidence: "0.5",
			rationale: fmt.Sprintf("Saída de %s registrada sem tipo definido: não entra em nenhuma análise por tipo de despesa.",
				amountText(v, currency))})
	}
	return out, rows.Err()
}

const adverseClassifications = `('divergence_identified', 'possibly_undue', 'above_contracted_rate', 'duplicated', 'irregular_confirmed')`

func detectExcessFee(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT f.id, f.audit_id, f.fact_key, f.company_id, f.occurred_on::text, f.transaction_id, f.financial_impact::text,
		       f.currency, f.expected_value::text, f.charged_value::text, f.classification, a.code
		  FROM audit_findings f JOIN audits a ON a.id = f.audit_id
		 WHERE f.client_id = $1 AND f.active AND ($2::uuid IS NULL OR f.company_id = $2)
		   AND f.occurred_on BETWEEN $3::date AND $4::date
		   AND f.financial_impact > 0 AND f.classification IN `+adverseClassifications+`
		 ORDER BY f.fact_key`, in.clientID, in.companyID, in.start, in.end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var id, audit, company, txID uuid.UUID
		var factKey, day, impact, currency, charged, classification, code string
		var expected *string
		if err := rows.Scan(&id, &audit, &factKey, &company, &day, &txID, &impact, &currency, &expected, &charged,
			&classification, &code); err != nil {
			return nil, err
		}
		v := dec(impact)
		exp := "desconhecido"
		if expected != nil {
			exp = amountText(dec(*expected), currency)
		}
		out = append(out, candidate{detector: "excess_fee", factKey: "excess_fee:" + factKey, companyID: company, occurredOn: day,
			txIDs: []uuid.UUID{txID}, amount: &v, currency: currency, confidence: "0.9", findingID: &id, auditID: &audit,
			rationale: fmt.Sprintf("A auditoria %s apurou cobrança de %s para um valor esperado de %s: %s a maior.",
				code, amountText(dec(charged), currency), exp, amountText(v, currency)),
			details: map[string]any{"audit_finding_id": id, "classification": classification}})
	}
	return out, rows.Err()
}

func detectChargeAfterTermination(ctx context.Context, tx pgx.Tx, in detectInput) ([]candidate, error) {
	rows, err := tx.Query(ctx, `
		SELECT f.id, f.audit_id, f.fact_key, f.company_id, f.occurred_on::text, f.transaction_id, f.charged_value::text,
		       f.currency, a.code, f.contract_id
		  FROM audit_findings f JOIN audits a ON a.id = f.audit_id
		 WHERE f.client_id = $1 AND f.active AND ($2::uuid IS NULL OR f.company_id = $2)
		   AND f.occurred_on BETWEEN $3::date AND $4::date
		   AND f.charged_after_contract_end AND f.classification <> 'regular'
		 ORDER BY f.fact_key`, in.clientID, in.companyID, in.start, in.end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var id, audit, company, txID uuid.UUID
		var factKey, day, charged, currency, code string
		var contract *uuid.UUID
		if err := rows.Scan(&id, &audit, &factKey, &company, &day, &txID, &charged, &currency, &code, &contract); err != nil {
			return nil, err
		}
		v := dec(charged)
		out = append(out, candidate{detector: "charge_after_termination", factKey: "charge_after_termination:" + factKey,
			companyID: company, occurredOn: day, txIDs: []uuid.UUID{txID}, amount: &v, currency: currency, confidence: "0.9",
			findingID: &id, auditID: &audit,
			rationale: fmt.Sprintf("A auditoria %s apurou cobrança de %s em %s, depois do término do contrato com a contraparte.",
				code, amountText(v, currency), day),
			details: map[string]any{"audit_finding_id": id, "contract_id": contract}})
	}
	return out, rows.Err()
}
