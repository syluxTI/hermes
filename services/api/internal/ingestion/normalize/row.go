package normalize

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

// Options são os parâmetros da normalização que não fazem parte do mapeamento de colunas.
type Options struct {
	Target model.Target
	// Now é o instante de referência para sinalizar data futura. Zero significa time.Now().
	Now time.Time
	// IdentityTolerance é a tolerância da identidade de BR-004. Zero ou negativa significa 0.01.
	IdentityTolerance decimal.Decimal
	// AccountCurrency é a moeda da conta de destino. Quando informada, linha em outra moeda é erro.
	AccountCurrency string
}

var (
	defaultIdentityTolerance = decimal.New(1, -2)
	minimumDate              = time.Date(1990, time.January, 1, 0, 0, 0, 0, time.UTC)
)

func (o Options) now() time.Time {
	if o.Now.IsZero() {
		return time.Now()
	}
	return o.Now
}

func (o Options) tolerance() decimal.Decimal {
	if o.IdentityTolerance.Sign() <= 0 {
		return defaultIdentityTolerance
	}
	return o.IdentityTolerance
}

// issues acumula os problemas de uma linha.
type issues []model.Issue

func (i *issues) fail(field model.Field, code, format string, args ...any) {
	*i = append(*i, model.Issue{Field: field, Code: code, Message: fmt.Sprintf(format, args...), Severity: model.SeverityError})
}

func (i *issues) warn(field model.Field, code, format string, args ...any) {
	*i = append(*i, model.Issue{Field: field, Code: code, Message: fmt.Sprintf(format, args...), Severity: model.SeverityWarning})
}

// quote devolve o texto original abreviado, para citar em mensagem.
func quote(raw string) string {
	return "\"" + cleanText(raw, 40) + "\""
}

func amountCode(err error) string {
	switch {
	case errors.Is(err, ErrAmbiguousAmount):
		return model.CodeAmbiguousAmount
	case errors.Is(err, ErrTooManyDecimals):
		return model.CodeTooManyDecimals
	case errors.Is(err, ErrOutOfRange):
		return model.CodeOutOfRange
	default:
		return model.CodeInvalidAmount
	}
}

func amountMessage(raw string, err error) string {
	switch {
	case errors.Is(err, ErrAmbiguousAmount):
		return fmt.Sprintf("O valor %s pode ser milhar ou decimal. Informe o separador decimal do arquivo no mapeamento.", quote(raw))
	case errors.Is(err, ErrTooManyDecimals):
		return fmt.Sprintf("O valor %s tem mais de %d casas decimais e não é arredondado na importação.", quote(raw), MaxDecimalPlaces)
	case errors.Is(err, ErrOutOfRange):
		return fmt.Sprintf("O valor %s tem mais de %d dígitos inteiros e não cabe no formato suportado.", quote(raw), MaxIntegerDigits)
	default:
		return fmt.Sprintf("%s não é um valor monetário reconhecível.", quote(raw))
	}
}

func loadLocation(name string) (*time.Location, error) {
	if strings.TrimSpace(name) == "" {
		return defaultLocation(), nil
	}
	return time.LoadLocation(strings.TrimSpace(name))
}

// rowReader lê as células de uma linha conforme o mapeamento.
type rowReader struct {
	cells    []string
	mapping  model.Mapping
	opts     Options
	target   model.Target
	loc      *time.Location
	currency string
	// mainSign é o sinal do valor principal como escrito, nos modos em que o sinal tem significado
	// (coluna única sem coluna de sentido); zero quando não se aplica.
	mainSign int
	issues   issues
}

// cell devolve o texto da coluna mapeada para o campo. Coluna não mapeada, campo que o destino
// não aceita e linha mais curta que o índice devolvem texto vazio.
func (r *rowReader) cell(field model.Field) string {
	if !applicable(r.target, field) {
		return ""
	}
	index, ok := r.mapping.Columns[field]
	if !ok || index < 0 || index >= len(r.cells) {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(r.cells[index], "\u00a0", " "))
}

func (r *rowReader) label(field model.Field) string {
	return fieldLabel(r.target, field)
}

