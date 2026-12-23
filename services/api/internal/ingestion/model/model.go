// Package model define o contrato entre a normalização e o pipeline de ingestão:
// o mapeamento de colunas, o registro canônico e os problemas de validação.
//
// É um pacote só de tipos. Todo valor monetário é string decimal com ponto ("1234.560000").
package model

// Target é o destino das linhas de um arquivo, com os mesmos valores de ingestions.target.
type Target string

const (
	// TargetBankStatement promove as linhas para bank_statements + financial_movements.
	TargetBankStatement Target = "bank_statement"
	// TargetTransactions promove as linhas para transactions (+ payment_fees quando há taxa).
	TargetTransactions      Target = "transactions"
	TargetClients           Target = "clients"
	TargetCompanies         Target = "companies"
	TargetFinancialAccounts Target = "financial_accounts"
)

// Field é um campo canônico que uma coluna do arquivo pode alimentar.
type Field string

const (
	FieldOccurredAt        Field = "occurred_at"
	FieldSettledAt         Field = "settled_at"
	FieldCompetenceDate    Field = "competence_date"
	FieldDescription       Field = "description"
	FieldAmount            Field = "amount"
	FieldDebit             Field = "debit"
	FieldCredit            Field = "credit"
	FieldGrossAmount       Field = "gross_amount"
	FieldNetAmount         Field = "net_amount"
	FieldFeeAmount         Field = "fee_amount"
	FieldTaxAmount         Field = "tax_amount"
	FieldDiscountAmount    Field = "discount_amount"
	FieldBalanceAfter      Field = "balance_after"
	FieldDirection         Field = "direction"
	FieldKind              Field = "kind"
	FieldStatus            Field = "status"
	FieldCurrency          Field = "currency"
	FieldCounterpartyName  Field = "counterparty_name"
	FieldCounterpartyTaxID Field = "counterparty_tax_id"
	FieldExternalID        Field = "external_id"
	FieldExternalReference Field = "external_reference"
	FieldDocumentNumber    Field = "document_number"
	FieldInstallmentNumber Field = "installment_number"
	FieldInstallmentTotal  Field = "installment_total"
	FieldInstallment       Field = "installment"
	FieldMovementType      Field = "movement_type"
)

const (
	FieldLegalName          Field = "legal_name"
	FieldTradeName          Field = "trade_name"
	FieldTaxID              Field = "tax_id"
	FieldNotes              Field = "notes"
	FieldTaxRegime          Field = "tax_regime"
	FieldMainActivityCNAE   Field = "main_activity_cnae"
	FieldAddressStreet      Field = "address_street"
	FieldAddressNumber      Field = "address_number"
	FieldAddressComplement  Field = "address_complement"
	FieldAddressDistrict    Field = "address_district"
	FieldAddressCity        Field = "address_city"
	FieldAddressState       Field = "address_state"
	FieldAddressPostalCode  Field = "address_postal_code"
	FieldContactName        Field = "contact_name"
	FieldContactRole        Field = "contact_role"
	FieldContactEmail       Field = "contact_email"
	FieldContactPhone       Field = "contact_phone"
	FieldCompanyTaxID       Field = "company_tax_id"
	FieldAccountKind        Field = "account_kind"
	FieldDisplayName        Field = "display_name"
	FieldInstitutionName    Field = "institution_name"
	FieldInstitutionCode    Field = "institution_code"
	FieldBranch             Field = "branch"
	FieldAccountNumber      Field = "account_number"
	FieldOpeningBalance     Field = "opening_balance"
	FieldOpeningBalanceDate Field = "opening_balance_date"
)

// AllFields lista os campos canônicos na ordem em que a interface os oferece.
var AllFields = []Field{
	FieldOccurredAt, FieldSettledAt, FieldCompetenceDate, FieldDescription,
	FieldAmount, FieldDebit, FieldCredit, FieldGrossAmount, FieldNetAmount,
	FieldFeeAmount, FieldTaxAmount, FieldDiscountAmount, FieldBalanceAfter,
	FieldDirection, FieldKind, FieldStatus, FieldCurrency,
	FieldCounterpartyName, FieldCounterpartyTaxID,
	FieldExternalID, FieldExternalReference, FieldDocumentNumber,
	FieldInstallmentNumber, FieldInstallmentTotal, FieldInstallment, FieldMovementType,
}

