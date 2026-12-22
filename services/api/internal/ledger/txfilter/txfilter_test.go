package txfilter

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestFromQueryRejectsInvalidValues(t *testing.T) {
	_, errs := FromQuery(url.Values{
		"client_id":  {"nao-e-uuid"},
		"direction":  {"sideways"},
		"min_amount": {"-1"},
		"date_from":  {"31/12/2026"},
		"has_fee":    {"talvez"},
		"currency":   {"real"},
	})
	got := map[string]string{}
	for _, e := range errs {
		got[e.Field] = e.Code
	}
	want := map[string]string{
		"client_id":  "invalid_uuid",
		"direction":  "invalid_value",
		"min_amount": "invalid_amount",
		"date_from":  "invalid_date",
		"has_fee":    "invalid_value",
		"currency":   "invalid_currency",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("erros = %v, esperado %v", got, want)
	}
}

func TestCivilDateToIsInclusiveInInstanceTimezone(t *testing.T) {
	f, errs := FromQuery(url.Values{"date_from": {"2026-12-01"}, "date_to": {"2026-12-31"}})
	if len(errs) != 0 {
		t.Fatalf("erros inesperados: %v", errs)
	}
	if got := f.DateFrom.UTC().Format("2006-01-02T15:04:05Z"); got != "2026-12-01T03:00:00Z" {
		t.Fatalf("date_from = %s", got)
	}
	if got := f.DateTo.UTC().Format("2006-01-02T15:04:05Z"); got != "2027-01-01T03:00:00Z" {
		t.Fatalf("date_to exclusivo = %s", got)
	}
}

func TestWhereNumbersArgumentsFromFirstArg(t *testing.T) {
	f, errs := FromQuery(url.Values{
		"direction":  {"inflow,outflow"},
		"min_amount": {"0.000001"},
		"q":          {"100%_real"},
	})
	if len(errs) != 0 {
		t.Fatalf("erros inesperados: %v", errs)
	}
	where, args := f.Where("t", 3)
	if !strings.Contains(where, "t.deleted_at IS NULL") {
		t.Fatalf("exclusão lógica ausente: %s", where)
	}
	if !strings.Contains(where, "$3") || !strings.Contains(where, "$5") || strings.Contains(where, "$6") {
		t.Fatalf("numeração incorreta: %s", where)
	}
	if len(args) != 3 {
		t.Fatalf("args = %d, esperado 3", len(args))
	}
	if args[1] != "0.000001" {
		t.Fatalf("valor mínimo perdeu precisão: %v", args[1])
	}
	if args[2] != `%100\%\_real%` {
		t.Fatalf("curingas não escapados: %v", args[2])
	}
}

func TestCompetenceDateUsesCivilDates(t *testing.T) {
	f, _ := FromQuery(url.Values{
		"date_field": {"competence_date"},
		"date_from":  {"2026-12-01"},
		"date_to":    {"2026-12-31"},
	})
	where, args := f.Where("", 1)
	if !strings.Contains(where, "competence_date >= $1::date") || !strings.Contains(where, "competence_date < $2::date") {
		t.Fatalf("where = %s", where)
	}
	if args[0] != "2026-12-01" || args[1] != "2027-01-01" {
		t.Fatalf("args = %v", args)
	}
}

func TestCanonicalRoundTrip(t *testing.T) {
	original, errs := FromQuery(url.Values{
		"company_id": {"7b0d7a3e-52f5-4b8e-9b55-3d2f6a1c9e10"},
		"date_from":  {"2026-01-01"},
		"date_to":    {"2026-03-31"},
		"kind":       {"sale,fee"},
		"currency":   {"brl"},
		"max_amount": {"12345678901234.123456"},
		"has_fee":    {"false"},
	})
	if len(errs) != 0 {
		t.Fatalf("erros inesperados: %v", errs)
	}
	rebuilt, errs := FromCanonical(original.Canonical())
	if len(errs) != 0 {
		t.Fatalf("erros na reconstrução: %v", errs)
	}
	whereA, argsA := original.Where("t", 1)
	whereB, argsB := rebuilt.Where("t", 1)
	if whereA != whereB || !reflect.DeepEqual(argsA, argsB) {
		t.Fatalf("filtro reconstruído difere:\n%s %v\n%s %v", whereA, argsA, whereB, argsB)
	}
	viaValues, _ := FromQuery(original.Values())
	whereC, argsC := viaValues.Where("t", 1)
	if whereA != whereC || !reflect.DeepEqual(argsA, argsC) {
		t.Fatalf("filtro via query string difere")
	}
}
