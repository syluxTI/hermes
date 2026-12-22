// Package txfilter é a definição única dos filtros de transações.
//
// A listagem, a exportação e o dashboard constroem o WHERE a partir daqui. É isso que garante
// que um arquivo exportado reflita exatamente os filtros aplicados na tela (critério da Fase 4).
package txfilter

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// InstanceTimezone é o fuso em que datas civis informadas em filtros são interpretadas.
const InstanceTimezone = "America/Sao_Paulo"

// Location devolve o fuso da instância.
func Location() *time.Location {
	loc, err := time.LoadLocation(InstanceTimezone)
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return loc
}

// Valores aceitos, espelhando os CHECK de transactions.
var (
	Directions = []string{"inflow", "outflow"}
	Kinds      = []string{"sale", "charge", "payment", "refund", "chargeback", "transfer", "fee", "tax",
		"advance", "settlement", "adjustment", "other"}
	Statuses               = []string{"pending", "settled", "canceled", "refunded", "disputed"}
	ReconciliationStatuses = []string{"unreconciled", "auto_reconciled", "reconciled_with_remarks", "divergent",
		"duplicate", "unmatched", "awaiting_review", "critical_inconsistency"}
	SourceKinds = []string{"integration", "file", "manual"}
	DateFields  = []string{"occurred_at", "settled_at", "competence_date"}
)

// FieldError descreve um parâmetro de filtro inválido.
type FieldError struct {
	Field string
	Code  string
}

// Filter é o conjunto de filtros de transações. O escopo de clientes NÃO está aqui: vem do token e da RLS.
type Filter struct {
	ClientID              *uuid.UUID
	CompanyID             *uuid.UUID
	FinancialAccountID    *uuid.UUID
	IngestionID           *uuid.UUID
	DateField             string
	DateFrom              *time.Time
	DateTo                *time.Time
	dateFromRaw           string
	dateToRaw             string
	Directions            []string
	Kinds                 []string
	Statuses              []string
	ReconciliationStatus  []string
	SourceKinds           []string
	Currency              string
	MinAmount             *decimal.Decimal
	MaxAmount             *decimal.Decimal
	Query                 string
	HasFee                *bool
	IncludeDeleted        bool
	competenceFrom        string
	competenceToExclusive string
}