// money lê um valor com sinal. present é falso quando a célula está vazia; ok é falso quando a
// célula tem conteúdo que não pôde ser lido (o problema já foi registrado).
func (r *rowReader) money(field model.Field) (value decimal.Decimal, present, ok bool) {
	raw := r.cell(field)
	scanned, err := scanAmount(raw)
	if errors.Is(err, ErrEmptyValue) {
		return decimal.Decimal{}, false, true
	}
	if err == nil {
		value, err = scanned.resolve(r.mapping.DecimalStyle)
	}
	if err != nil {
		r.issues.fail(field, amountCode(err), "%s: %s", r.label(field), amountMessage(raw, err))
		return decimal.Decimal{}, true, false
	}
	if scanned.currency != "" && r.currency != "" && scanned.currency != r.currency {
		r.issues.fail(field, model.CodeCurrencyMismatch,
			"%s: o valor %s está em %s, mas a linha é em %s. Moedas diferentes não são convertidas na importação.",
			r.label(field), quote(raw), scanned.currency, r.currency)
		return decimal.Decimal{}, true, false
	}
	return value, true, true
}

// civilDate é uma data civil no fuso do arquivo.
type civilDate struct{ year, month, day int }

func (c civilDate) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", c.year, c.month, c.day)
}

// date lê uma data. ok é falso quando a célula está vazia (present falso) ou é inválida.
func (r *rowReader) date(field model.Field) (instant time.Time, civil civilDate, present, ok bool) {
	raw := r.cell(field)
	scanned, err := scanDate(raw, r.mapping.DateFormat)
	switch {
	case errors.Is(err, ErrEmptyValue):
		return time.Time{}, civilDate{}, false, false
	case errors.Is(err, ErrAmbiguousDate):
		r.issues.fail(field, model.CodeAmbiguousDate,
			"%s: a data %s pode ser dia/mês ou mês/dia. Informe o formato de data do arquivo no mapeamento.",
			r.label(field), quote(raw))
		return time.Time{}, civilDate{}, true, false
	case err != nil:
		r.issues.fail(field, model.CodeInvalidDate, "%s: %s não é uma data válida.", r.label(field), quote(raw))
		return time.Time{}, civilDate{}, true, false
	}
	instant = scanned.instant(r.loc)
	year, month, day := scanned.civil(r.loc)
	civil = civilDate{year, month, day}
	if year < minimumDate.Year() {
		r.issues.fail(field, model.CodeInvalidDate,
			"%s: a data %s é anterior a 1990 e não é aceita.", r.label(field), quote(raw))
		return time.Time{}, civilDate{}, true, false
	}
	return instant, civil, true, true
}

