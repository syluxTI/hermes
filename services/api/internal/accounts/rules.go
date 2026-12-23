package accounts

import (
	"strings"
	"time"

	"golang.org/x/text/currency"
)

const (
	MaxDisplayName     = 200
	MaxInstitutionName = 200
	DefaultCurrency    = "BRL"
	DefaultStatus      = "active"
	DefaultKind        = "bank_account"
)

func ValidKind(value string) bool   { return oneOf(value, Kinds) }
func ValidStatus(value string) bool { return oneOf(value, Statuses) }

func ValidAccountNumber(value string) bool { return accountNumberPattern.MatchString(value) }

func ValidShortCode(value string) bool { return shortCodePattern.MatchString(value) }

func ValidBalance(value string) bool { return balancePattern.MatchString(value) }

func NormalizeCurrency(value string) (string, bool) {
	code := strings.ToUpper(strings.TrimSpace(value))
	if len(code) != 3 {
		return code, false
	}
	_, err := currency.ParseISO(code)
	return code, err == nil
}

func ValidBalanceDate(value string) bool {
	_, err := time.Parse("2006-01-02", value)
	return err == nil
}