// FromQuery lê os filtros da query string. Parâmetros desconhecidos são ignorados.
//
// Parâmetros: client_id, company_id, financial_account_id, ingestion_id, date_field, date_from, date_to,
// direction, kind, status, reconciliation_status, source_kind (os cinco aceitam lista separada por vírgula),
// currency, min_amount, max_amount, q, has_fee.
//
// date_from e date_to aceitam AAAA-MM-DD (data civil no fuso da instância, com date_to inclusivo)
// ou RFC 3339 (instante exato, com date_to exclusivo).
func FromQuery(q url.Values) (Filter, []FieldError) {
	var f Filter
	var errs []FieldError

	parseUUID := func(name string) *uuid.UUID {
		raw := strings.TrimSpace(q.Get(name))
		if raw == "" {
			return nil
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			errs = append(errs, FieldError{Field: name, Code: "invalid_uuid"})
			return nil
		}
		return &id
	}
	f.ClientID = parseUUID("client_id")
	f.CompanyID = parseUUID("company_id")
	f.FinancialAccountID = parseUUID("financial_account_id")
	f.IngestionID = parseUUID("ingestion_id")

	f.DateField = strings.TrimSpace(q.Get("date_field"))
	if f.DateField == "" {
		f.DateField = "occurred_at"
	}
	if !contains(DateFields, f.DateField) {
		errs = append(errs, FieldError{Field: "date_field", Code: "invalid_value"})
		f.DateField = "occurred_at"
	}

	loc := Location()
	if raw := strings.TrimSpace(q.Get("date_from")); raw != "" {
		at, civil, ok := parseBoundary(raw, loc)
		if !ok {
			errs = append(errs, FieldError{Field: "date_from", Code: "invalid_date"})
		} else {
			f.DateFrom = &at
			f.dateFromRaw = raw
			if civil {
				f.competenceFrom = raw
			} else {
				f.competenceFrom = at.In(loc).Format(time.DateOnly)
			}
		}
	}
	if raw := strings.TrimSpace(q.Get("date_to")); raw != "" {
		at, civil, ok := parseBoundary(raw, loc)
		if !ok {
			errs = append(errs, FieldError{Field: "date_to", Code: "invalid_date"})
		} else {
			if civil {
				at = at.AddDate(0, 0, 1)
			}
			f.DateTo = &at
			f.dateToRaw = raw
			f.competenceToExclusive = at.In(loc).Format(time.DateOnly)
			if !civil && at.In(loc).Format("15:04:05.000000000") != "00:00:00.000000000" {
				f.competenceToExclusive = at.In(loc).AddDate(0, 0, 1).Format(time.DateOnly)
			}
		}
	}
	if f.DateFrom != nil && f.DateTo != nil && !f.DateFrom.Before(*f.DateTo) {
		errs = append(errs, FieldError{Field: "date_to", Code: "before_date_from"})
	}

	parseList := func(name string, allowed []string) []string {
		var out []string
		for _, raw := range q[name] {
			for _, part := range strings.Split(raw, ",") {
				value := strings.TrimSpace(part)
				if value == "" {
					continue
				}
				if !contains(allowed, value) {
					errs = append(errs, FieldError{Field: name, Code: "invalid_value"})
					continue
				}
				if !contains(out, value) {
					out = append(out, value)
				}
			}
		}
		sort.Strings(out)
		return out
	}
	f.Directions = parseList("direction", Directions)
	f.Kinds = parseList("kind", Kinds)
	f.Statuses = parseList("status", Statuses)
	f.ReconciliationStatus = parseList("reconciliation_status", ReconciliationStatuses)
	f.SourceKinds = parseList("source_kind", SourceKinds)

	if raw := strings.ToUpper(strings.TrimSpace(q.Get("currency"))); raw != "" {
		if len(raw) != 3 || strings.Trim(raw, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			errs = append(errs, FieldError{Field: "currency", Code: "invalid_currency"})
		} else {
			f.Currency = raw
		}
	}

	parseAmount := func(name string) *decimal.Decimal {
		raw := strings.TrimSpace(q.Get(name))
		if raw == "" {
			return nil
		}
		value, err := decimal.NewFromString(raw)
		if err != nil || value.IsNegative() {
			errs = append(errs, FieldError{Field: name, Code: "invalid_amount"})
			return nil
		}
		return &value
	}
	f.MinAmount = parseAmount("min_amount")
	f.MaxAmount = parseAmount("max_amount")
	if f.MinAmount != nil && f.MaxAmount != nil && f.MinAmount.GreaterThan(*f.MaxAmount) {
		errs = append(errs, FieldError{Field: "max_amount", Code: "below_min_amount"})
	}

	f.Query = strings.TrimSpace(q.Get("q"))
	if len(f.Query) > 200 {
		errs = append(errs, FieldError{Field: "q", Code: "too_long"})
		f.Query = ""
	}

	switch strings.TrimSpace(q.Get("has_fee")) {
	case "":
	case "true":
		v := true
		f.HasFee = &v
	case "false":
		v := false
		f.HasFee = &v
	default:
		errs = append(errs, FieldError{Field: "has_fee", Code: "invalid_value"})
	}

	return f, errs
}

// Where devolve as condições SQL e os argumentos, numerados a partir de firstArg.
// alias é o apelido da tabela transactions na consulta (por exemplo "t"); vazio para nenhum.
// O resultado nunca é vazio: sem filtros, devolve a condição de exclusão lógica.
func (f Filter) Where(alias string, firstArg int) (string, []any) {
	col := func(name string) string {
		if alias == "" {
			return name
		}
		return alias + "." + name
	}
	var conds []string
	var args []any
	next := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", firstArg+len(args)-1)
	}

	if !f.IncludeDeleted {
		conds = append(conds, col("deleted_at")+" IS NULL")
	}
	if f.ClientID != nil {
		conds = append(conds, col("client_id")+" = "+next(*f.ClientID))
	}
	if f.CompanyID != nil {
		conds = append(conds, col("company_id")+" = "+next(*f.CompanyID))
	}
	if f.FinancialAccountID != nil {
		conds = append(conds, col("financial_account_id")+" = "+next(*f.FinancialAccountID))
	}
	if f.IngestionID != nil {
		conds = append(conds, col("ingestion_id")+" = "+next(*f.IngestionID))
	}

	dateField := f.DateField
	if dateField == "" {
		dateField = "occurred_at"
	}
	if dateField == "competence_date" {
		if f.competenceFrom != "" {
			conds = append(conds, col("competence_date")+" >= "+next(f.competenceFrom)+"::date")
		}
		if f.competenceToExclusive != "" {
			conds = append(conds, col("competence_date")+" < "+next(f.competenceToExclusive)+"::date")
		}
	} else {
		if f.DateFrom != nil {
			conds = append(conds, col(dateField)+" >= "+next(f.DateFrom.UTC()))
		}
		if f.DateTo != nil {
			conds = append(conds, col(dateField)+" < "+next(f.DateTo.UTC()))
		}
	}

	inList := func(name string, values []string) {
		if len(values) > 0 {
			conds = append(conds, col(name)+" = ANY("+next(values)+"::text[])")
		}
	}
	inList("direction", f.Directions)
	inList("kind", f.Kinds)
	inList("status", f.Statuses)
	inList("reconciliation_status", f.ReconciliationStatus)
	inList("source_kind", f.SourceKinds)

	if f.Currency != "" {
		conds = append(conds, col("currency")+" = "+next(f.Currency))
	}
	if f.MinAmount != nil {
		conds = append(conds, col("gross_amount")+" >= "+next(f.MinAmount.String())+"::numeric")
	}
	if f.MaxAmount != nil {
		conds = append(conds, col("gross_amount")+" <= "+next(f.MaxAmount.String())+"::numeric")
	}
	if f.Query != "" {
		pattern := "%" + escapeLike(f.Query) + "%"
		p := next(pattern)
		conds = append(conds, "("+
			col("description")+" ILIKE "+p+" OR "+
			col("counterparty_name")+" ILIKE "+p+" OR "+
			col("external_reference")+" ILIKE "+p+" OR "+
			col("source_record_id")+" ILIKE "+p+")")
	}
	if f.HasFee != nil {
		if *f.HasFee {
			conds = append(conds, col("fee_amount")+" IS NOT NULL")
		} else {
			conds = append(conds, col("fee_amount")+" IS NULL")
		}
	}

	if len(conds) == 0 {
		return "TRUE", args
	}
	return strings.Join(conds, " AND "), args
}