// AmountMode diz como o valor e o sentido da linha são obtidos.
type AmountMode string

const (
	// AmountSigned usa a coluna "amount": negativo é saída, positivo é entrada.
	AmountSigned AmountMode = "signed"
	// AmountDebitCredit usa as colunas "debit" e "credit", cada uma com a magnitude.
	AmountDebitCredit AmountMode = "debit_credit"
	// AmountDirectionColumn usa "amount" (ou "gross_amount") como magnitude e a coluna "direction" para o sentido.
	AmountDirectionColumn AmountMode = "direction_column"
	// AmountAllInflow trata toda linha como entrada (relatório de vendas, por exemplo).
	AmountAllInflow AmountMode = "all_inflow"
	// AmountAllOutflow trata toda linha como saída.
	AmountAllOutflow AmountMode = "all_outflow"
)

// Mapping é o mapeamento de colunas escolhido para uma tabela, persistido em ingestions.column_mapping.
type Mapping struct {
	// Table é o índice da tabela escolhida em parsed.File.Tables.
	Table int `json:"table"`
	// HeaderRow é o índice da linha de cabeçalho em Rows; -1 quando a tabela não tem cabeçalho.
	// As linhas de dados são as posteriores a HeaderRow.
	HeaderRow int `json:"header_row"`
	// Columns associa cada campo canônico ao índice da coluna que o alimenta.
	Columns map[Field]int `json:"columns"`
	// AmountMode define a leitura de valor e sentido.
	AmountMode AmountMode `json:"amount_mode"`
	// DateFormat é "dmy", "mdy", "ymd" ou vazio para detecção automática.
	DateFormat string `json:"date_format,omitempty"`
	// DecimalStyle é "br" (1.234,56), "us" (1,234.56) ou vazio para detecção automática.
	DecimalStyle string `json:"decimal_style,omitempty"`
	// DefaultCurrency vale para linhas sem coluna de moeda. Vazio significa BRL.
	DefaultCurrency string `json:"default_currency,omitempty"`
	// DefaultKind vale para linhas sem coluna de tipo (somente destino transactions). Vazio significa "other".
	DefaultKind string `json:"default_kind,omitempty"`
	// Timezone é o fuso das datas sem horário do arquivo. Vazio significa America/Sao_Paulo.
	Timezone string `json:"timezone,omitempty"`
	// SkipRows lista índices de linhas de Rows a ignorar (totais, rodapés).
	SkipRows []int `json:"skip_rows,omitempty"`
}

// Suggestion é o mapeamento sugerido automaticamente para uma tabela, com a justificativa de cada coluna.
type Suggestion struct {
	Mapping Mapping `json:"mapping"`
	// Confidence vai de 0 a 1 e mede o quanto os cabeçalhos e o conteúdo sustentam a sugestão.
	Confidence float64 `json:"confidence"`
	// Complete é verdadeiro quando os campos obrigatórios do destino estão todos mapeados.
	Complete bool `json:"complete"`
	// Missing lista os campos obrigatórios ainda sem coluna.
	Missing []Field `json:"missing,omitempty"`
	// Reasons explica, por campo, por que a coluna foi escolhida.
	Reasons map[Field]string `json:"reasons,omitempty"`
}

// Severity é a gravidade de um problema de validação.
type Severity string

const (
	// SeverityError torna a linha inválida: ela não pode ser promovida.
	SeverityError Severity = "error"
	// SeverityWarning mantém a linha promovível, mas sinalizada.
	SeverityWarning Severity = "warning"
)

// Issue é um problema de validação de uma linha, persistido em staging_records.validation_errors.
type Issue struct {
	Field    Field    `json:"field,omitempty"`
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	Severity Severity `json:"severity"`
}

