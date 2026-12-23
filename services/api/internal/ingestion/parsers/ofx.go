package parsers

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // garante America/Sao_Paulo mesmo em imagem sem base de fusos
	"unicode/utf8"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// OFX lê extratos OFX 1.x (SGML) e 2.x (XML), de conta (STMTRS) e de cartão (CCSTMTRS).
type OFX struct{}

// ofxDefaultZone é o fuso assumido para datas sem fuso informado.
const ofxDefaultZone = "America/Sao_Paulo"

// ofxMaxDepth limita o aninhamento de agregados, contra arquivo patológico.
const ofxMaxDepth = 64

// Parse implementa parsed.Parser.
func (OFX) Parse(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	return guard("OFX", func() (*parsed.File, error) { return parseOFX(ctx, in) })
}

// ofxAggregates são os agregados que o leitor conhece: nunca são tratados como tag de valor.
var ofxAggregates = setOf(
	"OFX", "SIGNONMSGSRSV1", "SONRS", "STATUS", "FI",
	"BANKMSGSRSV1", "CREDITCARDMSGSRSV1", "STMTTRNRS", "CCSTMTTRNRS", "STMTRS", "CCSTMTRS",
	"BANKACCTFROM", "CCACCTFROM", "BANKTRANLIST", "STMTTRN", "LEDGERBAL", "AVAILBAL",
	"PAYEE", "BANKACCTTO", "CCACCTTO", "CURRENCY", "ORIGCURRENCY", "BALLIST", "BAL",
	"INVSTMTMSGSRSV1", "INVSTMTTRNRS", "INVSTMTRS",
)

// ofxLeaves são as tags de valor conhecidas. Em SGML elas podem vir vazias e sem fechamento
// ("<MEMO>" seguido direto de "<FITID>"); sem esta lista, a tag vazia pareceria um agregado.
var ofxLeaves = setOf(
	"TRNTYPE", "DTPOSTED", "DTUSER", "DTAVAIL", "TRNAMT", "FITID", "CORRECTFITID", "CORRECTACTION",
	"SRVRTID", "CHECKNUM", "REFNUM", "SIC", "PAYEEID", "NAME", "EXTDNAME", "MEMO",
	"BANKID", "BRANCHID", "ACCTID", "ACCTTYPE", "ACCTKEY", "CURDEF", "DTSTART", "DTEND",
	"BALAMT", "DTASOF", "CODE", "SEVERITY", "MESSAGE", "DTSERVER", "LANGUAGE", "ORG", "FID",
	"TRNUID", "CLTCOOKIE", "DTPROFUP", "DTACCTUP", "USERKEY", "TSKEYEXPIRE", "SESSCOOKIE",
	"ADDR1", "ADDR2", "ADDR3", "CITY", "STATE", "POSTALCODE", "COUNTRY", "PHONE",
	"CURRATE", "CURSYM", "MKTGINFO", "DESC", "VALUE", "BALTYPE", "INTU.BID", "INTU.USERID",
)

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

