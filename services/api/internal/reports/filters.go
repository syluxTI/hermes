package reports

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

var (
	validationStatuses = []string{"pending", "valid", "warning", "invalid", "duplicate"}
	feeTypes           = []string{"mdr", "anticipation", "installment", "bank_tariff", "gateway", "processing",
		"interest", "penalty", "other"}
)

// Chaves aceitas por tipo de relatório. Chave fora da lista é erro de validação, nunca ignorada:
// um filtro descartado em silêncio produziria um arquivo mais amplo do que o usuário pediu.
var allowedFilterKeys = map[string][]string{
	TypeTransactions: {"client_id", "company_id", "financial_account_id", "ingestion_id", "date_field",
		"date_from", "date_to", "direction", "kind", "status", "reconciliation_status", "source_kind",
		"currency", "min_amount", "max_amount", "q", "has_fee"},
	TypeFinancialMovements: {"client_id", "company_id", "financial_account_id", "ingestion_id",
		"date_from", "date_to", "direction", "source_kind", "currency"},
	TypePaymentFees: {"client_id", "company_id", "financial_account_id", "ingestion_id",
		"date_from", "date_to", "direction", "currency", "fee_type"},
	TypeStagingRecords: {"client_id", "company_id", "ingestion_id", "validation_status"},
}

// As chaves abaixo não pertencem ao txfilter; são validadas aqui.
var extraFilterKeys = map[string][]string{
	"validation_status": validationStatuses,
	"fee_type":          feeTypes,
}

// exportFilter é o filtro efetivo de um relatório.
//
// Para transações, Tx é o filtro inteiro e o WHERE vem de txfilter.Where. Para os demais tipos, Tx
// guarda só os campos comuns (cliente, empresa, conta, ingestão, período, sentido, moeda, origem),
// lidos pelo mesmo txfilter para que datas e listas tenham exatamente a mesma semântica.
type exportFilter struct {
	Type               string
	Tx                 txfilter.Filter
	ValidationStatuses []string
	FeeTypes           []string
}

// Canonical é o que vai para reports.filters; parseFilters(tipo, Canonical()) reconstrói o mesmo filtro.
func (f exportFilter) Canonical() map[string]any {
	out := f.Tx.Canonical()
	if f.Type != TypeTransactions {
		// Só transações têm escolha de campo de data; nos demais o período é sempre o da ocorrência.
		delete(out, "date_field")
	}
	if len(f.ValidationStatuses) > 0 {
		out["validation_status"] = f.ValidationStatuses
	}
	if len(f.FeeTypes) > 0 {
		out["fee_type"] = f.FeeTypes
	}
	return out
}

// period devolve o período civil coberto pelo filtro, no fuso da instância.
func (f exportFilter) period() (start, end *string) {
	loc := txfilter.Location()
	if f.Tx.DateFrom != nil {
		value := f.Tx.DateFrom.In(loc).Format(time.DateOnly)
		start = &value
	}
	if f.Tx.DateTo != nil {
		// DateTo é exclusivo: o último instante incluído é o imediatamente anterior.
		value := f.Tx.DateTo.Add(-time.Nanosecond).In(loc).Format(time.DateOnly)
		end = &value
	}
	return start, end
}

// parseFilters valida os filtros de um tipo de relatório. Serve tanto ao corpo de POST /exports
// quanto ao que foi gravado em reports.filters.
func parseFilters(reportType string, raw map[string]any) (exportFilter, []httpx.FieldError) {
	out := exportFilter{Type: reportType}
	var errs []httpx.FieldError
	allowed := allowedFilterKeys[reportType]

	common := map[string]any{}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, state := normalizeFilterValue(raw[key])
		if state == valueAbsent {
			continue
		}
		if !contains(allowed, key) {
			errs = append(errs, httpx.FieldError{Field: "filters." + key, Code: "unsupported_filter"})
			continue
		}
		if state == valueInvalid {
			errs = append(errs, httpx.FieldError{Field: "filters." + key, Code: "invalid_value"})
			continue
		}
		if accepted, isExtra := extraFilterKeys[key]; isExtra {
			list, ok := parseExtraList(value, accepted)
			if !ok {
				errs = append(errs, httpx.FieldError{Field: "filters." + key, Code: "invalid_value"})
				continue
			}
			if key == "validation_status" {
				out.ValidationStatuses = list
			} else {
				out.FeeTypes = list
			}
			continue
		}
		common[key] = value
	}

	tx, txErrs := txfilter.FromCanonical(common)
	for _, e := range txErrs {
		errs = append(errs, httpx.FieldError{Field: "filters." + e.Field, Code: e.Code})
	}
	out.Tx = tx

	if reportType == TypeStagingRecords && tx.IngestionID == nil && !hasFieldError(errs, "filters.ingestion_id") {
		errs = append(errs, httpx.FieldError{Field: "filters.ingestion_id", Code: "required"})
	}
	return out, errs
}

type valueState int

const (
	valueOK valueState = iota
	valueAbsent
	valueInvalid
)

// normalizeFilterValue reduz o valor JSON às formas que txfilter.FromCanonical entende:
// texto, booleano ou lista de textos. Números viram texto sem passar por float.
func normalizeFilterValue(value any) (any, valueState) {
	switch v := value.(type) {
	case nil:
		return nil, valueAbsent
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, valueAbsent
		}
		return v, valueOK
	case bool:
		return v, valueOK
	case json.Number:
		return v.String(), valueOK
	case []string:
		items := make([]any, 0, len(v))
		for _, item := range v {
			items = append(items, item)
		}
		return normalizeFilterValue(items)
	case []any:
		items := make([]any, 0, len(v))
		for _, item := range v {
			switch iv := item.(type) {
			case string:
				if strings.TrimSpace(iv) != "" {
					items = append(items, iv)
				}
			case json.Number:
				items = append(items, iv.String())
			default:
				return nil, valueInvalid
			}
		}
		if len(items) == 0 {
			return nil, valueAbsent
		}
		return items, valueOK
	}
	return nil, valueInvalid
}

func parseExtraList(value any, accepted []string) ([]string, bool) {
	var parts []string
	switch v := value.(type) {
	case string:
		parts = strings.Split(v, ",")
	case []any:
		for _, item := range v {
			parts = append(parts, strings.Split(fmt.Sprint(item), ",")...)
		}
	default:
		return nil, false
	}
	var out []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !contains(accepted, part) {
			return nil, false
		}
		if !contains(out, part) {
			out = append(out, part)
		}
	}
	sort.Strings(out)
	return out, true
}

func hasFieldError(errs []httpx.FieldError, field string) bool {
	for _, e := range errs {
		if e.Field == field {
			return true
		}
	}
	return false
}