// Códigos de problema usados pela normalização e pelo pipeline.
const (
	CodeRequired           = "required"
	CodeInvalidDate        = "invalid_date"
	CodeAmbiguousDate      = "ambiguous_date"
	CodeInvalidAmount      = "invalid_amount"
	CodeAmbiguousAmount    = "ambiguous_amount"
	CodeTooManyDecimals    = "too_many_decimals"
	CodeOutOfRange         = "out_of_range"
	CodeInvalidDirection   = "invalid_direction"
	CodeInvalidKind        = "invalid_kind"
	CodeInvalidStatus      = "invalid_status"
	CodeInvalidCurrency    = "invalid_currency"
	CodeInvalidTaxID       = "invalid_tax_id"
	CodeInvalidInstallment = "invalid_installment"
	CodeIdentityMismatch   = "identity_mismatch"
	CodeZeroAmount         = "zero_amount"
	CodeFutureDate         = "future_date"
	CodeDebitAndCredit     = "debit_and_credit"
	CodeCurrencyMismatch   = "currency_mismatch"
	CodeOCRUnconfirmed     = "ocr_unconfirmed"
	CodeDuplicateInFile    = "duplicate_in_file"
	CodeDuplicateInLedger  = "duplicate_in_ledger"
	CodeBalanceBreak       = "balance_break"
	// CodeExternalIDConflict: o identificador externo da linha já existe no núcleo com outro conteúdo.
	CodeExternalIDConflict = "external_id_conflict"
)

const (
	CodeInvalidValue  = "invalid_value"
	CodeInvalidFormat = "invalid_format"
	CodeTooLong       = "too_long"
	CodeNotFound      = "not_found"
	CodeNotPromoted   = "not_promoted"
)

// Normalized é o registro canônico de uma linha, persistido em staging_records.normalized.
//
// Valores monetários são magnitudes não negativas em string decimal; o sentido fica em Direction.
// Ponteiro nulo significa "desconhecido" (BR-005): nunca é trocado por zero.
type Normalized struct {
	Target Target `json:"target"`

	// OccurredAt é o fato gerador em RFC 3339 UTC.
	OccurredAt string `json:"occurred_at"`
	// SettledAt é a liquidação em RFC 3339 UTC, quando informada.
	SettledAt *string `json:"settled_at,omitempty"`
	// CompetenceDate é a data civil de competência (AAAA-MM-DD) no fuso do arquivo.
	CompetenceDate string `json:"competence_date"`

	Direction string `json:"direction"`
	// Kind só é usado no destino transactions.
	Kind string `json:"kind,omitempty"`
	// Status só é usado no destino transactions.
	Status string `json:"status,omitempty"`
	// MovementType só é usado no destino bank_statement (TRNTYPE do OFX ou histórico do banco).
	MovementType string `json:"movement_type,omitempty"`

	// Amount é a magnitude da linha: valor do lançamento (bank_statement) ou valor bruto (transactions).
	Amount         string  `json:"amount"`
	NetAmount      *string `json:"net_amount,omitempty"`
	FeeAmount      *string `json:"fee_amount,omitempty"`
	TaxAmount      *string `json:"tax_amount,omitempty"`
	DiscountAmount *string `json:"discount_amount,omitempty"`
	// BalanceAfter é o saldo após o lançamento, com sinal, quando o extrato informa.
	BalanceAfter *string `json:"balance_after,omitempty"`
	Currency     string  `json:"currency"`

	Description       string  `json:"description"`
	CounterpartyName  *string `json:"counterparty_name,omitempty"`
	CounterpartyTaxID *string `json:"counterparty_tax_id,omitempty"`
	ExternalID        *string `json:"external_id,omitempty"`
	ExternalReference *string `json:"external_reference,omitempty"`
	DocumentNumber    *string `json:"document_number,omitempty"`
	InstallmentNumber *int    `json:"installment_number,omitempty"`
	InstallmentTotal  *int    `json:"installment_total,omitempty"`
}

// Identity é a identidade idempotente de uma linha dentro do cliente.
type Identity struct {
	// SourceSystem identifica a origem lógica: "file:<id da conta>" quando há conta, "file:<id da empresa>" quando não há.
	SourceSystem string `json:"source_system"`
	// SourceRecordID é o identificador do registro na origem: o id externo quando existe,
	// ou o hash de conteúdo seguido de "#<ordinal>" quando não existe.
	SourceRecordID string `json:"source_record_id"`
	// IdempotencyKey é o SHA-256 hexadecimal de SourceSystem + "\n" + SourceRecordID.
	IdempotencyKey string `json:"idempotency_key"`
	// ContentHash é o SHA-256 hexadecimal do conteúdo canônico da linha, independente do ordinal.
	ContentHash string `json:"content_hash"`
}
