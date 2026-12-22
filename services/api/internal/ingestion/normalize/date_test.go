package normalize

import (
	"errors"
	"testing"
	"time"
)

func saoPaulo(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		t.Fatalf("fuso %s indisponível: %v", DefaultTimezone, err)
	}
	return loc
}

func TestParseDateAceita(t *testing.T) {
	loc := saoPaulo(t)
	const layout = "2006-01-02 15:04:05.999999999"
	cases := []struct {
		raw     string
		format  string
		local   string // instante esperado, no fuso de São Paulo
		hasTime bool
	}{
		{"31/12/2026", "", "2026-12-31 00:00:00", false},
		{"31/12/2026", DateDMY, "2026-12-31 00:00:00", false},
		{"31-12-2026", "", "2026-12-31 00:00:00", false},
		{"31.12.2026", "", "2026-12-31 00:00:00", false},
		{"31/12/26", "", "2026-12-31 00:00:00", false},
		{"31/12/69", "", "2069-12-31 00:00:00", false},
		{"31/12/70", "", "1970-12-31 00:00:00", false},
		{"31/12/99", "", "1999-12-31 00:00:00", false},
		{"2026-12-31", "", "2026-12-31 00:00:00", false},
		{"2026-12-31", DateDMY, "2026-12-31 00:00:00", false},
		{"2026/12/31", "", "2026-12-31 00:00:00", false},
		{"2026-1-5", "", "2026-01-05 00:00:00", false},
		{"20261231", "", "2026-12-31 00:00:00", false},
		{"20261231", DateDMY, "2026-12-31 00:00:00", false},
		{"31122026", "", "2026-12-31 00:00:00", false},
		{"01022026", DateDMY, "2026-02-01 00:00:00", false},
		{"01022026", DateMDY, "2026-01-02 00:00:00", false},
		{" 31/12/2026 ", "", "2026-12-31 00:00:00", false},

		// Ordem dia/mês.
		{"1/2/2026", DateDMY, "2026-02-01 00:00:00", false},
		{"1/2/2026", DateMDY, "2026-01-02 00:00:00", false},
		{"01/02/2026", DateDMY, "2026-02-01 00:00:00", false},
		{"01/02/2026", DateMDY, "2026-01-02 00:00:00", false},
		{"05/05/2026", "", "2026-05-05 00:00:00", false},
		{"12/31/2026", "", "2026-12-31 00:00:00", false},
		{"12/31/2026", DateMDY, "2026-12-31 00:00:00", false},
		{"13/01/2026", DateYMD, "2026-01-13 00:00:00", false},
		{"26/12/31", DateYMD, "2026-12-31 00:00:00", false},

		// Horário, com e sem fuso.
		{"2026-12-31T14:30:00", "", "2026-12-31 14:30:00", true},
		{"2026-12-31 14:30:00", "", "2026-12-31 14:30:00", true},
		{"2026-12-31T14:30", "", "2026-12-31 14:30:00", true},
		{"2026-12-31T14:30:00Z", "", "2026-12-31 11:30:00", true},
		{"2026-12-31T14:30:00-03:00", "", "2026-12-31 14:30:00", true},
		{"2026-12-31T14:30:00+00:00", "", "2026-12-31 11:30:00", true},
		{"2026-12-31T14:30:00+0530", "", "2026-12-31 06:00:00", true},
		{"2026-12-31T14:30:00.123456Z", "", "2026-12-31 11:30:00.123456", true},
		{"31/12/2026 14:30", "", "2026-12-31 14:30:00", true},
		{"31/12/2026 14:30:59", "", "2026-12-31 14:30:59", true},
		{"31/12/2026 00:00:00", "", "2026-12-31 00:00:00", true},
		{"12/31/2026 02:30 PM", "", "2026-12-31 14:30:00", true},
		{"12/31/2026 12:05 AM", "", "2026-12-31 00:05:00", true},
		{"12/31/2026 12:05 PM", "", "2026-12-31 12:05:00", true},

		// Mês por extenso ou abreviado, em português e inglês.
		{"31/dez/2026", "", "2026-12-31 00:00:00", false},
		{"31/DEZ/2026", "", "2026-12-31 00:00:00", false},
		{"31 dez 2026", "", "2026-12-31 00:00:00", false},
		{"31-dez-26", "", "2026-12-31 00:00:00", false},
		{"31 de dezembro de 2026", "", "2026-12-31 00:00:00", false},
		{"15/mar/2026", "", "2026-03-15 00:00:00", false},
		{"15 de março de 2026", "", "2026-03-15 00:00:00", false},
		{"1 fev 2026", "", "2026-02-01 00:00:00", false},
		{"01/set/2026", "", "2026-09-01 00:00:00", false},
		{"Dec 31, 2026", "", "2026-12-31 00:00:00", false},
		{"December 31, 2026", "", "2026-12-31 00:00:00", false},
		{"31 Dec 2026", "", "2026-12-31 00:00:00", false},
		{"Feb 1 2026", "", "2026-02-01 00:00:00", false},
		{"31 dez 2026 14:30", "", "2026-12-31 14:30:00", true},
		// Mês por extenso não depende do formato.
		{"01/fev/2026", DateMDY, "2026-02-01 00:00:00", false},

		// Bissextos.
		{"29/02/2024", "", "2024-02-29 00:00:00", false},
		{"29/02/2000", "", "2000-02-29 00:00:00", false},
		{"2028-02-29", "", "2028-02-29 00:00:00", false},
	}
	for _, c := range cases {
		got, hasTime, err := ParseDate(c.raw, c.format, loc)
		if err != nil {
			t.Errorf("ParseDate(%q, %q): erro inesperado: %v", c.raw, c.format, err)
			continue
		}
		want, err := time.ParseInLocation(layout, c.local, loc)
		if err != nil {
			t.Fatalf("caso de teste inválido %q: %v", c.local, err)
		}
		if !got.Equal(want) || hasTime != c.hasTime {
			t.Errorf("ParseDate(%q, %q) = (%s, %v), esperado (%s, %v)",
				c.raw, c.format, got.In(loc).Format(layout), hasTime, c.local, c.hasTime)
		}
	}
}

