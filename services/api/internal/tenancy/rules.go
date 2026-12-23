package tenancy

import (
	"net/mail"
	"strings"
	"unicode/utf8"
)

const (
	MaxNameLength       = 300
	MaxContactName      = 200
	MaxContactRole      = 120
	MaxContactEmail     = 254
	TaxRegimeUndefined  = "undefined"
	ClientStatusDefault = "onboarding"
	CompanyStatusActive = "active"
)

func ClientStatuses() []string  { return append([]string(nil), clientStatuses...) }
func CompanyStatuses() []string { return append([]string(nil), companyStatuses...) }
func TaxRegimes() []string      { return append([]string(nil), taxRegimes...) }
func FederalUnits() []string    { return append([]string(nil), federalUnits...) }

func ValidClientStatus(value string) bool  { return oneOf(value, clientStatuses) }
func ValidCompanyStatus(value string) bool { return oneOf(value, companyStatuses) }
func ValidTaxRegime(value string) bool     { return oneOf(value, taxRegimes) }

func ValidName(value string) bool {
	return value != "" && utf8.RuneCountInString(value) <= MaxNameLength
}

func NormalizeFederalUnit(value string) (string, bool) {
	state := strings.ToUpper(strings.TrimSpace(value))
	return state, oneOf(state, federalUnits)
}

func NormalizePostalCode(value string) (string, bool) {
	code := strings.NewReplacer("-", "", ".", "", " ", "").Replace(strings.TrimSpace(value))
	return code, len(code) == 8 && strings.Trim(code, "0123456789") == ""
}

func NormalizeMainActivityCNAE(value string) (string, bool) {
	code := strings.NewReplacer("-", "", "/", "", ".", "", " ", "").Replace(strings.TrimSpace(value))
	return code, len(code) == 7 && strings.Trim(code, "0123456789") == ""
}

func ValidContactEmail(value string) bool {
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value && len(value) <= MaxContactEmail
}

func ValidContactPhone(value string) bool { return validPhone(value) }

var AddressLimits = []struct {
	Name string
	Max  int
}{
	{"street", 200}, {"number", 20}, {"complement", 120}, {"district", 120}, {"city", 120},
}
