package normalize

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // o fuso do arquivo precisa resolver mesmo em contêiner sem base de fusos
)

// Formatos de data aceitos em ParseDate e em model.Mapping.DateFormat.
const (
	DateDMY = "dmy"
	DateMDY = "mdy"
	DateYMD = "ymd"
)

// DefaultTimezone é o fuso das datas sem horário quando o mapeamento não informa outro.
const DefaultTimezone = "America/Sao_Paulo"

// Janela de século para ano com dois dígitos: 00–69 são 2000–2069; 70–99 são 1970–1999.
const twoDigitYearPivot = 70

var (
	// ErrInvalidDate indica texto que não é data, ou data impossível (31/02, mês 13).
	ErrInvalidDate = errors.New("data inválida")
	// ErrAmbiguousDate indica data como "01/02/2026" lida sem formato definido.
	ErrAmbiguousDate = errors.New("data ambígua")
)

const timePattern = `(\d{1,2}):(\d{2})(?::(\d{2})(?:[.,](\d{1,9}))?)?\s*(am|pm)?\s*(z|utc|gmt|[+-]\d{2}(?::?\d{2})?)?`

var (
	reYearFirst = regexp.MustCompile(`^(\d{4})([-/.])(\d{1,2})([-/.])(\d{1,2})(?:(?:t|\s+)` + timePattern + `)?$`)
	reCompact   = regexp.MustCompile(`^(\d{8})(?:(?:t|\s+)` + timePattern + `)?$`)
	reNumeric   = regexp.MustCompile(`^(\d{1,2})([-/.])(\d{1,2})([-/.])(\d{4}|\d{2})(?:(?:t|,?\s+)` + timePattern + `)?$`)
	reDayMonth  = regexp.MustCompile(`^(\d{1,2})(?:\s+de\s+|\s*[-/. ]\s*)([a-z]{3,9})\.?(?:\s+de\s+|\s*[-/., ]\s*)(\d{4}|\d{2})(?:,?\s+` + timePattern + `)?$`)
	reMonthDay  = regexp.MustCompile(`^([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?\s*,?\s+(\d{4})(?:,?\s+` + timePattern + `)?$`)
)

var monthNames = map[string]int{
	"jan": 1, "janeiro": 1, "january": 1,
	"fev": 2, "fevereiro": 2, "feb": 2, "february": 2,
	"mar": 3, "marco": 3, "march": 3,
	"abr": 4, "abril": 4, "apr": 4, "april": 4,
	"mai": 5, "maio": 5, "may": 5,
	"jun": 6, "junho": 6, "june": 6,
	"jul": 7, "julho": 7, "july": 7,
	"ago": 8, "agosto": 8, "aug": 8, "august": 8,
	"set": 9, "setembro": 9, "sep": 9, "sept": 9, "september": 9,
	"out": 10, "outubro": 10, "oct": 10, "october": 10,
	"nov": 11, "novembro": 11, "november": 11,
	"dez": 12, "dezembro": 12, "dec": 12, "december": 12,
}

// orderNone marca a data que nada comprova sobre a ordem dia/mês da coluna
// (mês por extenso, ou dia e mês iguais).
const orderNone = ""

