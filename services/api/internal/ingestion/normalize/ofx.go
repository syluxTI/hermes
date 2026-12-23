package normalize

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// O leitor de OFX entrega TRNAMT como decimal com ponto e sinal; qualquer outra grafia é erro.
var reOFXAmount = regexp.MustCompile(`^[+-]?(?:\d+(?:\.\d*)?|\.\d+)$`)

// Entry normaliza um lançamento de extrato OFX. O destino é sempre bank_statement.
//
// O valor assinado vira magnitude e sentido; TRNTYPE vira MovementType; a descrição junta NAME e
// MEMO sem repetir quando um contém o outro; FITID vira ExternalID; CHECKNUM (ou REFNUM) vira
// DocumentNumber; a moeda é a do extrato (CURDEF), conferida contra a moeda da conta.
//
// A data de competência é a data civil escrita em DTPOSTED (tag preservada em Raw); na falta da
// tag, é a data de PostedAt no fuso em que o leitor a entregou.
func Entry(st parsed.Statement, e parsed.StatementEntry, opts Options) (model.Normalized, []model.Issue) {
	out := model.Normalized{Target: model.TargetBankStatement}
	var found issues
	const (
		dateLabel   = "Data do lançamento"
		amountLabel = "Valor"
	)

	currency := strings.ToUpper(strings.TrimSpace(st.Currency))
	account := strings.ToUpper(strings.TrimSpace(opts.AccountCurrency))
	switch {
	case currency == "" && account != "":
		currency = account
	case currency == "":
		currency = DefaultCurrency
	}
	if code, ok := parseCurrency(currency); !ok {
		found.fail(model.FieldCurrency, model.CodeInvalidCurrency,
			"Moeda: %s não é um código de moeda ISO 4217.", quote(st.Currency))
	} else if account != "" && account != code {
		found.fail(model.FieldCurrency, model.CodeCurrencyMismatch,
			"O extrato está em %s e a conta de destino é em %s. Moedas diferentes não são convertidas na importação.", code, account)
	} else {
		out.Currency = code
	}

	switch {
	case e.PostedAt.IsZero():
		found.fail(model.FieldOccurredAt, model.CodeRequired, "%s: o lançamento não tem data.", dateLabel)
	case e.PostedAt.Year() < minimumDate.Year():
		found.fail(model.FieldOccurredAt, model.CodeInvalidDate, "%s: a data %s é anterior a 1990 e não é aceita.",
			dateLabel, e.PostedAt.Format("2006-01-02"))
	default:
		out.OccurredAt = formatInstant(e.PostedAt)
		out.CompetenceDate = ofxCivilDate(e)
		if e.PostedAt.After(opts.now().Add(24 * time.Hour)) {
			found.warn(model.FieldOccurredAt, model.CodeFutureDate, "%s: a data %s está no futuro.", dateLabel, out.CompetenceDate)
		}
	}

	raw := strings.TrimSpace(e.Amount)
	switch {
	case raw == "":
		found.fail(model.FieldAmount, model.CodeRequired, "%s: o lançamento não tem valor.", amountLabel)
	case !reOFXAmount.MatchString(raw):
		found.fail(model.FieldAmount, model.CodeInvalidAmount, "%s: %s", amountLabel, amountMessage(raw, ErrInvalidAmount))
	default:
		value, err := ParseDecimal(raw, StyleUS)
		switch {
		case errors.Is(err, ErrEmptyValue):
			found.fail(model.FieldAmount, model.CodeRequired, "%s: o lançamento não tem valor.", amountLabel)
		case err != nil:
			found.fail(model.FieldAmount, amountCode(err), "%s: %s", amountLabel, amountMessage(raw, err))
		default:
			if value.IsZero() {
				found.warn(model.FieldAmount, model.CodeZeroAmount, "%s: o valor do lançamento é zero.", amountLabel)
			}
			out.Direction = DirectionInflow
			if value.IsNegative() {
				out.Direction = DirectionOutflow
			}
			out.Amount = FormatAmount(value.Abs())
		}
	}

	out.MovementType = strings.ToUpper(cleanText(e.Type, MaxMovementTypeLen))
	out.Description = joinNameMemo(e.Name, e.Memo)
	out.ExternalID = optionalText(e.FITID, MaxIdentifierLength)
	out.DocumentNumber = optionalText(e.CheckNum, MaxIdentifierLength)
	if out.DocumentNumber == nil {
		out.DocumentNumber = optionalText(e.RefNum, MaxIdentifierLength)
	}
	return out, found
}

// ofxCivilDate devolve a data civil do lançamento como escrita no arquivo.
func ofxCivilDate(e parsed.StatementEntry) string {
	for key, value := range e.Raw {
		if !strings.EqualFold(key, "DTPOSTED") {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 8 && allDigits(value[:8]) {
			year, month, day := atoi(value[:4]), atoi(value[4:6]), atoi(value[6:8])
			if validCivil(year, month, day) {
				return civilDate{year, month, day}.String()
			}
		}
	}
	return e.PostedAt.Format("2006-01-02")
}

// joinNameMemo junta NAME e MEMO. Muitos bancos repetem o mesmo texto nas duas tags.
func joinNameMemo(name, memo string) string {
	name = cleanText(name, MaxDescriptionLength)
	memo = cleanText(memo, MaxDescriptionLength)
	foldedName, foldedMemo := fold(name), fold(memo)
	switch {
	case name == "":
		return memo
	case memo == "", strings.Contains(foldedName, foldedMemo):
		return name
	case strings.Contains(foldedMemo, foldedName):
		return memo
	}
	return cleanText(name+" - "+memo, MaxDescriptionLength)
}