var (
	ofxBodyRe      = regexp.MustCompile(`(?i)<OFX[\s>/]`)
	ofxHeaderKeyRe = regexp.MustCompile(`(?i)(OFXHEADER|DATA|VERSION|SECURITY|ENCODING|CHARSET|COMPRESSION|OLDFILEUID|NEWFILEUID)\s*:`)
	ofxPIRe        = regexp.MustCompile(`(?is)<\?OFX\b(.*?)\?>`)
	ofxXMLDeclRe   = regexp.MustCompile(`(?is)<\?xml\b(.*?)\?>`)
	ofxAttrRe      = regexp.MustCompile(`([A-Za-z_][\w.\-]*)\s*=\s*["']([^"']*)["']`)
	ofxDateRe      = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})(?:(\d{2})(\d{2})(\d{2})?(?:\.(\d{1,9}))?)?\s*(?:\[\s*([+-]?\d{1,2})(?:[.,](\d{1,2}))?(?::(\d{2}))?\s*(?::\s*([^\]]*))?\])?$`)
	ofxAmountRe    = regexp.MustCompile(`^([+-]?)(\d*)(?:\.(\d*))?$`)
)

// ofxHeader é o cabeçalho do arquivo, antes de <OFX>.
type ofxHeader struct {
	flavor  string // "sgml" ou "xml"
	missing bool
	fields  map[string]string
	xmlEnc  string
}

func parseOFXHeader(raw string) ofxHeader {
	h := ofxHeader{flavor: "sgml", fields: map[string]string{}}
	if pi := ofxPIRe.FindStringSubmatch(raw); pi != nil {
		h.flavor = "xml"
		for _, attr := range ofxAttrRe.FindAllStringSubmatch(pi[1], -1) {
			h.fields[strings.ToUpper(attr[1])] = strings.TrimSpace(attr[2])
		}
	}
	if decl := ofxXMLDeclRe.FindStringSubmatch(raw); decl != nil {
		h.flavor = "xml"
		for _, attr := range ofxAttrRe.FindAllStringSubmatch(decl[1], -1) {
			if strings.EqualFold(attr[1], "encoding") {
				h.xmlEnc = strings.TrimSpace(attr[2])
			}
		}
	}
	if h.flavor == "xml" {
		return h
	}
	// SGML: pares CHAVE:VALOR, um por linha ou todos na mesma linha.
	matches := ofxHeaderKeyRe.FindAllStringSubmatchIndex(raw, -1)
	for i, m := range matches {
		key := strings.ToUpper(raw[m[2]:m[3]])
		end := len(raw)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		if _, seen := h.fields[key]; !seen {
			h.fields[key] = strings.TrimSpace(raw[m[1]:end])
		}
	}
	h.missing = len(h.fields) == 0
	return h
}

// declaredCharset devolve a codificação declarada no cabeçalho, normalizada:
// "utf-8", "windows-1252", "iso-8859-1", "" (não declarada) ou o rótulo desconhecido em maiúsculas.
func (h ofxHeader) declaredCharset() string {
	label := h.xmlEnc
	if h.flavor == "sgml" {
		encoding := strings.ToUpper(h.fields["ENCODING"])
		if encoding == "UTF-8" || encoding == "UTF8" || encoding == "UNICODE" {
			return encUTF8
		}
		label = h.fields["CHARSET"]
	}
	switch strings.ToUpper(strings.TrimSpace(label)) {
	case "", "NONE":
		return ""
	case "UTF-8", "UTF8":
		return encUTF8
	case "1252", "WINDOWS-1252", "CP1252", "WIN1252":
		return encWin1252
	case "ISO-8859-1", "ISO8859-1", "8859-1", "LATIN1", "LATIN-1", "ISO_8859-1", "US-ASCII", "USASCII", "ASCII":
		return "iso-8859-1"
	}
	return strings.ToUpper(strings.TrimSpace(label))
}

// decodeOFXBody converte o corpo para UTF-8 respeitando a declaração do cabeçalho, mas
// conferindo-a contra os bytes: declaração que os bytes desmentem gera aviso.
func decodeOFXBody(body []byte, declared string, bom bool) (text, encoding string, warnings []string) {
	ascii := true
	for _, b := range body {
		if b >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	single := declared == encWin1252 || declared == "iso-8859-1"
	switch {
	case ascii:
		if single {
			return string(body), encWin1252, nil
		}
		return string(body), encUTF8, nil
	case utf8.Valid(body):
		switch {
		case bom || declared == encUTF8:
		case single:
			warnings = append(warnings, fmt.Sprintf(
				"O cabeçalho declara a codificação %s, mas o conteúdo é UTF-8 válido; foi lido como UTF-8.", declared))
		case declared == "":
			warnings = append(warnings, "O OFX não declara codificação; o conteúdo é UTF-8 válido e foi lido como UTF-8.")
		default:
			warnings = append(warnings, fmt.Sprintf(
				"Codificação declarada desconhecida (%s); o conteúdo é UTF-8 válido e foi lido como UTF-8.", declared))
		}
		return string(body), encUTF8, warnings
	}
	switch {
	case single:
	case declared == encUTF8 || bom:
		warnings = append(warnings,
			"O cabeçalho declara UTF-8, mas o conteúdo não é UTF-8 válido; foi lido como Windows-1252.")
	case declared == "":
		warnings = append(warnings, "O OFX não declara codificação; foi lido como Windows-1252.")
	default:
		warnings = append(warnings, fmt.Sprintf(
			"Codificação declarada desconhecida (%s); o conteúdo foi lido como Windows-1252.", declared))
	}
	// ISO-8859-1 é lido como Windows-1252, que é seu superconjunto nos caracteres imprimíveis.
	return decodeWin1252(body), encWin1252, warnings
}

// Tipos de token do corpo.
const (
	ofxEOF = iota
	ofxOpen
	ofxClose
	ofxText
)

type ofxToken struct {
	kind int
	name string
	text string
}

// ofxLexer separa o corpo em tags e texto, tolerando SGML: tags sem fechamento, tudo em uma
// linha, "<" solto no meio de um valor.
type ofxLexer struct {
	s       string
	i       int
	peeked  *ofxToken
	pending *ofxToken // fechamento sintético de <TAG/>
}

func (l *ofxLexer) peek() ofxToken {
	if l.peeked == nil {
		tok := l.read()
		l.peeked = &tok
	}
	return *l.peeked
}

func (l *ofxLexer) next() ofxToken {
	if l.peeked != nil {
		tok := *l.peeked
		l.peeked = nil
		return tok
	}
	return l.read()
}

func (l *ofxLexer) read() ofxToken {
	if l.pending != nil {
		tok := *l.pending
		l.pending = nil
		return tok
	}
	var text strings.Builder
	flush := func() (ofxToken, bool) {
		value := cleanCell(html.UnescapeString(text.String()))
		if value == "" {
			return ofxToken{}, false
		}
		return ofxToken{kind: ofxText, text: value}, true
	}
	for l.i < len(l.s) {
		lt := strings.IndexByte(l.s[l.i:], '<')
		if lt < 0 {
			text.WriteString(l.s[l.i:])
			l.i = len(l.s)
			break
		}
		text.WriteString(l.s[l.i : l.i+lt])
		at := l.i + lt
		rest := l.s[at:]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest, "-->")
			if end < 0 {
				l.i = len(l.s)
			} else {
				l.i = at + end + 3
			}
			continue
		case strings.HasPrefix(rest, "<![CDATA["):
			end := strings.Index(rest, "]]>")
			if end < 0 {
				text.WriteString(html.EscapeString(rest[9:]))
				l.i = len(l.s)
			} else {
				// O conteúdo de CDATA é literal: é escapado aqui porque o texto inteiro
				// passa por UnescapeString ao final.
				text.WriteString(html.EscapeString(rest[9:end]))
				l.i = at + end + 3
			}
			continue
		case strings.HasPrefix(rest, "<?") || strings.HasPrefix(rest, "<!"):
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				l.i = len(l.s)
			} else {
				l.i = at + end + 1
			}
			continue
		}
		name, closing, selfClosing, size := ofxTag(rest)
		if size == 0 {
			// "<" que não abre tag é texto.
			text.WriteByte('<')
			l.i = at + 1
			continue
		}
		if tok, ok := flush(); ok {
			l.i = at
			return tok
		}
		l.i = at + size
		if closing {
			return ofxToken{kind: ofxClose, name: name}
		}
		if selfClosing {
			l.pending = &ofxToken{kind: ofxClose, name: name}
		}
		return ofxToken{kind: ofxOpen, name: name}
	}
	if tok, ok := flush(); ok {
		return tok
	}
	return ofxToken{kind: ofxEOF}
}

// ofxTag reconhece uma tag no começo de s. Devolve size zero quando não é tag.
func ofxTag(s string) (name string, closing, selfClosing bool, size int) {
	i := 1
	if i < len(s) && s[i] == '/' {
		closing = true
		i++
	}
	start := i
	for i < len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(i > start && ((c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == ':')) {
			i++
			continue
		}
		break
	}
	if i == start {
		return "", false, false, 0
	}
	name = strings.ToUpper(s[start:i])
	// Depois do nome só pode vir o fim da tag ou atributos; os atributos são ignorados.
	for j := i; j < len(s) && j < i+512; j++ {
		switch s[j] {
		case '>':
			if j > i && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' && s[i] != '/' {
				return "", false, false, 0
			}
			return name, closing, s[j-1] == '/', j + 1
		case '<':
			return "", false, false, 0
		}
	}
	return "", false, false, 0
}

// ofxReader acumula o resultado enquanto percorre o corpo.
type ofxReader struct {
	file  *parsed.File
	stack []string

	stmt  *parsed.Statement
	entry *parsed.StatementEntry
	// entryTags conta as ocorrências de cada tag no lançamento em leitura.
	entryTags map[string]int
	entryIdx  int
	total     int
	seenIDs   map[string]int

	closedRoot   bool
	sawInvest    bool
	zoneAssumed  bool
	location     *time.Location
	statusCode   string
	statusDetail []string

	commaAmounts   int
	badAmounts     []string
	badDates       []string
	missingFITID   int
	duplicateFITID []string
	implicitCloses int
	repeatedTags   int
}

func parseOFX(ctx context.Context, in parsed.Input) (*parsed.File, error) {
	data := in.Data
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("arquivo OFX vazio: %w", parsed.ErrEmpty)
	}

	file := &parsed.File{Format: parsed.FormatOFX, Meta: map[string]string{}}
	var headerText, bodyText, encoding string

	_, utf16Guess := guessUTF16(data)
	if bytes.HasPrefix(data, bomUTF16LE) || bytes.HasPrefix(data, bomUTF16BE) || utf16Guess {
		dec := decodeText(data)
		file.Warnings = append(file.Warnings, dec.warnings...)
		loc := ofxBodyRe.FindStringIndex(dec.text)
		if loc == nil {
			return nil, ofxNoBody(dec.text)
		}
		headerText, bodyText, encoding = dec.text[:loc[0]], dec.text[loc[0]:], dec.encoding
	} else {
		bom := bytes.HasPrefix(data, bomUTF8)
		data = bytes.TrimPrefix(data, bomUTF8)
		loc := ofxBodyRe.FindIndex(data)
		if loc == nil {
			return nil, ofxNoBody(string(data[:min(len(data), 4096)]))
		}
		headerText = decodeWin1252(data[:loc[0]])
		var warnings []string
		bodyText, encoding, warnings = decodeOFXBody(data[loc[0]:], parseOFXHeader(headerText).declaredCharset(), bom)
		file.Warnings = append(file.Warnings, warnings...)
	}

	header := parseOFXHeader(headerText)
	file.Meta["ofx_flavor"] = header.flavor
	file.Meta["encoding"] = encoding
	if version := header.fields["VERSION"]; version != "" {
		file.Meta["ofx_version"] = version
	}
	if declared := header.declaredCharset(); declared != "" {
		file.Meta["charset_declared"] = declared
	}
	if header.missing {
		file.Meta["header"] = "missing"
		file.Warnings = append(file.Warnings, "O arquivo não tem cabeçalho OFX; a versão e a codificação foram deduzidas do conteúdo.")
	}

	r := &ofxReader{file: file}
	if loc, err := time.LoadLocation(ofxDefaultZone); err == nil {
		r.location = loc
	} else {
		r.location = time.FixedZone("-03", -3*3600)
	}
	if err := r.walk(ctx, bodyText); err != nil {
		return nil, err
	}
	if !r.closedRoot {
		return nil, fmt.Errorf("OFX truncado: o fechamento </OFX> não foi encontrado: %w", parsed.ErrCorrupted)
	}
	if len(file.Statements) == 0 {
		if r.sawInvest {
			return nil, fmt.Errorf("OFX de investimento (INVSTMTRS) não é suportado: %w", parsed.ErrUnsupportedFormat)
		}
		return nil, fmt.Errorf("OFX sem extrato de conta (STMTRS) nem de cartão (CCSTMTRS): %w", parsed.ErrEmpty)
	}
	r.finishWarnings()
	file.Meta["statements"] = strconv.Itoa(len(file.Statements))
	return file, nil
}

func ofxNoBody(sample string) error {
	if strings.Contains(strings.ToUpper(sample), "OFXHEADER") {
		return fmt.Errorf("cabeçalho OFX sem o corpo <OFX>: %w", parsed.ErrCorrupted)
	}
	return fmt.Errorf("o conteúdo não é OFX: %w", parsed.ErrUnsupportedFormat)
}

func (r *ofxReader) walk(ctx context.Context, body string) error {
	lx := &ofxLexer{s: body}
	steps := 0
	for {
		if steps++; steps%8192 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok := lx.next()
		switch tok.kind {
		case ofxEOF:
			return nil
		case ofxText:
			// Texto fora de tag de valor não pertence a nenhum campo.
		case ofxClose:
			if err := r.closeTag(tok.name); err != nil {
				return err
			}
		case ofxOpen:
			next := lx.peek()
			aggregate := ofxAggregates[tok.name]
			switch {
			case !aggregate && next.kind == ofxText:
				lx.next()
				if after := lx.peek(); after.kind == ofxClose && after.name == tok.name {
					lx.next()
				}
				r.leaf(tok.name, next.text)
			case !aggregate && next.kind == ofxClose && next.name == tok.name:
				lx.next()
				r.leaf(tok.name, "")
			case !aggregate && ofxLeaves[tok.name]:
				// Tag de valor vazia e sem fechamento.
				r.leaf(tok.name, "")
			default:
				if err := r.openTag(tok.name); err != nil {
					return err
				}
			}
		}
	}
}

func (r *ofxReader) openTag(name string) error {
	// Um agregado que não se aninha em si mesmo e reaparece aberto não foi fechado.
	switch name {
	case "STMTTRN", "STMTRS", "CCSTMTRS", "STMTTRNRS", "CCSTMTTRNRS", "BANKTRANLIST":
		for i := len(r.stack) - 1; i >= 0; i-- {
			if r.stack[i] == name {
				r.implicitCloses++
				if err := r.closeTag(name); err != nil {
					return err
				}
				break
			}
		}
	}
	if len(r.stack) >= ofxMaxDepth {
		return fmt.Errorf("OFX com mais de %d níveis de aninhamento: %w", ofxMaxDepth, parsed.ErrCorrupted)
	}
	r.stack = append(r.stack, name)
	switch name {
	case "STMTRS", "CCSTMTRS":
		r.stmt = &parsed.Statement{CreditCard: name == "CCSTMTRS", Entries: []parsed.StatementEntry{}}
		r.seenIDs = map[string]int{}
		r.entryIdx = 0
	case "STMTTRN":
		if r.stmt != nil {
			r.total++
			if r.total > limits.maxEntries {
				return fmt.Errorf("%w: mais de %d lançamentos no OFX", ErrLimitExceeded, limits.maxEntries)
			}
			r.entryIdx++
			r.entry = &parsed.StatementEntry{Raw: map[string]string{}}
			r.entryTags = map[string]int{}
		}
	case "INVSTMTRS":
		r.sawInvest = true
	case "STATUS":
		r.statusCode, r.statusDetail = "", nil
	}
	return nil
}

func (r *ofxReader) closeTag(name string) error {
	at := -1
	for i := len(r.stack) - 1; i >= 0; i-- {
		if r.stack[i] == name {
			at = i
			break
		}
	}
	if at < 0 {
		// Fechamento de tag de valor já consumida ou sem abertura: nada a fazer.
		return nil
	}
	for i := len(r.stack) - 1; i >= at; i-- {
		closing := r.stack[i]
		r.stack = r.stack[:i]
		switch closing {
		case "STMTTRN":
			r.finishEntry()
		case "STMTRS", "CCSTMTRS":
			r.finishEntry()
			r.finishStatement()
		case "STATUS":
			if r.statusCode != "" && r.statusCode != "0" {
				r.file.Warnings = append(r.file.Warnings, fmt.Sprintf(
					"O OFX informa status %s%s.", r.statusCode, joinDetail(r.statusDetail)))
			}
		case "OFX":
			r.closedRoot = true
		}
	}
	return nil
}

func joinDetail(parts []string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return " (" + strings.Join(kept, ": ") + ")"
}

func (r *ofxReader) parent() string {
	if len(r.stack) == 0 {
		return ""
	}
	return r.stack[len(r.stack)-1]
}

func (r *ofxReader) leaf(name, value string) {
	parent := r.parent()
	if r.entry != nil {
		key := name
		// Tag dentro de agregado do lançamento (PAYEE, BANKACCTTO) leva o caminho no nome.
		for i := len(r.stack) - 1; i >= 0 && r.stack[i] != "STMTTRN"; i-- {
			key = r.stack[i] + "." + key
		}
		// A contagem por tag evita procurar o próximo sufixo livre a cada repetição.
		r.entryTags[key]++
		if n := r.entryTags[key]; n > 1 {
			r.repeatedTags++
			key += "#" + strconv.Itoa(n)
		}
		r.entry.Raw[key] = value
		return
	}
	if r.stmt != nil {
		switch parent {
		case "STMTRS", "CCSTMTRS":
			if name == "CURDEF" {
				r.stmt.Currency = strings.ToUpper(value)
			}
		case "BANKACCTFROM", "CCACCTFROM":
			switch name {
			case "BANKID":
				r.stmt.BankID = value
			case "BRANCHID":
				r.stmt.BranchID = value
			case "ACCTID":
				r.stmt.AccountID = value
			case "ACCTTYPE":
				r.stmt.AccountType = value
			}
		case "BANKTRANLIST":
			switch name {
			case "DTSTART":
				r.stmt.PeriodStart = r.statementDate(name, value)
			case "DTEND":
				r.stmt.PeriodEnd = r.statementDate(name, value)
			}
		case "LEDGERBAL":
			switch name {
			case "BALAMT":
				amount, comma, ok := normalizeOFXAmount(value)
				switch {
				case !ok:
					r.badAmounts = append(r.badAmounts, fmt.Sprintf("saldo LEDGERBAL %q", value))
				case comma:
					r.commaAmounts++
				}
				r.stmt.LedgerBalance = amount
			case "DTASOF":
				r.stmt.BalanceAt = r.statementDate(name, value)
			}
		}
		return
	}
	switch parent {
	case "STATUS":
		switch name {
		case "CODE":
			r.statusCode = value
		case "SEVERITY", "MESSAGE":
			r.statusDetail = append(r.statusDetail, value)
		}
	case "SONRS":
		switch name {
		case "DTSERVER":
			r.file.Meta["server_date"] = value
		case "LANGUAGE":
			r.file.Meta["language"] = value
		}
	case "FI":
		switch name {
		case "ORG":
			r.file.Meta["institution_org"] = value
		case "FID":
			r.file.Meta["institution_fid"] = value
		}
	}
}

func (r *ofxReader) statementDate(tag, value string) *time.Time {
	if value == "" {
		return nil
	}
	t, assumed, ok := parseOFXDate(value, r.location)
	if !ok {
		r.badDates = append(r.badDates, fmt.Sprintf("%s %q", tag, value))
		return nil
	}
	if assumed {
		r.zoneAssumed = true
	}
	return &t
}

func (r *ofxReader) finishEntry() {
	if r.entry == nil {
		return
	}
	entry := r.entry
	r.entry = nil
	raw := entry.Raw
	entry.FITID = raw["FITID"]
	entry.Type = raw["TRNTYPE"]
	entry.Name = raw["NAME"]
	if entry.Name == "" {
		entry.Name = raw["PAYEE.NAME"]
	}
	entry.Memo = raw["MEMO"]
	entry.CheckNum = raw["CHECKNUM"]
	entry.RefNum = raw["REFNUM"]

	label := fmt.Sprintf("lançamento %d", r.entryIdx)
	if entry.FITID != "" {
		label += fmt.Sprintf(" (FITID %s)", entry.FITID)
	}

	if t, assumed, ok := parseOFXDate(raw["DTPOSTED"], r.location); ok {
		entry.PostedAt = t
		if assumed {
			r.zoneAssumed = true
		}
	} else {
		r.badDates = append(r.badDates, fmt.Sprintf("%s: DTPOSTED %q", label, raw["DTPOSTED"]))
	}

	amount, comma, ok := normalizeOFXAmount(raw["TRNAMT"])
	switch {
	case !ok:
		r.badAmounts = append(r.badAmounts, fmt.Sprintf("%s: TRNAMT %q", label, raw["TRNAMT"]))
	case comma:
		r.commaAmounts++
	}
	entry.Amount = amount

	if entry.FITID == "" {
		r.missingFITID++
	} else {
		if r.seenIDs[entry.FITID] == 1 {
			r.duplicateFITID = append(r.duplicateFITID, entry.FITID)
		}
		r.seenIDs[entry.FITID]++
	}
	r.stmt.Entries = append(r.stmt.Entries, *entry)
}

func (r *ofxReader) finishStatement() {
	if r.stmt == nil {
		return
	}
	r.file.Statements = append(r.file.Statements, *r.stmt)
	r.stmt = nil
	r.seenIDs = nil
}

func (r *ofxReader) finishWarnings() {
	add := func(format string, args ...any) {
		r.file.Warnings = append(r.file.Warnings, fmt.Sprintf(format, args...))
	}
	if r.zoneAssumed {
		r.file.Meta["timezone_assumed"] = ofxDefaultZone
		add("Há datas sem fuso horário no OFX; foi assumido o fuso %s.", ofxDefaultZone)
	}
	if r.commaAmounts > 0 {
		add("%d valor(es) usam vírgula como separador decimal; foram lidos com ponto.", r.commaAmounts)
	}
	if n := len(r.badAmounts); n > 0 {
		add("%d valor(es) não numérico(s) foram mantidos só no registro original, sem valor lido: %s.", n, joinSome(r.badAmounts, 5))
	}
	if n := len(r.badDates); n > 0 {
		add("%d data(s) inválida(s) foram mantidas só no registro original, sem data lida: %s.", n, joinSome(r.badDates, 5))
	}
	if r.missingFITID > 0 {
		add("%d lançamento(s) não têm identificador FITID.", r.missingFITID)
	}
	if n := len(r.duplicateFITID); n > 0 {
		add("%d identificador(es) FITID aparecem mais de uma vez no mesmo extrato: %s.", n, joinSome(r.duplicateFITID, 5))
	}
	if r.implicitCloses > 0 {
		add("%d agregado(s) sem tag de fechamento foram encerrados pela abertura do seguinte.", r.implicitCloses)
	}
	if r.repeatedTags > 0 {
		add("%d tag(s) aparecem repetidas no mesmo lançamento; as repetições foram mantidas no registro original com sufixo #2, #3...", r.repeatedTags)
	}
}

// joinSome lista os primeiros itens e indica quantos ficaram de fora.
func joinSome(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:max], "; ") + fmt.Sprintf("; e mais %d", len(items)-max)
}

// parseOFXDate lê AAAAMMDD, AAAAMMDDHHMM, AAAAMMDDHHMMSS e AAAAMMDDHHMMSS.XXX, com fuso
// opcional entre colchetes ("[-3:BRT]", "[-03:00]", "[0:GMT]", "[5.5:IST]").
//
// O instante devolvido mantém o deslocamento do arquivo, de modo que a data civil escrita
// no OFX continua recuperável. Sem fuso, usa fallback e devolve assumed verdadeiro.
func parseOFXDate(value string, fallback *time.Location) (t time.Time, assumed, ok bool) {
	m := ofxDateRe.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		return time.Time{}, false, false
	}
	num := func(s string) int {
		n, _ := strconv.Atoi(s)
		return n
	}
	year, month, day := num(m[1]), num(m[2]), num(m[3])
	hour, minute, second := num(m[4]), num(m[5]), num(m[6])
	nanos := 0
	if m[7] != "" {
		nanos = num((m[7] + "000000000")[:9])
	}
	if year < 1 || month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false, false
	}

	loc := fallback
	assumed = true
	if m[8] != "" {
		assumed = false
		hours := num(strings.TrimPrefix(m[8], "+"))
		negative := strings.HasPrefix(m[8], "-")
		minutes := 0
		switch {
		case m[10] != "":
			minutes = num(m[10])
		case m[9] != "":
			// Fração decimal de hora: "5.5" são 5h30.
			minutes = num((m[9] + "0")[:2]) * 60 / 100
		}
		if hours < -14 || hours > 14 || minutes > 59 {
			return time.Time{}, false, false
		}
		offset := hours * 3600
		if negative {
			offset -= minutes * 60
		} else {
			offset += minutes * 60
		}
		name := strings.TrimSpace(m[11])
		if name == "" {
			sign := "+"
			if offset < 0 {
				sign = "-"
			}
			abs := offset
			if abs < 0 {
				abs = -abs
			}
			name = fmt.Sprintf("%s%02d:%02d", sign, abs/3600, abs%3600/60)
		}
		loc = time.FixedZone(name, offset)
	}
	t = time.Date(year, time.Month(month), day, hour, minute, second, nanos, loc)
	// time.Date normaliza 31/02 para março: data inexistente é inválida.
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return time.Time{}, false, false
	}
	return t, assumed, true
}

// normalizeOFXAmount devolve o valor como decimal com ponto e sinal, sem perder casas.
// Vírgula decimal só é aceita quando inequívoca: uma única vírgula e nenhum ponto.
func normalizeOFXAmount(raw string) (amount string, comma, ok bool) {
	s := strings.TrimSpace(raw)
	if strings.Count(s, ",") == 1 && !strings.Contains(s, ".") {
		s = strings.Replace(s, ",", ".", 1)
		comma = true
	}
	m := ofxAmountRe.FindStringSubmatch(s)
	if m == nil || (m[2] == "" && m[3] == "") {
		return "", false, false
	}
	integer := strings.TrimLeft(m[2], "0")
	if integer == "" {
		integer = "0"
	}
	amount = integer
	if m[3] != "" {
		amount += "." + m[3]
	}
	if m[1] == "-" {
		amount = "-" + amount
	}
	return amount, comma, true
}
