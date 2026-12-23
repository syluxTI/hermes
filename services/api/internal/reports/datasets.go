package reports

import (
	"fmt"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

type colKind int

const (
	kindText      colKind = iota // texto livre vindo do dado: recebe proteção contra injeção de fórmula
	kindID                       // identificador gerado pelo sistema
	kindLabel                    // código traduzido para rótulo em português
	kindMoney                    // NUMERIC(20,6) lido como texto
	kindRate                     // NUMERIC(12,8) lido como texto
	kindInt                      // inteiro
	kindTimestamp                // instante
	kindDate                     // data civil
)

type column struct {
	Header   string
	Expr     string // expressão SQL que devolve texto (ou NULL)
	Kind     colKind
	Labels   map[string]string
	Width    float64 // largura na planilha
	PDFWidth float64 // peso da coluna no PDF; zero deixa a coluna fora do PDF
	PDFTitle string  // título curto para o PDF; vazio usa Header
	Total    bool    // entra nos totais por moeda e sentido do PDF
}

// dataset descreve um tipo de relatório: colunas, consulta e textos de proveniência.
// As mesmas colunas, na mesma ordem, saem em CSV, XLSX e (as marcadas) em PDF.
type dataset struct {
	Type     string
	Title    string
	FileSlug string
	Columns  []column
	From     string
	Where    string
	Args     []any
	OrderBy  string

	// Expressões auxiliares, selecionadas depois das colunas visíveis e não exportadas:
	// alimentam os totais por moeda e sentido e a contagem de fontes.
	CurrencyExpr   string
	DirectionExpr  string
	SourceKindExpr string
	IngestionExpr  string

	Sources     []Source
	Methodology string
	Limitations string
}

const hiddenColumns = 4

func (d dataset) query() string {
	var b strings.Builder
	b.WriteString("SELECT ")
	for i, col := range d.Columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(col.Expr)
	}
	for _, expr := range []string{d.CurrencyExpr, d.DirectionExpr, d.SourceKindExpr, d.IngestionExpr} {
		b.WriteString(", ")
		b.WriteString(expr)
	}
	b.WriteString(" FROM ")
	b.WriteString(d.From)
	b.WriteString(" WHERE ")
	b.WriteString(d.Where)
	b.WriteString(" ORDER BY ")
	b.WriteString(d.OrderBy)
	return b.String()
}

const timestampLayout = "2006-01-02T15:04:05.000000Z"

// ts devolve o instante em UTC num formato fixo, convertido de volta para time.Time na leitura.
func ts(col string) string {
	return `to_char(` + col + ` AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`
}

var (
	directionLabels = map[string]string{"inflow": "Entrada", "outflow": "Saída"}
	kindLabels      = map[string]string{
		"sale": "Venda", "charge": "Cobrança", "payment": "Pagamento", "refund": "Estorno",
		"chargeback": "Chargeback", "transfer": "Transferência", "fee": "Taxa", "tax": "Imposto",
		"advance": "Antecipação", "settlement": "Liquidação", "adjustment": "Ajuste", "other": "Outro",
	}
	statusLabels = map[string]string{
		"pending": "Pendente", "settled": "Liquidada", "canceled": "Cancelada",
		"refunded": "Estornada", "disputed": "Contestada",
	}
	reconciliationLabels = map[string]string{
		"unreconciled": "Não conciliada", "auto_reconciled": "Conciliada automaticamente",
		"reconciled_with_remarks": "Conciliada com ressalvas", "divergent": "Divergente",
		"duplicate": "Duplicada", "unmatched": "Sem correspondência",
		"awaiting_review": "Aguardando revisão", "critical_inconsistency": "Inconsistência crítica",
	}
	sourceKindLabels = map[string]string{"integration": "Integração", "file": "Arquivo", "manual": "Manual"}
	feeTypeLabels    = map[string]string{
		"mdr": "MDR", "anticipation": "Antecipação", "installment": "Parcelamento",
		"bank_tariff": "Tarifa bancária", "gateway": "Gateway", "processing": "Processamento",
		"interest": "Juros", "penalty": "Multa", "other": "Outra",
	}
	expectedSourceLabels = map[string]string{
		"contract": "Contrato", "fee_table": "Tabela de taxas", "provider_doc": "Documentação do provedor",
		"none": "Sem base de comparação",
	}
	validationLabels = map[string]string{
		"pending": "Pendente", "valid": "Válida", "warning": "Com aviso", "invalid": "Inválida",
		"duplicate": "Duplicada",
	}
	dateFieldLabels = map[string]string{
		"occurred_at": "Data da ocorrência", "settled_at": "Data de liquidação",
		"competence_date": "Data de competência",
	}
)