func formatInstant(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// Row normaliza uma linha de tabela conforme o mapeamento.
//
// Devolve o registro canônico e os problemas encontrados. Problema de severidade "error" torna a
// linha inválida (os campos que falharam ficam vazios no registro); "warning" mantém a linha
// promovível. Nenhum valor é arredondado, corrigido ou derivado de outro.
func Row(cells []string, m model.Mapping, opts Options) (model.Normalized, []model.Issue) {
	r := &rowReader{cells: cells, mapping: m, opts: opts, target: opts.Target}
	out := model.Normalized{Target: opts.Target}

	if opts.Target != model.TargetBankStatement && opts.Target != model.TargetTransactions {
		r.issues.fail("", CodeInvalidMapping, "Destino de importação desconhecido: %q.", string(opts.Target))
		return out, r.issues
	}
	loc, err := loadLocation(m.Timezone)
	if err != nil {
		r.issues.fail(model.FieldOccurredAt, CodeInvalidMapping, "Fuso horário desconhecido no mapeamento: %q.", m.Timezone)
		return out, r.issues
	}
	r.loc = loc

	out.Currency = r.readCurrency()
	r.readDates(&out)
	r.readAmount(&out)
	out.Description = cleanText(r.cell(model.FieldDescription), MaxDescriptionLength)
	out.CounterpartyName = optionalText(r.cell(model.FieldCounterpartyName), MaxNameLength)
	out.CounterpartyTaxID = r.readTaxID()
	out.ExternalID = optionalText(r.cell(model.FieldExternalID), MaxIdentifierLength)

	if opts.Target == model.TargetBankStatement {
		out.MovementType = cleanText(r.cell(model.FieldMovementType), MaxMovementTypeLen)
		out.DocumentNumber = optionalText(r.cell(model.FieldDocumentNumber), MaxIdentifierLength)
		if balance, present, ok := r.money(model.FieldBalanceAfter); present && ok {
			text := FormatAmount(balance)
			out.BalanceAfter = &text
		}
	} else {
		out.ExternalReference = optionalText(r.cell(model.FieldExternalReference), MaxIdentifierLength)
		r.readKindAndStatus(&out)
		r.readComponents(&out)
		r.readInstallments(&out)
	}
	return out, r.issues
}

// readCurrency resolve a moeda da linha: coluna, depois moeda padrão do mapeamento, depois BRL.
// Devolve vazio quando a moeda é inválida ou diverge da conta (o problema já foi registrado).
func (r *rowReader) readCurrency() string {
	currency := DefaultCurrency
	if raw := r.cell(model.FieldCurrency); raw != "" {
		code, ok := parseCurrency(raw)
		if !ok {
			r.issues.fail(model.FieldCurrency, model.CodeInvalidCurrency,
				"Moeda: %s não é um código de moeda ISO 4217.", quote(raw))
			return ""
		}
		currency = code
	} else if strings.TrimSpace(r.mapping.DefaultCurrency) != "" {
		code, ok := parseCurrency(r.mapping.DefaultCurrency)
		if !ok {
			r.issues.fail(model.FieldCurrency, model.CodeInvalidCurrency,
				"A moeda padrão do mapeamento (%s) não é um código de moeda ISO 4217.", quote(r.mapping.DefaultCurrency))
			return ""
		}
		currency = code
	}
	if account := strings.ToUpper(strings.TrimSpace(r.opts.AccountCurrency)); account != "" && account != currency {
		r.issues.fail(model.FieldCurrency, model.CodeCurrencyMismatch,
			"A linha está em %s e a conta de destino é em %s. Moedas diferentes não são convertidas na importação.",
			currency, account)
		return ""
	}
	r.currency = currency
	return currency
}

func (r *rowReader) readDates(out *model.Normalized) {
	occurred, civil, present, ok := r.date(model.FieldOccurredAt)
	if !present {
		r.issues.fail(model.FieldOccurredAt, model.CodeRequired, "%s: a linha não tem data.", r.label(model.FieldOccurredAt))
	}
	if ok {
		out.OccurredAt = formatInstant(occurred)
		out.CompetenceDate = civil.String()
		if occurred.After(r.opts.now().Add(24 * time.Hour)) {
			r.issues.warn(model.FieldOccurredAt, model.CodeFutureDate,
				"%s: a data %s está no futuro.", r.label(model.FieldOccurredAt), civil)
		}
	}
	if r.target != model.TargetTransactions {
		return
	}
	// A coluna de competência, quando preenchida, prevalece sobre a data do fato gerador.
	if _, competence, present, valid := r.date(model.FieldCompetenceDate); present {
		if valid {
			out.CompetenceDate = competence.String()
		} else {
			out.CompetenceDate = ""
		}
	}
	if settled, _, present, valid := r.date(model.FieldSettledAt); present && valid {
		text := formatInstant(settled)
		out.SettledAt = &text
		if ok && settled.Before(occurred) {
			r.issues.warn(model.FieldSettledAt, CodeSettledBeforeOccurred,
				"%s: a liquidação (%s) é anterior à data da transação (%s).",
				r.label(model.FieldSettledAt), text, out.OccurredAt)
		}
	}
}

// readAmount obtém a magnitude e o sentido da linha conforme o modo de valor.
func (r *rowReader) readAmount(out *model.Normalized) {
	var (
		magnitude decimal.Decimal
		direction string
		ok        bool
	)
	switch r.mapping.AmountMode {
	case model.AmountSigned, model.AmountAllInflow, model.AmountAllOutflow, model.AmountDirectionColumn:
		magnitude, direction, ok = r.readSingleColumn()
	case model.AmountDebitCredit:
		magnitude, direction, ok = r.readDebitCredit()
	default:
		r.issues.fail(model.FieldAmount, CodeInvalidMapping, "Modo de valor desconhecido no mapeamento: %q.", string(r.mapping.AmountMode))
	}
	if !ok {
		return
	}
	out.Amount = FormatAmount(magnitude)
	out.Direction = direction
}

func opposite(direction string) string {
	if direction == DirectionInflow {
		return DirectionOutflow
	}
	return DirectionInflow
}

func (r *rowReader) readSingleColumn() (decimal.Decimal, string, bool) {
	field := mainAmountField(r.target, r.mapping)
	value, present, ok := r.money(field)
	if !ok {
		return decimal.Decimal{}, "", false
	}
	if !present {
		r.issues.fail(field, model.CodeRequired, "%s: a linha não tem valor.", r.label(field))
		return decimal.Decimal{}, "", false
	}
	if value.IsZero() {
		r.issues.warn(field, model.CodeZeroAmount, "%s: o valor da linha é zero.", r.label(field))
	}

	mode := r.mapping.AmountMode
	if mode != model.AmountDirectionColumn {
		r.mainSign = value.Sign()
	}
	if mode == model.AmountSigned {
		if value.IsNegative() {
			return value.Abs(), DirectionOutflow, true
		}
		return value, DirectionInflow, true
	}

	direction := DirectionInflow
	switch mode {
	case model.AmountAllOutflow:
		direction = DirectionOutflow
	case model.AmountDirectionColumn:
		raw := r.cell(model.FieldDirection)
		if raw == "" {
			r.issues.fail(model.FieldDirection, model.CodeRequired, "%s: a linha não informa se é entrada ou saída.", r.label(model.FieldDirection))
			return decimal.Decimal{}, "", false
		}
		parsed, known := parseDirection(raw)
		if !known {
			r.issues.fail(model.FieldDirection, model.CodeInvalidDirection,
				"%s: %s não indica entrada nem saída (use D/C, débito/crédito, entrada/saída).", r.label(model.FieldDirection), quote(raw))
			return decimal.Decimal{}, "", false
		}
		direction = parsed
		// Débito já escrito com sinal negativo é só redundância, não estorno.
		if direction == DirectionOutflow && value.IsNegative() {
			return value.Abs(), direction, true
		}
	}
	if value.IsNegative() {
		direction = opposite(direction)
		r.issues.warn(field, CodeNegativeReversal,
			"%s: valor negativo onde só se esperava valor positivo; a linha foi tratada como estorno (%s).",
			r.label(field), directionLabel(direction))
		return value.Abs(), direction, true
	}
	return value, direction, true
}

func directionLabel(direction string) string {
	if direction == DirectionOutflow {
		return "saída"
	}
	return "entrada"
}

func (r *rowReader) readDebitCredit() (decimal.Decimal, string, bool) {
	debit, debitPresent, debitOK := r.money(model.FieldDebit)
	credit, creditPresent, creditOK := r.money(model.FieldCredit)
	if !debitOK || !creditOK {
		return decimal.Decimal{}, "", false
	}
	debitFilled := debitPresent && !debit.IsZero()
	creditFilled := creditPresent && !credit.IsZero()
	switch {
	case debitFilled && creditFilled:
		r.issues.fail(model.FieldDebit, model.CodeDebitAndCredit,
			"A linha tem débito e crédito preenchidos ao mesmo tempo; só um dos dois pode ter valor.")
		return decimal.Decimal{}, "", false

	case debitFilled:
		// Débito aceita as duas convenções: magnitude positiva ou valor já negativo.
		return debit.Abs(), DirectionOutflow, true

	case creditFilled:
		if credit.IsNegative() {
			r.issues.warn(model.FieldCredit, CodeNegativeReversal,
				"%s: valor negativo na coluna de crédito; a linha foi tratada como estorno (saída).", r.label(model.FieldCredit))
			return credit.Abs(), DirectionOutflow, true
		}
		return credit, DirectionInflow, true

	case debitPresent || creditPresent:
		field, direction := model.FieldCredit, DirectionInflow
		if !creditPresent {
			field, direction = model.FieldDebit, DirectionOutflow
		}
		r.issues.warn(field, model.CodeZeroAmount, "%s: o valor da linha é zero.", r.label(field))
		return decimal.Zero, direction, true
	}
	r.issues.fail(model.FieldDebit, model.CodeRequired, "A linha não tem valor de débito nem de crédito.")
	return decimal.Decimal{}, "", false
}

func (r *rowReader) readTaxID() *string {
	raw := r.cell(model.FieldCounterpartyTaxID)
	id, result := normalizeTaxID(raw)
	switch result {
	case taxIDValid:
		return &id
	case taxIDInvalid:
		r.issues.warn(model.FieldCounterpartyTaxID, model.CodeInvalidTaxID,
			"%s: %s não é um CPF nem um CNPJ válido e não foi importado (planilhas costumam perder os zeros à esquerda).",
			r.label(model.FieldCounterpartyTaxID), quote(raw))
	}
	return nil
}

func (r *rowReader) readKindAndStatus(out *model.Normalized) {
	out.Kind = DefaultKind
	if raw := r.cell(model.FieldKind); raw != "" {
		kind, ok := parseKind(raw)
		if !ok {
			r.issues.fail(model.FieldKind, model.CodeInvalidKind, "%s: %s não é um tipo de transação conhecido.", r.label(model.FieldKind), quote(raw))
			out.Kind = ""
		} else {
			out.Kind = kind
		}
	} else if fallback := strings.TrimSpace(r.mapping.DefaultKind); fallback != "" {
		if !canonicalKind(fallback) {
			r.issues.fail(model.FieldKind, model.CodeInvalidKind, "O tipo padrão do mapeamento (%s) não é um tipo de transação conhecido.", quote(fallback))
			out.Kind = ""
		} else {
			out.Kind = fallback
		}
	}

	// Sem situação informada a transação entra como pendente: liquidação não é presumida.
	out.Status = DefaultStatus
	if raw := r.cell(model.FieldStatus); raw != "" {
		status, ok := parseStatus(raw)
		if !ok {
			r.issues.fail(model.FieldStatus, model.CodeInvalidStatus, "%s: %s não é uma situação conhecida.", r.label(model.FieldStatus), quote(raw))
			out.Status = ""
		} else {
			out.Status = status
		}
	}
}

// readComponents lê líquido, taxa, imposto e desconto e confere a identidade de BR-004.
// Componente ausente fica nulo (BR-005) e nenhum componente é derivado de outro.
func (r *rowReader) readComponents(out *model.Normalized) {
	// Relatórios escrevem dedução ora positiva, ora negativa: o registro guarda a magnitude.
	read := func(field model.Field) (decimal.Decimal, *string, bool) {
		value, present, ok := r.money(field)
		if !present || !ok {
			return decimal.Decimal{}, nil, false
		}
		if field == model.FieldNetAmount && value.Sign()*r.mainSign < 0 {
			// Líquido de sinal oposto ao bruto (taxa maior que a venda, por exemplo) não cabe em
			// magnitude + sentido; gravar o módulo seria gravar um valor errado.
			r.issues.fail(field, model.CodeInvalidAmount,
				"%s: o valor líquido tem sinal oposto ao do valor bruto e não pode ser representado; revise a linha na origem.",
				r.label(field))
			return decimal.Decimal{}, nil, false
		}
		magnitude := value.Abs()
		text := FormatAmount(magnitude)
		return magnitude, &text, true
	}
	net, netText, hasNet := read(model.FieldNetAmount)
	fee, feeText, hasFee := read(model.FieldFeeAmount)
	tax, taxText, hasTax := read(model.FieldTaxAmount)
	discount, discountText, hasDiscount := read(model.FieldDiscountAmount)
	out.NetAmount, out.FeeAmount, out.TaxAmount, out.DiscountAmount = netText, feeText, taxText, discountText

	if out.Amount == "" || !hasNet {
		return
	}
	gross, err := decimal.NewFromString(out.Amount)
	if err != nil {
		return
	}
	if net.GreaterThan(gross) {
		r.issues.warn(model.FieldNetAmount, CodeNetAboveGross,
			"O valor líquido (%s) é maior que o valor bruto (%s).", FormatAmount(net), FormatAmount(gross))
	}
	known := 0
	deductions := decimal.Zero
	for _, component := range []struct {
		value   decimal.Decimal
		present bool
	}{{fee, hasFee}, {tax, hasTax}, {discount, hasDiscount}} {
		if component.present {
			known++
			deductions = deductions.Add(component.value)
		}
	}
	if known == 0 {
		return
	}
	// residual é o que falta deduzir do bruto para chegar ao líquido informado.
	residual := gross.Sub(deductions).Sub(net)
	tolerance := r.opts.tolerance()
	// Com os três componentes informados a conta tem de fechar. Com componente ausente, ele é
	// desconhecido e pode explicar dedução a mais, mas nunca líquido acima do que sobra do bruto.
	mismatch := residual.LessThan(tolerance.Neg())
	if known == 3 {
		mismatch = residual.Abs().GreaterThan(tolerance)
	}
	if !mismatch {
		return
	}
	r.issues.warn(model.FieldNetAmount, model.CodeIdentityMismatch,
		"A conta não fecha: bruto %s − deduções informadas %s = %s, mas o líquido informado é %s (diferença de %s %s). Nenhum valor foi alterado.",
		FormatAmount(gross), FormatAmount(deductions), FormatAmount(gross.Sub(deductions)),
		FormatAmount(net), FormatAmount(residual), out.Currency)
}

var (
	reInstallment = regexp.MustCompile(`^(?:parcela|parc\.?)?\s*(\d{1,4})\s*(?:/|de|of)\s*(\d{1,4})$`)
	reInteger     = regexp.MustCompile(`^\d{1,4}$`)
)

const maxInstallments = 999

func (r *rowReader) readInstallments(out *model.Normalized) {
	var number, total *int
	if raw := r.cell(model.FieldInstallment); raw != "" {
		text := strings.Trim(fold(raw), " .")
		switch text {
		case "-", "--", "a vista", "avista":
			// Venda à vista não é parcelada: os dois campos ficam nulos.
		default:
			match := reInstallment.FindStringSubmatch(text)
			if match == nil {
				r.issues.fail(model.FieldInstallment, model.CodeInvalidInstallment,
					"%s: %s não está no formato \"3/12\" ou \"parcela 3 de 12\".", r.label(model.FieldInstallment), quote(raw))
				return
			}
			n, t := atoi(match[1]), atoi(match[2])
			number, total = &n, &t
		}
	} else {
		readInt := func(field model.Field) (*int, bool) {
			raw := r.cell(field)
			if raw == "" || raw == "-" {
				return nil, true
			}
			if !reInteger.MatchString(raw) {
				r.issues.fail(field, model.CodeInvalidInstallment, "%s: %s não é um número de parcela.", r.label(field), quote(raw))
				return nil, false
			}
			n := atoi(raw)
			return &n, true
		}
		var okNumber, okTotal bool
		number, okNumber = readInt(model.FieldInstallmentNumber)
		total, okTotal = readInt(model.FieldInstallmentTotal)
		if !okNumber || !okTotal {
			return
		}
	}

	switch {
	case number == nil && total == nil:
		return
	case number == nil:
		r.issues.fail(model.FieldInstallmentTotal, model.CodeInvalidInstallment,
			"A linha informa o total de parcelas (%d) sem o número da parcela.", *total)
		return
	case *number < 1 || *number > maxInstallments:
		r.issues.fail(model.FieldInstallmentNumber, model.CodeInvalidInstallment,
			"Número de parcela inválido: %d.", *number)
		return
	case total != nil && (*total < *number || *total > maxInstallments):
		r.issues.fail(model.FieldInstallmentTotal, model.CodeInvalidInstallment,
			"Parcela %d de %d é incoerente.", *number, *total)
		return
	}
	out.InstallmentNumber, out.InstallmentTotal = number, total
}
