package normalize

import (
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

// Códigos de problema próprios da normalização, além dos definidos em model.
const (
	// CodeNegativeReversal (warning): valor negativo onde o modo não esperava sinal ("tudo entrada",
	// "tudo saída", coluna de crédito ou coluna de sentido). A linha é tratada como estorno, no sentido oposto.
	CodeNegativeReversal = "negative_reversal"
	// CodeNetAboveGross (warning): valor líquido maior que o bruto.
	CodeNetAboveGross = "net_above_gross"
	// CodeSettledBeforeOccurred (warning): liquidação anterior ao fato gerador.
	CodeSettledBeforeOccurred = "settled_before_occurred"
	// CodeInvalidMapping (error): mapeamento incoerente, coluna inexistente ou configuração inválida.
	CodeInvalidMapping = "invalid_mapping"
)

// ReasonSkipRows é a chave de Suggestion.Reasons que explica as linhas propostas em SkipRows.
const ReasonSkipRows model.Field = "skip_rows"

// Sentidos e valores padrão do registro canônico.
const (
	DirectionInflow  = "inflow"
	DirectionOutflow = "outflow"
	DefaultCurrency  = "BRL"
	DefaultKind      = "other"
	DefaultStatus    = "pending"
)

// FieldInfo descreve um campo canônico para a tela de mapeamento.
type FieldInfo struct {
	Key   model.Field `json:"key"`
	Label string      `json:"label"`
	// Required marca o campo sempre exigido pelo destino. A exigência das colunas de valor depende
	// do modo de valor e é conferida por CheckMapping.
	Required    bool   `json:"required"`
	Description string `json:"description"`
}

var bankStatementFields = []FieldInfo{
	{model.FieldOccurredAt, "Data do lançamento", true, "Data (e hora, se houver) em que o lançamento ocorreu na conta."},
	{model.FieldDescription, "Histórico", false, "Texto do lançamento como aparece no extrato."},
	{model.FieldAmount, "Valor", true, "Valor do lançamento. Obrigatório, exceto no modo de colunas separadas de débito e crédito."},
	{model.FieldDebit, "Débito (saída)", false, "Coluna com os valores de saída, no modo de débito e crédito em colunas separadas."},
	{model.FieldCredit, "Crédito (entrada)", false, "Coluna com os valores de entrada, no modo de débito e crédito em colunas separadas."},
	{model.FieldDirection, "Sentido (D/C)", false, "Coluna que diz se o lançamento é débito ou crédito, no modo de valor com coluna de sentido."},
	{model.FieldBalanceAfter, "Saldo após o lançamento", false, "Saldo informado pelo banco na linha. Nunca é usado como valor do lançamento."},
	{model.FieldMovementType, "Tipo de lançamento", false, "Classificação dada pelo banco (PIX, TED, tarifa...). Texto livre."},
	{model.FieldDocumentNumber, "Número do documento", false, "Número de documento, cheque ou referência do banco."},
	{model.FieldExternalID, "Identificador único", false, "Identificador único do lançamento na origem. Só mapeie se o valor nunca se repete entre lançamentos distintos."},
	{model.FieldCounterpartyName, "Contraparte", false, "Nome de quem pagou ou recebeu."},
	{model.FieldCounterpartyTaxID, "CPF/CNPJ da contraparte", false, "Documento da contraparte. Valores mascarados ou inválidos ficam em branco."},
	{model.FieldCurrency, "Moeda", false, "Código ISO 4217 da moeda. Sem coluna, vale a moeda padrão do mapeamento."},
}

var transactionFields = []FieldInfo{
	{model.FieldOccurredAt, "Data da transação", true, "Data (e hora, se houver) do fato gerador: venda, cobrança ou pagamento."},
	{model.FieldSettledAt, "Data de liquidação", false, "Data em que o valor foi efetivamente liquidado ou creditado."},
	{model.FieldCompetenceDate, "Data de competência", false, "Competência contábil. Sem coluna, é a data da transação no fuso do arquivo."},
	{model.FieldDescription, "Descrição", false, "Descrição da transação."},
	{model.FieldGrossAmount, "Valor bruto", true, "Valor bruto da transação. Obrigatório (ou a coluna \"Valor\"), exceto no modo de débito e crédito em colunas separadas."},
	{model.FieldAmount, "Valor", false, "Valor único da transação, lido como valor bruto quando não há coluna de valor bruto."},
	{model.FieldNetAmount, "Valor líquido", false, "Valor líquido informado pela origem. Nunca é calculado a partir do bruto."},
	{model.FieldFeeAmount, "Taxa", false, "Taxa ou tarifa cobrada na transação."},
	{model.FieldTaxAmount, "Imposto", false, "Imposto retido na transação."},
	{model.FieldDiscountAmount, "Desconto", false, "Desconto concedido na transação."},
	{model.FieldDebit, "Débito (saída)", false, "Coluna com os valores de saída, no modo de débito e crédito em colunas separadas."},
	{model.FieldCredit, "Crédito (entrada)", false, "Coluna com os valores de entrada, no modo de débito e crédito em colunas separadas."},
	{model.FieldDirection, "Sentido (D/C)", false, "Coluna que diz se a transação é entrada ou saída, no modo de valor com coluna de sentido."},
	{model.FieldKind, "Tipo", false, "Venda, cobrança, pagamento, estorno, chargeback, transferência, taxa, imposto, antecipação, liquidação ou ajuste."},
	{model.FieldStatus, "Situação", false, "Pendente, liquidada, cancelada, estornada ou em disputa. Sem coluna, a transação entra como pendente."},
	{model.FieldCurrency, "Moeda", false, "Código ISO 4217 da moeda. Sem coluna, vale a moeda padrão do mapeamento."},
	{model.FieldCounterpartyName, "Cliente ou contraparte", false, "Nome do cliente, pagador ou favorecido."},
	{model.FieldCounterpartyTaxID, "CPF/CNPJ da contraparte", false, "Documento da contraparte. Valores mascarados ou inválidos ficam em branco."},
	{model.FieldExternalID, "Identificador da transação", false, "Identificador único da transação na origem (id, NSU, TID). Só mapeie se o valor nunca se repete entre transações distintas."},
	{model.FieldExternalReference, "Referência externa", false, "Número do pedido, da cobrança ou outra referência da origem."},
	{model.FieldInstallment, "Parcela (3/12)", false, "Parcela e total na mesma coluna, como \"3/12\" ou \"parcela 3 de 12\"."},
	{model.FieldInstallmentNumber, "Número da parcela", false, "Número da parcela, em coluna própria."},
	{model.FieldInstallmentTotal, "Total de parcelas", false, "Quantidade total de parcelas, em coluna própria. Exige também o número da parcela."},
}

// Fields devolve os campos canônicos que o destino aceita, na ordem de exibição, com rótulos em português.
// Destino desconhecido devolve lista vazia.
func Fields(target model.Target) []FieldInfo {
	var source []FieldInfo
	switch target {
	case model.TargetBankStatement:
		source = bankStatementFields
	case model.TargetTransactions:
		source = transactionFields
	}
	out := make([]FieldInfo, len(source))
	copy(out, source)
	return out
}

func applicable(target model.Target, field model.Field) bool {
	source := transactionFields
	if target == model.TargetBankStatement {
		source = bankStatementFields
	} else if target != model.TargetTransactions {
		return false
	}
	for _, info := range source {
		if info.Key == field {
			return true
		}
	}
	return false
}

func fieldLabel(target model.Target, field model.Field) string {
	for _, info := range Fields(target) {
		if info.Key == field {
			return info.Label
		}
	}
	return string(field)
}

// AmountModes devolve os modos de leitura de valor e sentido aceitos pelo destino.
func AmountModes(target model.Target) []struct {
	Key   model.AmountMode
	Label string
} {
	if target != model.TargetBankStatement && target != model.TargetTransactions {
		return []struct {
			Key   model.AmountMode
			Label string
		}{}
	}
	return []struct {
		Key   model.AmountMode
		Label string
	}{
		{model.AmountSigned, "Uma coluna de valor com sinal (negativo é saída)"},
		{model.AmountDebitCredit, "Colunas separadas de débito e crédito"},
		{model.AmountDirectionColumn, "Coluna de valor e coluna de sentido (D/C)"},
		{model.AmountAllInflow, "Todas as linhas são entradas"},
		{model.AmountAllOutflow, "Todas as linhas são saídas"},
	}
}

func validAmountMode(mode model.AmountMode) bool {
	switch mode {
	case model.AmountSigned, model.AmountDebitCredit, model.AmountDirectionColumn,
		model.AmountAllInflow, model.AmountAllOutflow:
		return true
	}
	return false
}

// mainAmountField é a coluna de onde sai o valor da linha nos modos de coluna única.
func mainAmountField(target model.Target, m model.Mapping) model.Field {
	if target == model.TargetTransactions {
		if _, ok := m.Columns[model.FieldGrossAmount]; ok {
			return model.FieldGrossAmount
		}
		if _, ok := m.Columns[model.FieldAmount]; ok {
			return model.FieldAmount
		}
		return model.FieldGrossAmount
	}
	return model.FieldAmount
}

var directionWords = map[string]string{
	"d": DirectionOutflow, "db": DirectionOutflow, "dr": DirectionOutflow, "deb": DirectionOutflow,
	"debito": DirectionOutflow, "debit": DirectionOutflow, "saida": DirectionOutflow,
	"out": DirectionOutflow, "outflow": DirectionOutflow, "-": DirectionOutflow, "despesa": DirectionOutflow,
	"c": DirectionInflow, "cr": DirectionInflow, "cred": DirectionInflow,
	"credito": DirectionInflow, "credit": DirectionInflow, "entrada": DirectionInflow,
	"in": DirectionInflow, "inflow": DirectionInflow, "+": DirectionInflow, "receita": DirectionInflow,
}

func parseDirection(raw string) (string, bool) {
	text := strings.Trim(fold(amountRuneReplacer.Replace(raw)), " .()")
	direction, ok := directionWords[text]
	return direction, ok
}

var kindWords = map[string]string{
	"sale": "sale", "sales": "sale", "venda": "sale", "vendas": "sale",
	"charge": "charge", "cobranca": "charge", "cobrancas": "charge",
	"payment": "payment", "pagamento": "payment", "pagamentos": "payment", "pagto": "payment", "pgto": "payment",
	"refund": "refund", "estorno": "refund", "reembolso": "refund", "devolucao": "refund",
	"chargeback": "chargeback", "charge back": "chargeback", "contestacao": "chargeback",
	"transfer": "transfer", "transferencia": "transfer", "transf": "transfer",
	"fee": "fee", "taxa": "fee", "taxas": "fee", "tarifa": "fee", "tarifas": "fee",
	"tax": "tax", "imposto": "tax", "impostos": "tax", "tributo": "tax",
	"advance": "advance", "antecipacao": "advance", "anticipation": "advance",
	"settlement": "settlement", "liquidacao": "settlement", "repasse": "settlement", "payout": "settlement",
	"adjustment": "adjustment", "ajuste": "adjustment", "ajustes": "adjustment",
	"other": "other", "outro": "other", "outros": "other", "outra": "other", "outras": "other",
}

func parseKind(raw string) (string, bool) {
	kind, ok := kindWords[keyOf(raw)]
	return kind, ok
}

func canonicalKind(kind string) bool {
	canonical, ok := kindWords[kind]
	return ok && canonical == kind
}

// "Aprovada" e "autorizada" ficam de fora de propósito: autorização não é liquidação.
var statusWords = map[string]string{
	"pending": "pending", "pendente": "pending", "aguardando": "pending", "aguardando pagamento": "pending",
	"em aberto": "pending", "aberto": "pending", "aberta": "pending", "a receber": "pending",
	"em processamento": "pending", "processando": "pending", "agendado": "pending", "agendada": "pending",
	"settled": "settled", "paid": "settled", "pago": "settled", "paga": "settled",
	"liquidado": "settled", "liquidada": "settled", "recebido": "settled", "recebida": "settled",
	"confirmado": "settled", "confirmada": "settled", "compensado": "settled", "compensada": "settled",
	"concluido": "settled", "concluida": "settled", "completed": "settled",
	"canceled": "canceled", "cancelled": "canceled", "cancelado": "canceled", "cancelada": "canceled",
	"refunded": "refunded", "estornado": "refunded", "estornada": "refunded",
	"reembolsado": "refunded", "reembolsada": "refunded", "devolvido": "refunded", "devolvida": "refunded",
	"disputed": "disputed", "em disputa": "disputed", "disputa": "disputed", "contestado": "disputed",
	"contestada": "disputed", "em contestacao": "disputed", "chargeback": "disputed",
}

func parseStatus(raw string) (string, bool) {
	status, ok := statusWords[keyOf(raw)]
	return status, ok
}

var currencyAliases = map[string]string{
	"R$": "BRL", "REAL": "BRL", "REAIS": "BRL", "US$": "USD", "U$": "USD", "€": "EUR", "£": "GBP",
}

// parseCurrency devolve o código ISO 4217 em maiúsculas.
func parseCurrency(raw string) (string, bool) {
	text := strings.ToUpper(strings.TrimSpace(amountRuneReplacer.Replace(raw)))
	if alias, ok := currencyAliases[text]; ok {
		return alias, true
	}
	if len(text) == 3 && isoCurrencies[text] {
		return text, true
	}
	return "", false
}

// isoCurrencies são os códigos ISO 4217 de moedas em circulação.
var isoCurrencies = func() map[string]bool {
	codes := strings.Fields(`
		AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP BYN BZD
		CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP GMD
		GNF GTQ GYD HKD HNL HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD KZT
		LAK LBP LKR LRD LSL LYD MAD MDL MGA MKD MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR
		NZD OMR PAB PEN PGK PHP PKR PLN PYG QAR RON RSD RUB RWF SAR SBD SCR SDG SEK SGD SHP SLE SOS SRD SSP
		STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS UAH UGX USD UYU UZS VES VND VUV WST XAF XCD XOF
		XPF YER ZAR ZMW ZWG`)
	set := make(map[string]bool, len(codes))
	for _, code := range codes {
		set[code] = true
	}
	return set
}()