// Canonical devolve os filtros efetivos em forma estável, para gravar em reports.filters
// e devolver em meta.filters. Só entram os filtros realmente aplicados.
func (f Filter) Canonical() map[string]any {
	out := map[string]any{}
	if f.ClientID != nil {
		out["client_id"] = f.ClientID.String()
	}
	if f.CompanyID != nil {
		out["company_id"] = f.CompanyID.String()
	}
	if f.FinancialAccountID != nil {
		out["financial_account_id"] = f.FinancialAccountID.String()
	}
	if f.IngestionID != nil {
		out["ingestion_id"] = f.IngestionID.String()
	}
	if f.DateFrom != nil || f.DateTo != nil {
		field := f.DateField
		if field == "" {
			field = "occurred_at"
		}
		out["date_field"] = field
	}
	if f.dateFromRaw != "" {
		out["date_from"] = f.dateFromRaw
	}
	if f.dateToRaw != "" {
		out["date_to"] = f.dateToRaw
	}
	if len(f.Directions) > 0 {
		out["direction"] = f.Directions
	}
	if len(f.Kinds) > 0 {
		out["kind"] = f.Kinds
	}
	if len(f.Statuses) > 0 {
		out["status"] = f.Statuses
	}
	if len(f.ReconciliationStatus) > 0 {
		out["reconciliation_status"] = f.ReconciliationStatus
	}
	if len(f.SourceKinds) > 0 {
		out["source_kind"] = f.SourceKinds
	}
	if f.Currency != "" {
		out["currency"] = f.Currency
	}
	if f.MinAmount != nil {
		out["min_amount"] = f.MinAmount.String()
	}
	if f.MaxAmount != nil {
		out["max_amount"] = f.MaxAmount.String()
	}
	if f.Query != "" {
		out["q"] = f.Query
	}
	if f.HasFee != nil {
		out["has_fee"] = *f.HasFee
	}
	return out
}

// Values devolve os filtros como query string, de modo que FromQuery(f.Values()) reconstrói o mesmo filtro.
func (f Filter) Values() url.Values {
	out := url.Values{}
	for key, value := range f.Canonical() {
		switch v := value.(type) {
		case string:
			out.Set(key, v)
		case []string:
			out.Set(key, strings.Join(v, ","))
		case bool:
			out.Set(key, fmt.Sprintf("%t", v))
		}
	}
	return out
}

// FromCanonical reconstrói o filtro a partir do que Canonical gravou (por exemplo, de reports.filters).
func FromCanonical(stored map[string]any) (Filter, []FieldError) {
	values := url.Values{}
	for key, value := range stored {
		switch v := value.(type) {
		case string:
			values.Set(key, v)
		case bool:
			values.Set(key, fmt.Sprintf("%t", v))
		case []string:
			values.Set(key, strings.Join(v, ","))
		case []any:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				parts = append(parts, fmt.Sprint(item))
			}
			values.Set(key, strings.Join(parts, ","))
		}
	}
	return FromQuery(values)
}

func parseBoundary(raw string, loc *time.Location) (at time.Time, civil bool, ok bool) {
	if day, err := time.ParseInLocation(time.DateOnly, raw, loc); err == nil {
		return day, true, true
	}
	if instant, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return instant, false, true
	}
	return time.Time{}, false, false
}

func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