func TestParseDateRecusa(t *testing.T) {
	loc := saoPaulo(t)
	cases := []struct {
		raw    string
		format string
		want   error
	}{
		{"", "", ErrEmptyValue},
		{"   ", "", ErrEmptyValue},
		{"-", "", ErrEmptyValue},

		// Ambíguas sem formato.
		{"01/02/2026", "", ErrAmbiguousDate},
		{"1/2/26", "", ErrAmbiguousDate},
		{"03-04-2026", "", ErrAmbiguousDate},
		{"01022026", "", ErrAmbiguousDate},
		{"01/02/2026", DateYMD, ErrAmbiguousDate},
		{"01/02/2026 10:00", "", ErrAmbiguousDate},

		// Impossíveis: nada é "normalizado" para o mês seguinte.
		{"31/02/2026", "", ErrInvalidDate},
		{"30/02/2024", "", ErrInvalidDate},
		{"29/02/2026", "", ErrInvalidDate},
		{"29/02/1900", "", ErrInvalidDate},
		{"31/04/2026", "", ErrInvalidDate},
		{"31/11/2026", DateDMY, ErrInvalidDate},
		{"00/01/2026", "", ErrInvalidDate},
		{"32/01/2026", "", ErrInvalidDate},
		{"15/13/2026", "", ErrInvalidDate},
		{"15/00/2026", DateDMY, ErrInvalidDate},
		{"12/31/2026", DateDMY, ErrInvalidDate},
		{"31/12/2026", DateMDY, ErrInvalidDate},
		{"2026-13-01", "", ErrInvalidDate},
		{"2026-02-30", "", ErrInvalidDate},
		{"2026-00-10", "", ErrInvalidDate},
		{"20261340", "", ErrInvalidDate},
		{"20260230", "", ErrInvalidDate},
		{"31/fev/2026", "", ErrInvalidDate},
		{"Feb 30, 2026", "", ErrInvalidDate},

		// Horários impossíveis.
		{"31/12/2026 24:00", "", ErrInvalidDate},
		{"31/12/2026 12:60", "", ErrInvalidDate},
		{"31/12/2026 12:00:60", "", ErrInvalidDate},
		{"31/12/2026 13:00 PM", "", ErrInvalidDate},
		{"2026-12-31T14:30:00+15:00", "", ErrInvalidDate},

		// Não são datas.
		{"abc", "", ErrInvalidDate},
		{"2026-12", "", ErrInvalidDate},
		{"12/2026", "", ErrInvalidDate},
		{"31/12-2026", "", ErrInvalidDate},
		{"31/foo/2026", "", ErrInvalidDate},
		{"31/12/2026abc", "", ErrInvalidDate},
		{"1234,56", "", ErrInvalidDate},
		{"31/12/202", "", ErrInvalidDate},
		{"31/12/2026", "aaaa", ErrInvalidDate},
	}
	for _, c := range cases {
		got, _, err := ParseDate(c.raw, c.format, loc)
		if !errors.Is(err, c.want) {
			t.Errorf("ParseDate(%q, %q) = (%s, %v), esperado erro %v", c.raw, c.format, got, err, c.want)
		}
	}
}

func TestParseDateFusoPadrao(t *testing.T) {
	got, hasTime, err := ParseDate("31/12/2026", "", nil)
	if err != nil || hasTime {
		t.Fatalf("ParseDate com fuso nulo: (%v, %v)", hasTime, err)
	}
	// Meia-noite em São Paulo (UTC−3) é 03:00 em UTC.
	if want := time.Date(2026, 12, 31, 3, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("instante = %s, esperado %s", got.UTC(), want)
	}
	inUTC, _, err := ParseDate("31/12/2026", "", time.UTC)
	if err != nil || !inUTC.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("ParseDate em UTC = (%s, %v)", inUTC, err)
	}
}

func TestDetectDateFormat(t *testing.T) {
	cases := []struct {
		samples   []string
		format    string
		ambiguous bool
	}{
		{[]string{"01/02/2026", "31/12/2026"}, DateDMY, false},
		{[]string{"01/02/2026", "12/31/2026"}, DateMDY, false},
		{[]string{"31/12/2026", "12/31/2026"}, "", true},
		{[]string{"01/02/2026", "03/04/2026"}, "", true},
		{[]string{"01/02/2026", "2026-12-31"}, "", true},
		{[]string{"2026-12-31", "2026-01-02T10:00:00"}, DateYMD, false},
		{[]string{"2026-01-02", "13/01/2026"}, DateDMY, false},
		{[]string{"05/05/2026"}, "", false},
		{[]string{"31/dez/2026"}, "", false},
		{[]string{"", "abc", "31/12/2026 10:30"}, DateDMY, false},
		{nil, "", false},
	}
	for _, c := range cases {
		format, ambiguous := DetectDateFormat(c.samples)
		if format != c.format || ambiguous != c.ambiguous {
			t.Errorf("DetectDateFormat(%q) = (%q, %v), esperado (%q, %v)", c.samples, format, ambiguous, c.format, c.ambiguous)
		}
	}
}