// scannedDate é a data como escrita, antes de ser situada em um fuso.
type scannedDate struct {
	year, month, day     int
	hasTime              bool
	hour, minute, second int
	nanosecond           int
	zone                 *time.Location // nil quando o texto não traz fuso
	order                string         // DateDMY, DateMDY, DateYMD, orderNone
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func validDateFormat(format string) bool {
	return format == "" || format == DateDMY || format == DateMDY || format == DateYMD
}

func daysIn(year, month int) int {
	switch month {
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
	return 31
}

func validCivil(year, month, day int) bool {
	return year >= 1 && year <= 9999 && month >= 1 && month <= 12 && day >= 1 && day <= daysIn(year, month)
}

func expandYear(text string) int {
	year := atoi(text)
	if len(text) > 2 {
		return year
	}
	if year >= twoDigitYearPivot {
		return 1900 + year
	}
	return 2000 + year
}

// scanDate reconhece a data sem usar time.Parse, para que datas impossíveis sejam erro em vez de
// serem "normalizadas" para o mês seguinte.
func scanDate(raw string, format string) (scannedDate, error) {
	var out scannedDate
	if !validDateFormat(format) {
		return out, fmt.Errorf("%w: formato de data desconhecido %q", ErrInvalidDate, format)
	}
	if len(raw) > 128 {
		return out, fmt.Errorf("%w: texto longo demais", ErrInvalidDate)
	}
	s := fold(raw)
	switch s {
	case "", "-", "--", "---", "n/a", "n/d":
		return out, ErrEmptyValue
	}

	var timeParts []string
	switch {
	case reYearFirst.MatchString(s):
		m := reYearFirst.FindStringSubmatch(s)
		if m[2] != m[4] {
			return out, fmt.Errorf("%w: separadores diferentes", ErrInvalidDate)
		}
		out.year, out.month, out.day = atoi(m[1]), atoi(m[3]), atoi(m[5])
		out.order = DateYMD
		timeParts = m[6:]

	case reCompact.MatchString(s):
		m := reCompact.FindStringSubmatch(s)
		digits := m[1]
		year, month, day := atoi(digits[:4]), atoi(digits[4:6]), atoi(digits[6:])
		if year >= 1900 && year <= 2199 && validCivil(year, month, day) {
			out.year, out.month, out.day = year, month, day
			out.order = DateYMD
		} else if err := out.setDayMonth(atoi(digits[:2]), atoi(digits[2:4]), atoi(digits[4:]), format); err != nil {
			return out, err
		}
		timeParts = m[2:]

	case reNumeric.MatchString(s):
		m := reNumeric.FindStringSubmatch(s)
		if m[2] != m[4] {
			return out, fmt.Errorf("%w: separadores diferentes", ErrInvalidDate)
		}
		if format == DateYMD && len(m[1]) == 2 && len(m[5]) == 2 {
			out.year, out.month, out.day = expandYear(m[1]), atoi(m[3]), atoi(m[5])
			out.order = DateYMD
		} else if err := out.setDayMonth(atoi(m[1]), atoi(m[3]), expandYear(m[5]), format); err != nil {
			return out, err
		}
		timeParts = m[6:]

	case reDayMonth.MatchString(s):
		m := reDayMonth.FindStringSubmatch(s)
		month, ok := monthNames[m[2]]
		if !ok {
			return out, fmt.Errorf("%w: mês desconhecido", ErrInvalidDate)
		}
		out.year, out.month, out.day = expandYear(m[3]), month, atoi(m[1])
		timeParts = m[4:]

	case reMonthDay.MatchString(s):
		m := reMonthDay.FindStringSubmatch(s)
		month, ok := monthNames[m[1]]
		if !ok {
			return out, fmt.Errorf("%w: mês desconhecido", ErrInvalidDate)
		}
		out.year, out.month, out.day = atoi(m[3]), month, atoi(m[2])
		timeParts = m[4:]

	default:
		return out, fmt.Errorf("%w: formato não reconhecido", ErrInvalidDate)
	}

	if !validCivil(out.year, out.month, out.day) {
		return out, fmt.Errorf("%w: dia %d do mês %d de %d não existe", ErrInvalidDate, out.day, out.month, out.year)
	}
	if err := out.setTime(timeParts); err != nil {
		return out, err
	}
	return out, nil
}

// setDayMonth resolve a ordem dos dois primeiros números de uma data com o ano no fim.
func (d *scannedDate) setDayMonth(first, second, year int, format string) error {
	d.year = year
	switch format {
	case DateDMY:
		d.day, d.month, d.order = first, second, orderNone
		return nil
	case DateMDY:
		d.month, d.day, d.order = first, second, orderNone
		return nil
	}
	switch {
	case first < 1 || second < 1:
		return fmt.Errorf("%w: dia ou mês zero", ErrInvalidDate)
	case first > 12 && second > 12:
		return fmt.Errorf("%w: nem %d nem %d é um mês", ErrInvalidDate, first, second)
	case first > 12:
		d.day, d.month, d.order = first, second, DateDMY
	case second > 12:
		d.month, d.day, d.order = first, second, DateMDY
	case first == second:
		d.day, d.month, d.order = first, second, orderNone
	default:
		return fmt.Errorf("%w: %02d/%02d pode ser dia/mês ou mês/dia", ErrAmbiguousDate, first, second)
	}
	return nil
}

// setTime recebe os grupos de timePattern: hora, minuto, segundo, fração, am/pm e fuso.
func (d *scannedDate) setTime(parts []string) error {
	if len(parts) < 6 || parts[0] == "" {
		return nil
	}
	d.hasTime = true
	d.hour, d.minute, d.second = atoi(parts[0]), atoi(parts[1]), atoi(parts[2])
	if frac := parts[3]; frac != "" {
		d.nanosecond = atoi(frac + strings.Repeat("0", 9-len(frac)))
	}
	switch parts[4] {
	case "am", "pm":
		if d.hour < 1 || d.hour > 12 {
			return fmt.Errorf("%w: hora %d não existe no relógio de 12 horas", ErrInvalidDate, d.hour)
		}
		if parts[4] == "am" && d.hour == 12 {
			d.hour = 0
		} else if parts[4] == "pm" && d.hour != 12 {
			d.hour += 12
		}
	}
	if d.hour > 23 || d.minute > 59 || d.second > 59 {
		return fmt.Errorf("%w: horário %02d:%02d:%02d não existe", ErrInvalidDate, d.hour, d.minute, d.second)
	}
	switch zone := parts[5]; zone {
	case "":
	case "z", "utc", "gmt":
		d.zone = time.UTC
	default:
		digits := strings.ReplaceAll(zone[1:], ":", "")
		hours, minutes := atoi(digits[:2]), 0
		if len(digits) == 4 {
			minutes = atoi(digits[2:])
		}
		if hours > 14 || minutes > 59 {
			return fmt.Errorf("%w: fuso %q não existe", ErrInvalidDate, zone)
		}
		offset := hours*3600 + minutes*60
		if zone[0] == '-' {
			offset = -offset
		}
		d.zone = time.FixedZone("", offset)
	}
	return nil
}

// instant situa a data no fuso: o do próprio texto, quando ele traz um, ou loc.
func (d scannedDate) instant(loc *time.Location) time.Time {
	zone := d.zone
	if zone == nil {
		zone = loc
	}
	return time.Date(d.year, time.Month(d.month), d.day, d.hour, d.minute, d.second, d.nanosecond, zone)
}

// civil devolve a data civil no fuso loc. Sem fuso no texto, é a data como escrita — o que a
// mantém correta mesmo quando a meia-noite local não existe (início de horário de verão).
func (d scannedDate) civil(loc *time.Location) (year, month, day int) {
	if d.zone == nil {
		return d.year, d.month, d.day
	}
	y, m, dd := d.instant(loc).In(loc).Date()
	return y, int(m), dd
}

func defaultLocation() *time.Location {
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		return time.FixedZone("-03", -3*3600)
	}
	return loc
}

// ParseDate lê uma data, com ou sem horário.
//
// Aceita dd/mm/aaaa, dd-mm-aaaa, dd.mm.aaaa, dd/mm/aa, aaaa-mm-dd, aaaa/mm/dd, aaaammdd,
// ISO 8601 com hora e com ou sem fuso, "dd/mm/aaaa hh:mm[:ss]" e mês por extenso ou abreviado
// em português e inglês ("31/dez/2026", "31 de dezembro de 2026", "Dec 31, 2026").
//
// format é "dmy", "mdy", "ymd" ou vazio, e só decide a ordem de datas numéricas com o ano no fim.
// Ano com quatro dígitos na frente é sempre ano-mês-dia. Com formato vazio (ou "ymd"), a ordem é
// deduzida quando um dos números é maior que 12; se os dois são ≤ 12 e diferentes, o resultado é
// ErrAmbiguousDate. Ano com dois dígitos: 00–69 → 2000–2069, 70–99 → 1970–1999.
//
// Data impossível (31/02, mês 13, 29/02 fora de ano bissexto) devolve ErrInvalidDate; texto vazio
// devolve ErrEmptyValue. Data sem horário vira 00:00:00 em loc; horário sem fuso é interpretado
// em loc; horário com fuso explícito é respeitado. loc nulo significa America/Sao_Paulo.
func ParseDate(raw string, format string, loc *time.Location) (t time.Time, hasTime bool, err error) {
	scanned, err := scanDate(raw, format)
	if err != nil {
		return time.Time{}, false, err
	}
	if loc == nil {
		loc = defaultLocation()
	}
	return scanned.instant(loc), scanned.hasTime, nil
}

// DetectDateFormat decide a ordem dia/mês de uma coluna inteira.
//
// Um valor com dia maior que 12 fixa o formato ("31/12/2026" fixa "dmy"; "12/31/2026" fixa "mdy").
// ambiguous é verdadeiro quando há valores conflitantes ou quando existe data ambígua
// ("01/02/2026") e nenhum valor da coluna a resolve. Coluna só com datas de ano na frente devolve
// "ymd"; coluna sem nenhuma data reconhecível devolve formato vazio e ambiguous falso.
func DetectDateFormat(samples []string) (format string, ambiguous bool) {
	var dmy, mdy, ymd, undecided bool
	for _, sample := range samples {
		scanned, err := scanDate(sample, "")
		switch {
		case errors.Is(err, ErrAmbiguousDate):
			undecided = true
		case err != nil:
		case scanned.order == DateDMY:
			dmy = true
		case scanned.order == DateMDY:
			mdy = true
		case scanned.order == DateYMD:
			ymd = true
		}
	}
	switch {
	case dmy && mdy:
		return "", true
	case dmy:
		return DateDMY, false
	case mdy:
		return DateMDY, false
	case undecided:
		return "", true
	case ymd:
		return DateYMD, false
	default:
		return "", false
	}
}
