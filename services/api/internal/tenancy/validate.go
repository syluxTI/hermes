package tenancy

import (
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"
)

const maxContacts = 50

var (
	clientStatuses  = []string{"active", "onboarding", "suspended", "archived"}
	companyStatuses = []string{"active", "inactive", "archived"}
	taxRegimes      = []string{"simples_nacional", "lucro_presumido", "lucro_real", "undefined"}
	federalUnits    = []string{"AC", "AL", "AP", "AM", "BA", "CE", "DF", "ES", "GO", "MA", "MT", "MS", "MG", "PA",
		"PB", "PR", "PE", "PI", "RJ", "RN", "RS", "RO", "RR", "SC", "SP", "SE", "TO"}
)

func oneOf(value string, allowed []string) bool {
	for _, item := range allowed {
		if item == value {
			return true
		}
	}
	return false
}

// Contact é um contato do cliente. Só o nome é obrigatório; o que não foi informado fica nulo.
type Contact struct {
	Name  string  `json:"name"`
	Role  *string `json:"role"`
	Email *string `json:"email"`
	Phone *string `json:"phone"`
}

func normalizeContacts(input []Contact, v *ValidationError) []Contact {
	out := make([]Contact, 0, len(input))
	if len(input) > maxContacts {
		v.add("contacts", "too_many", fmt.Sprintf("contacts aceita no máximo %d contatos", maxContacts))
		return out
	}
	for i, item := range input {
		field := fmt.Sprintf("contacts[%d]", i)
		contact := Contact{
			Name:  strings.TrimSpace(item.Name),
			Role:  trimmedPtr(item.Role),
			Email: trimmedPtr(item.Email),
			Phone: trimmedPtr(item.Phone),
		}
		switch {
		case contact.Name == "":
			v.add(field+".name", "required", "nome do contato é obrigatório")
		case utf8.RuneCountInString(contact.Name) > 200:
			v.add(field+".name", "too_long", "nome do contato excede 200 caracteres")
		}
		if contact.Role != nil && utf8.RuneCountInString(*contact.Role) > 120 {
			v.add(field+".role", "too_long", "cargo do contato excede 120 caracteres")
		}
		if contact.Email != nil {
			address, err := mail.ParseAddress(*contact.Email)
			if err != nil || address.Address != *contact.Email || len(*contact.Email) > 254 {
				v.add(field+".email", "invalid_format", "e-mail do contato é inválido")
			} else {
				lowered := strings.ToLower(*contact.Email)
				contact.Email = &lowered
			}
		}
		if contact.Phone != nil && !validPhone(*contact.Phone) {
			v.add(field+".phone", "invalid_format", "telefone do contato deve ter de 8 a 15 dígitos")
		}
		out = append(out, contact)
	}
	return out
}

func validPhone(value string) bool {
	digits := 0
	for i, r := range value {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0:
		case r == ' ' || r == '(' || r == ')' || r == '-' || r == '.':
		default:
			return false
		}
	}
	return digits >= 8 && digits <= 15
}

// Address é o endereço da empresa. Campo não informado fica nulo.
type Address struct {
	Street     *string `json:"street"`
	Number     *string `json:"number"`
	Complement *string `json:"complement"`
	District   *string `json:"district"`
	City       *string `json:"city"`
	State      *string `json:"state"`
	PostalCode *string `json:"postal_code"`
}

func normalizeAddress(input Address, v *ValidationError) Address {
	out := Address{
		Street:     trimmedPtr(input.Street),
		Number:     trimmedPtr(input.Number),
		Complement: trimmedPtr(input.Complement),
		District:   trimmedPtr(input.District),
		City:       trimmedPtr(input.City),
		State:      trimmedPtr(input.State),
		PostalCode: trimmedPtr(input.PostalCode),
	}
	limits := []struct {
		name  string
		value *string
		max   int
	}{
		{"street", out.Street, 200}, {"number", out.Number, 20}, {"complement", out.Complement, 120},
		{"district", out.District, 120}, {"city", out.City, 120},
	}
	for _, item := range limits {
		if item.value != nil && utf8.RuneCountInString(*item.value) > item.max {
			v.add("address."+item.name, "too_long",
				fmt.Sprintf("address.%s excede %d caracteres", item.name, item.max))
		}
	}
	if out.State != nil {
		state := strings.ToUpper(*out.State)
		if !oneOf(state, federalUnits) {
			v.add("address.state", "invalid_value", "address.state deve ser uma UF válida")
		}
		out.State = &state
	}
	if out.PostalCode != nil {
		code := strings.NewReplacer("-", "", ".", "", " ", "").Replace(*out.PostalCode)
		if len(code) != 8 || strings.Trim(code, "0123456789") != "" {
			v.add("address.postal_code", "invalid_format", "address.postal_code deve ter 8 dígitos")
		}
		out.PostalCode = &code
	}
	return out
}

func validateName(field, value string, v *ValidationError) {
	switch {
	case value == "":
		v.add(field, "required", field+" é obrigatório")
	case utf8.RuneCountInString(value) > 300:
		v.add(field, "too_long", field+" excede 300 caracteres")
	}
}

func validateTaxID(taxID string, v *ValidationError) {
	if !ValidCNPJ(taxID) {
		v.add("tax_id", "invalid_cnpj",
			"tax_id não é um CNPJ válido (14 posições, numérico ou alfanumérico, com dígitos verificadores corretos)")
	}
}

// normalizeCNAE aceita o código com ou sem máscara (6201-5/01) e devolve os 7 dígitos.
func normalizeCNAE(value string, v *ValidationError) string {
	code := strings.NewReplacer("-", "", "/", "", ".", "", " ", "").Replace(value)
	if len(code) != 7 || strings.Trim(code, "0123456789") != "" {
		v.add("main_activity_cnae", "invalid_format", "main_activity_cnae deve ter 7 dígitos")
	}
	return code
}