const (
	clientNameExpr  = `coalesce(nullif(btrim(cl.trade_name), ''), cl.legal_name)`
	companyNameExpr = `coalesce(nullif(btrim(co.trade_name), ''), co.legal_name)`
)

func buildDataset(reportType string, f exportFilter) (dataset, error) {
	switch reportType {
	case TypeTransactions:
		return transactionsDataset(f), nil
	case TypeFinancialMovements:
		return movementsDataset(f), nil
	case TypePaymentFees:
		return feesDataset(f), nil
	case TypeStagingRecords:
		return stagingDataset(f), nil
	}
	return dataset{}, fmt.Errorf("tipo de relatório desconhecido: %s", reportType)
}

func transactionsDataset(f exportFilter) dataset {
	// O WHERE é o do txfilter, sem nenhum acréscimo: é a mesma seleção da listagem.
	where, args := f.Tx.Where("t", 1)
	return dataset{
		Type:     TypeTransactions,
		Title:    "Transações",
		FileSlug: "transacoes",
		Columns: []column{
			{Header: "Identificador", Expr: "t.id::text", Kind: kindID, Width: 38},
			{Header: "Data da ocorrência", Expr: ts("t.occurred_at"), Kind: kindTimestamp, Width: 20, PDFWidth: 22, PDFTitle: "Ocorrência"},
			{Header: "Data de liquidação", Expr: ts("t.settled_at"), Kind: kindTimestamp, Width: 20},
			{Header: "Data de competência", Expr: "t.competence_date::text", Kind: kindDate, Width: 14},
			{Header: "Cliente", Expr: clientNameExpr, Kind: kindText, Width: 30},
			{Header: "Empresa", Expr: companyNameExpr, Kind: kindText, Width: 30, PDFWidth: 30},
			{Header: "Conta", Expr: "fa.display_name", Kind: kindText, Width: 26, PDFWidth: 24},
			{Header: "Instituição", Expr: "fa.institution_name", Kind: kindText, Width: 22},
			{Header: "Sentido", Expr: "t.direction", Kind: kindLabel, Labels: directionLabels, Width: 10, PDFWidth: 12},
			{Header: "Tipo", Expr: "t.kind", Kind: kindLabel, Labels: kindLabels, Width: 16, PDFWidth: 17},
			{Header: "Valor bruto", Expr: "t.gross_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 23, PDFTitle: "Bruto", Total: true},
			{Header: "Valor líquido", Expr: "t.net_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 23, PDFTitle: "Líquido", Total: true},
			{Header: "Taxa", Expr: "t.fee_amount::text", Kind: kindMoney, Width: 18, PDFWidth: 19, Total: true},
			{Header: "Imposto", Expr: "t.tax_amount::text", Kind: kindMoney, Width: 18, PDFWidth: 19, Total: true},
			{Header: "Desconto", Expr: "t.discount_amount::text", Kind: kindMoney, Width: 18, Total: true},
			{Header: "Moeda", Expr: "t.currency::text", Kind: kindID, Width: 8, PDFWidth: 10},
			{Header: "Contraparte", Expr: "t.counterparty_name", Kind: kindText, Width: 30},
			{Header: "Documento da contraparte", Expr: "t.counterparty_tax_id", Kind: kindText, Width: 20},
			{Header: "Descrição", Expr: "t.description", Kind: kindText, Width: 40, PDFWidth: 40},
			{Header: "Parcela", Expr: "t.installment_number::text", Kind: kindInt, Width: 9},
			{Header: "Total de parcelas", Expr: "t.installment_total::text", Kind: kindInt, Width: 9},
			{Header: "Referência externa", Expr: "t.external_reference", Kind: kindText, Width: 24},
			{Header: "Situação", Expr: "t.status", Kind: kindLabel, Labels: statusLabels, Width: 12, PDFWidth: 15},
			{Header: "Situação de conciliação", Expr: "t.reconciliation_status", Kind: kindLabel, Labels: reconciliationLabels, Width: 26},
			{Header: "Tipo de origem", Expr: "t.source_kind", Kind: kindLabel, Labels: sourceKindLabels, Width: 12},
			{Header: "Sistema de origem", Expr: "t.source_system", Kind: kindText, Width: 20},
			{Header: "Registro de origem", Expr: "t.source_record_id", Kind: kindText, Width: 34, PDFWidth: 33, PDFTitle: "Registro de origem"},
			{Header: "Registro bruto", Expr: "t.raw_record_id::text", Kind: kindID, Width: 38},
			{Header: "Ingestão", Expr: "t.ingestion_id::text", Kind: kindID, Width: 38},
		},
		From: `transactions t
			LEFT JOIN clients cl ON cl.id = t.client_id
			LEFT JOIN companies co ON co.id = t.company_id
			LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id`,
		Where:          where,
		Args:           args,
		OrderBy:        "t.occurred_at, COALESCE(t.source_sequence, 0), t.id",
		CurrencyExpr:   "t.currency::text",
		DirectionExpr:  "t.direction",
		SourceKindExpr: "t.source_kind",
		IngestionExpr:  "t.ingestion_id::text",
		Sources: []Source{
			{Table: "transactions", Description: "Transações do núcleo financeiro, cada uma ligada ao registro bruto de origem (raw_records)"},
		},
		Methodology: "Listagem das transações do núcleo financeiro selecionadas pelos mesmos filtros da tela de " +
			"transações, no escopo de clientes de quem solicitou, ordenadas por data da ocorrência e identificador. " +
			"Os valores são os registrados na origem (arquivo importado, integração ou lançamento manual), com seis " +
			"casas decimais e sem nenhum ajuste, rateio ou conversão de moeda. Valores são magnitudes; o sentido " +
			"(entrada ou saída) está em coluna própria. Cada linha traz o sistema e o registro de origem e o " +
			"identificador do registro bruto preservado.",
		Limitations: "Valores exibidos como importados, sem conciliação: a situação de conciliação reflete apenas o " +
			"estado atual do registro. Líquido, taxa, imposto e desconto vazios significam valor desconhecido na " +
			"origem, não zero. Moedas diferentes não são somadas nem convertidas. Transações excluídas logicamente " +
			"não entram. O arquivo retrata os dados no momento da geração.",
	}
}

// commonWhere monta as condições dos tipos que não são transações, a partir dos campos comuns
// lidos pelo txfilter. cols mapeia cada filtro à coluna SQL correspondente.
func commonWhere(f txfilter.Filter, cols map[string]string, base []string) (string, []any) {
	conds := append([]string{}, base...)
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.ClientID != nil && cols["client_id"] != "" {
		conds = append(conds, cols["client_id"]+" = "+next(*f.ClientID))
	}
	if f.CompanyID != nil && cols["company_id"] != "" {
		conds = append(conds, cols["company_id"]+" = "+next(*f.CompanyID))
	}
	if f.FinancialAccountID != nil && cols["financial_account_id"] != "" {
		conds = append(conds, cols["financial_account_id"]+" = "+next(*f.FinancialAccountID))
	}
	if f.IngestionID != nil && cols["ingestion_id"] != "" {
		conds = append(conds, cols["ingestion_id"]+" = "+next(*f.IngestionID))
	}
	if col := cols["occurred_at"]; col != "" {
		if f.DateFrom != nil {
			conds = append(conds, col+" >= "+next(f.DateFrom.UTC()))
		}
		if f.DateTo != nil {
			conds = append(conds, col+" < "+next(f.DateTo.UTC()))
		}
	}
	if len(f.Directions) > 0 && cols["direction"] != "" {
		conds = append(conds, cols["direction"]+" = ANY("+next(f.Directions)+"::text[])")
	}
	if len(f.SourceKinds) > 0 && cols["source_kind"] != "" {
		conds = append(conds, cols["source_kind"]+" = ANY("+next(f.SourceKinds)+"::text[])")
	}
	if f.Currency != "" && cols["currency"] != "" {
		conds = append(conds, cols["currency"]+" = "+next(f.Currency))
	}
	if len(conds) == 0 {
		return "TRUE", args
	}
	return strings.Join(conds, " AND "), args
}

func appendList(where string, args []any, col string, values []string) (string, []any) {
	if len(values) == 0 {
		return where, args
	}
	args = append(args, values)
	return where + fmt.Sprintf(" AND %s = ANY($%d::text[])", col, len(args)), args
}

func movementsDataset(f exportFilter) dataset {
	where, args := commonWhere(f.Tx, map[string]string{
		"client_id": "m.client_id", "company_id": "m.company_id", "financial_account_id": "m.financial_account_id",
		"ingestion_id": "m.ingestion_id", "occurred_at": "m.occurred_at", "direction": "m.direction",
		"source_kind": "m.source_kind", "currency": "m.currency",
	}, nil)
	return dataset{
		Type:     TypeFinancialMovements,
		Title:    "Movimentações bancárias",
		FileSlug: "movimentacoes",
		Columns: []column{
			{Header: "Identificador", Expr: "m.id::text", Kind: kindID, Width: 38},
			{Header: "Data da movimentação", Expr: ts("m.occurred_at"), Kind: kindTimestamp, Width: 20, PDFWidth: 22, PDFTitle: "Data"},
			{Header: "Cliente", Expr: clientNameExpr, Kind: kindText, Width: 30},
			{Header: "Empresa", Expr: companyNameExpr, Kind: kindText, Width: 30, PDFWidth: 30},
			{Header: "Conta", Expr: "fa.display_name", Kind: kindText, Width: 26, PDFWidth: 26},
			{Header: "Instituição", Expr: "fa.institution_name", Kind: kindText, Width: 22},
			{Header: "Sentido", Expr: "m.direction", Kind: kindLabel, Labels: directionLabels, Width: 10, PDFWidth: 13},
			{Header: "Tipo de movimentação", Expr: "m.movement_type", Kind: kindText, Width: 18, PDFWidth: 20, PDFTitle: "Tipo"},
			{Header: "Valor", Expr: "m.amount::text", Kind: kindMoney, Width: 20, PDFWidth: 24, Total: true},
			{Header: "Moeda", Expr: "m.currency::text", Kind: kindID, Width: 8, PDFWidth: 10},
			{Header: "Saldo após", Expr: "m.balance_after::text", Kind: kindMoney, Width: 20, PDFWidth: 24},
			{Header: "Descrição", Expr: "m.description", Kind: kindText, Width: 40, PDFWidth: 50},
			{Header: "Número do documento", Expr: "m.document_number", Kind: kindText, Width: 20},
			{Header: "Contraparte", Expr: "m.counterparty_name", Kind: kindText, Width: 30},
			{Header: "Documento da contraparte", Expr: "m.counterparty_tax_id", Kind: kindText, Width: 20},
			{Header: "Transação vinculada", Expr: "m.transaction_id::text", Kind: kindID, Width: 38},
			{Header: "Extrato", Expr: "m.bank_statement_id::text", Kind: kindID, Width: 38},
			{Header: "Tipo de origem", Expr: "m.source_kind", Kind: kindLabel, Labels: sourceKindLabels, Width: 12},
			{Header: "Sistema de origem", Expr: "m.source_system", Kind: kindText, Width: 20},
			{Header: "Registro de origem", Expr: "m.source_record_id", Kind: kindText, Width: 34, PDFWidth: 38},
			{Header: "Registro bruto", Expr: "m.raw_record_id::text", Kind: kindID, Width: 38},
			{Header: "Ingestão", Expr: "m.ingestion_id::text", Kind: kindID, Width: 38},
		},
		From: `financial_movements m
			LEFT JOIN clients cl ON cl.id = m.client_id
			LEFT JOIN companies co ON co.id = m.company_id
			LEFT JOIN financial_accounts fa ON fa.id = m.financial_account_id`,
		Where:          where,
		Args:           args,
		OrderBy:        "m.occurred_at, COALESCE(m.source_sequence, 0), m.id",
		CurrencyExpr:   "m.currency::text",
		DirectionExpr:  "m.direction",
		SourceKindExpr: "m.source_kind",
		IngestionExpr:  "m.ingestion_id::text",
		Sources: []Source{
			{Table: "financial_movements", Description: "Lançamentos de extrato das contas financeiras, cada um ligado ao registro bruto de origem (raw_records)"},
		},
		Methodology: "Listagem dos lançamentos de extrato das contas financeiras no escopo de clientes de quem " +
			"solicitou, ordenados por data e identificador. O valor é a magnitude do lançamento, com seis casas " +
			"decimais, e o sentido (entrada ou saída) está em coluna própria; o saldo após o lançamento é o " +
			"informado pelo extrato, com sinal. Nenhum valor é ajustado ou convertido.",
		Limitations: "Lançamentos exibidos como importados, sem conciliação com as transações: a coluna de transação " +
			"vinculada só é preenchida quando o vínculo já existe. Saldo vazio significa que o extrato não informou o " +
			"saldo naquela linha, não saldo zero. Moedas diferentes não são somadas. O arquivo retrata os dados no " +
			"momento da geração.",
	}
}

func feesDataset(f exportFilter) dataset {
	where, args := commonWhere(f.Tx, map[string]string{
		"client_id": "pf.client_id", "company_id": "t.company_id", "financial_account_id": "t.financial_account_id",
		"ingestion_id": "t.ingestion_id", "occurred_at": "t.occurred_at", "direction": "t.direction",
		"currency": "pf.currency",
	}, []string{"t.deleted_at IS NULL"})
	where, args = appendList(where, args, "pf.fee_type", f.FeeTypes)
	return dataset{
		Type:     TypePaymentFees,
		Title:    "Taxas de pagamento",
		FileSlug: "taxas",
		Columns: []column{
			{Header: "Identificador", Expr: "pf.id::text", Kind: kindID, Width: 38},
			{Header: "Transação", Expr: "pf.transaction_id::text", Kind: kindID, Width: 38},
			{Header: "Data da transação", Expr: ts("t.occurred_at"), Kind: kindTimestamp, Width: 20, PDFWidth: 22, PDFTitle: "Data"},
			{Header: "Cliente", Expr: clientNameExpr, Kind: kindText, Width: 30},
			{Header: "Empresa", Expr: companyNameExpr, Kind: kindText, Width: 30, PDFWidth: 32},
			{Header: "Conta", Expr: "fa.display_name", Kind: kindText, Width: 26, PDFWidth: 26},
			{Header: "Sentido da transação", Expr: "t.direction", Kind: kindLabel, Labels: directionLabels, Width: 10, PDFWidth: 13, PDFTitle: "Sentido"},
			{Header: "Valor bruto da transação", Expr: "t.gross_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 24, PDFTitle: "Bruto da transação"},
			{Header: "Tipo de taxa", Expr: "pf.fee_type", Kind: kindLabel, Labels: feeTypeLabels, Width: 16, PDFWidth: 20},
			{Header: "Valor cobrado", Expr: "pf.charged_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 22, PDFTitle: "Cobrado", Total: true},
			{Header: "Alíquota cobrada", Expr: "pf.charged_rate::text", Kind: kindRate, Width: 14},
			{Header: "Valor esperado", Expr: "pf.expected_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 22, PDFTitle: "Esperado", Total: true},
			{Header: "Alíquota esperada", Expr: "pf.expected_rate::text", Kind: kindRate, Width: 14},
			{Header: "Base do valor esperado", Expr: "pf.expected_source", Kind: kindLabel, Labels: expectedSourceLabels, Width: 24, PDFWidth: 28, PDFTitle: "Base do esperado"},
			{Header: "Diferença", Expr: "pf.difference_amount::text", Kind: kindMoney, Width: 20, PDFWidth: 22, Total: true},
			{Header: "Moeda", Expr: "pf.currency::text", Kind: kindID, Width: 8, PDFWidth: 10},
			{Header: "Provedor", Expr: "pf.provider_key", Kind: kindText, Width: 18, PDFWidth: 20},
			{Header: "Sistema de origem", Expr: "t.source_system", Kind: kindText, Width: 20},
			{Header: "Registro de origem", Expr: "t.source_record_id", Kind: kindText, Width: 34},
			{Header: "Registro bruto", Expr: "pf.raw_record_id::text", Kind: kindID, Width: 38},
			{Header: "Ingestão", Expr: "t.ingestion_id::text", Kind: kindID, Width: 38},
		},
		From: `payment_fees pf
			JOIN transactions t ON t.id = pf.transaction_id AND t.client_id = pf.client_id
			LEFT JOIN clients cl ON cl.id = pf.client_id
			LEFT JOIN companies co ON co.id = t.company_id
			LEFT JOIN financial_accounts fa ON fa.id = t.financial_account_id`,
		Where:          where,
		Args:           args,
		OrderBy:        "t.occurred_at, COALESCE(t.source_sequence, 0), pf.id",
		CurrencyExpr:   "pf.currency::text",
		DirectionExpr:  "t.direction",
		SourceKindExpr: "t.source_kind",
		IngestionExpr:  "t.ingestion_id::text",
		Sources: []Source{
			{Table: "payment_fees", Description: "Taxas cobradas por transação, cada uma ligada ao registro bruto de origem (raw_records), com dados da transação em transactions"},
		},
		Methodology: "Listagem das taxas registradas por transação no escopo de clientes de quem solicitou, " +
			"ordenadas pela data da transação e pelo identificador da taxa. O valor cobrado é o informado pela " +
			"origem. Valor esperado, alíquota esperada e diferença só aparecem quando existe base documental " +
			"registrada (contrato, tabela de taxas ou documentação do provedor); o relatório não calcula valor " +
			"esperado por conta própria.",
		Limitations: "Taxas exibidas como importadas, sem auditoria: uma diferença listada não é, por si, cobrança " +
			"indevida. Valor esperado e diferença vazios significam que não há base de comparação registrada, não " +
			"diferença zero. Transações sem taxa informada não aparecem aqui, e taxa ausente significa taxa " +
			"desconhecida, não taxa zero. Taxas de transações excluídas logicamente não entram.",
	}
}

func stagingDataset(f exportFilter) dataset {
	where, args := commonWhere(f.Tx, map[string]string{
		"client_id": "s.client_id", "company_id": "i.company_id", "ingestion_id": "s.ingestion_id",
	}, nil)
	where, args = appendList(where, args, "s.validation_status", f.ValidationStatuses)
	const issues = `CASE WHEN jsonb_typeof(s.validation_errors) = 'array' THEN
		(SELECT string_agg(
			concat_ws(': ', nullif(e->>'field', ''), coalesce(nullif(e->>'message', ''), e->>'code')), '; '
			ORDER BY ord)
		 FROM jsonb_array_elements(s.validation_errors) WITH ORDINALITY AS x(e, ord)) END`
	const duplicateOf = `CASE
		WHEN s.duplicate_of_transaction_id IS NOT NULL THEN 'transação ' || s.duplicate_of_transaction_id::text
		WHEN s.duplicate_of_movement_id IS NOT NULL THEN 'movimentação ' || s.duplicate_of_movement_id::text
		WHEN s.duplicate_of_row_number IS NOT NULL THEN 'linha ' || s.duplicate_of_row_number::text END`
	return dataset{
		Type:     TypeStagingRecords,
		Title:    "Registros em staging",
		FileSlug: "staging",
		Columns: []column{
			{Header: "Identificador", Expr: "s.id::text", Kind: kindID, Width: 38},
			{Header: "Ingestão", Expr: "s.ingestion_id::text", Kind: kindID, Width: 38},
			{Header: "Arquivo", Expr: "i.file_name", Kind: kindText, Width: 30, PDFWidth: 36},
			{Header: "Cliente", Expr: clientNameExpr, Kind: kindText, Width: 30},
			{Header: "Empresa", Expr: companyNameExpr, Kind: kindText, Width: 30},
			{Header: "Tentativa", Expr: "s.attempt::text", Kind: kindInt, Width: 9},
			{Header: "Tabela", Expr: "s.table_index::text", Kind: kindInt, Width: 8, PDFWidth: 10},
			{Header: "Linha", Expr: "s.row_number::text", Kind: kindInt, Width: 8, PDFWidth: 11},
			{Header: "Situação de validação", Expr: "s.validation_status", Kind: kindLabel, Labels: validationLabels, Width: 14, PDFWidth: 18, PDFTitle: "Situação"},
			{Header: "Problemas", Expr: issues, Kind: kindText, Width: 60, PDFWidth: 80},
			{Header: "Registro de origem", Expr: "s.source_record_id", Kind: kindText, Width: 34, PDFWidth: 40},
			{Header: "Duplicata de", Expr: duplicateOf, Kind: kindID, Width: 46, PDFWidth: 46},
			{Header: "Transação promovida", Expr: "s.promoted_transaction_id::text", Kind: kindID, Width: 38},
			{Header: "Movimentação promovida", Expr: "s.promoted_movement_id::text", Kind: kindID, Width: 38},
			{Header: "Registro bruto", Expr: "s.raw_record_id::text", Kind: kindID, Width: 38},
			{Header: "Dados normalizados", Expr: "s.normalized::text", Kind: kindText, Width: 60},
			{Header: "Dados originais", Expr: "s.raw_payload::text", Kind: kindText, Width: 60},
		},
		From: `staging_records s
			JOIN ingestions i ON i.id = s.ingestion_id AND i.client_id = s.client_id
			LEFT JOIN clients cl ON cl.id = s.client_id
			LEFT JOIN companies co ON co.id = i.company_id`,
		Where:          where,
		Args:           args,
		OrderBy:        "s.table_index, s.row_number, s.id",
		CurrencyExpr:   "NULL::text",
		DirectionExpr:  "NULL::text",
		SourceKindExpr: "'file'::text",
		IngestionExpr:  "s.ingestion_id::text",
		Sources: []Source{
			{Table: "staging_records", Description: "Linhas do arquivo importado na área de staging, com o resultado da validação"},
		},
		Methodology: "Listagem das linhas de uma ingestão na área de staging, na ordem do arquivo (tabela e linha), " +
			"com a situação de validação, os problemas apontados, os dados originais da linha e os dados " +
			"normalizados em JSON. Linhas promovidas trazem o identificador do registro criado no núcleo e do " +
			"registro bruto.",
		Limitations: "Staging não é base oficial: linhas inválidas, duplicadas ou ainda não promovidas não produzem " +
			"efeito no núcleo financeiro. Os dados normalizados são a leitura do arquivo segundo o mapeamento " +
			"informado e podem mudar em um reprocessamento. O relatório não soma valores.",
	}
}
