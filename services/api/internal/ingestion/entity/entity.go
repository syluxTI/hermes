package entity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

const contentHashVersion = "hermes.entity.v1"

const fieldCompanyID = model.Field("company_id")

const fieldContacts = model.Field("contacts")

type Sealer interface {
	Seal(plain []byte) ([]byte, error)
}

type Record struct {
	Target model.Target           `json:"target"`
	Values map[model.Field]string `json:"values"`
	Sealed map[model.Field]string `json:"sealed,omitempty"`
}

func (r Record) Get(field model.Field) string { return r.Values[field] }

func (r Record) Text(field model.Field) *string {
	value := strings.TrimSpace(r.Values[field])
	if value == "" {
		return nil
	}
	return &value
}

func (r *Record) Set(field model.Field, value string) {
	if value == "" {
		return
	}
	if r.Values == nil {
		r.Values = map[model.Field]string{}
	}
	r.Values[field] = value
}

func (r *Record) seal(field model.Field, encrypted []byte) {
	if r.Sealed == nil {
		r.Sealed = map[model.Field]string{}
	}
	r.Sealed[field] = hex.EncodeToString(encrypted)
}

func ContentHash(r Record) string {
	fields := make([]string, 0, len(r.Values))
	for field := range r.Values {
		fields = append(fields, string(field))
	}
	sort.Strings(fields)
	var b strings.Builder
	b.WriteString(contentHashVersion)
	b.WriteByte('\n')
	b.WriteString("target=")
	b.WriteString(string(r.Target))
	b.WriteByte('\n')
	for _, field := range fields {
		value := r.Values[model.Field(field)]
		b.WriteString(field)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(len(value)))
		b.WriteByte(':')
		b.WriteString(value)
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

type issues []model.Issue

func (i *issues) fail(field model.Field, code, format string, args ...any) {
	*i = append(*i, model.Issue{Field: field, Code: code, Severity: model.SeverityError,
		Message: fmt.Sprintf(format, args...)})
}

func (i *issues) warn(field model.Field, code, format string, args ...any) {
	*i = append(*i, model.Issue{Field: field, Code: code, Severity: model.SeverityWarning,
		Message: fmt.Sprintf(format, args...)})
}

type fieldSpec struct {
	key         model.Field
	label       string
	required    bool
	description string
	synonyms    []string
	defaultedBy func(m model.Mapping) bool
}

func (s fieldSpec) satisfied(m model.Mapping) bool {
	if _, ok := m.Columns[s.key]; ok {
		return true
	}
	return s.defaultedBy != nil && s.defaultedBy(m)
}

type Options struct {
	ClientID     uuid.UUID
	CompanyTaxID string
	Sealer       Sealer
}

type Lookup struct {
	ClientID uuid.UUID
	Keys     []string
}

type Item struct {
	StagingID   uuid.UUID
	RawID       uuid.UUID
	RecID       uuid.UUID
	Payload     []byte
	PayloadHash string
	NaturalKey  string
	TableIndex  int
	RowNumber   int
	Record      Record
}

type Promotion struct {
	ClientID    uuid.UUID
	CompanyID   uuid.UUID
	IngestionID uuid.UUID
	FileName    string
	UserID      *uuid.UUID
	ActorType   string
	IP          *string
	UserAgent   *string
	RequestID   *string
	Items       []Item
}

type Descriptor struct {
	target       model.Target
	label        string
	recordType   string
	permission   string
	unrestricted bool
	specs        []fieldSpec
	sensitive    []model.Field
	redact       func(field model.Field, cell string) string
	extraCheck   func(m model.Mapping, found *issues)
	normalizeRow func(get func(model.Field) string, m model.Mapping, opts Options, out *Record, found *issues)
	naturalKey   func(r Record) string
	resolve      func(ctx context.Context, tx pgx.Tx, in Lookup, records []*Record) ([][]model.Issue, error)
	existing     func(ctx context.Context, tx pgx.Tx, in Lookup) (map[string]uuid.UUID, error)
	promote      func(ctx context.Context, tx pgx.Tx, in Promotion) ([]uuid.UUID, error)
}

func (d *Descriptor) Target() model.Target { return d.target }

func (d *Descriptor) Label() string { return d.label }

func (d *Descriptor) RecordType() string { return d.recordType }

func (d *Descriptor) Permission() string { return d.permission }

func (d *Descriptor) RequiresUnrestrictedScope() bool { return d.unrestricted }

func (d *Descriptor) Fields() []normalize.FieldInfo {
	out := make([]normalize.FieldInfo, 0, len(d.specs))
	for _, spec := range d.specs {
		out = append(out, normalize.FieldInfo{Key: spec.key, Label: spec.label,
			Required: spec.required, Description: spec.description})
	}
	return out
}

func (d *Descriptor) Sensitive() []model.Field {
	return append([]model.Field(nil), d.sensitive...)
}

func (d *Descriptor) Redact(field model.Field, cell string) string {
	if d.redact == nil {
		return strings.Repeat("*", len([]rune(cell)))
	}
	return d.redact(field, cell)
}

func (d *Descriptor) spec(field model.Field) *fieldSpec {
	for i := range d.specs {
		if d.specs[i].key == field {
			return &d.specs[i]
		}
	}
	return nil
}

func (d *Descriptor) fieldLabel(field model.Field) string {
	if spec := d.spec(field); spec != nil {
		return spec.label
	}
	return string(field)
}

func tableWidth(table parsed.Table) int {
	width := 0
	for _, row := range table.Rows {
		if len(row) > width {
			width = len(row)
		}
	}
	return width
}

func validDateFormat(format string) bool {
	switch format {
	case "", "dmy", "mdy", "ymd":
		return true
	}
	return false
}

func validDecimalStyle(style string) bool {
	switch style {
	case "", "br", "us":
		return true
	}
	return false
}

func (d *Descriptor) CheckMapping(m model.Mapping, table parsed.Table) []model.Issue {
	var found issues
	if m.HeaderRow < -1 || m.HeaderRow >= len(table.Rows) {
		found.fail("", normalize.CodeInvalidMapping,
			"A linha de cabeçalho (%d) está fora da tabela, que tem %d linhas.", m.HeaderRow, len(table.Rows))
	} else if len(normalize.DataRows(table, m)) == 0 {
		found.fail("", normalize.CodeInvalidMapping,
			"A tabela não tem nenhuma linha de dados depois do cabeçalho e das linhas ignoradas.")
	}
	for _, index := range m.SkipRows {
		if index < 0 || index >= len(table.Rows) {
			found.fail("", normalize.CodeInvalidMapping,
				"A linha ignorada %d está fora da tabela, que tem %d linhas.", index, len(table.Rows))
			break
		}
	}
	if !validDateFormat(m.DateFormat) {
		found.fail("", normalize.CodeInvalidMapping, "Formato de data desconhecido: %q (use dmy, mdy ou ymd).", m.DateFormat)
	}
	if !validDecimalStyle(m.DecimalStyle) {
		found.fail("", normalize.CodeInvalidMapping, "Separador decimal desconhecido: %q (use br ou us).", m.DecimalStyle)
	}

	fields := make([]model.Field, 0, len(m.Columns))
	for field := range m.Columns {
		fields = append(fields, field)
	}
	sort.Slice(fields, func(a, b int) bool { return fields[a] < fields[b] })

	width := tableWidth(table)
	mapped := make(map[model.Field]bool, len(fields))
	byColumn := map[int][]model.Field{}
	for _, field := range fields {
		index := m.Columns[field]
		if d.spec(field) == nil {
			found.fail(field, normalize.CodeInvalidMapping,
				"O campo %q não existe para o destino %q.", string(field), d.label)
			continue
		}
		if index < 0 || index >= width {
			found.fail(field, normalize.CodeInvalidMapping,
				"%s: a coluna %d não existe na tabela, que tem %d colunas.", d.fieldLabel(field), index+1, width)
			continue
		}
		mapped[field] = true
		byColumn[index] = append(byColumn[index], field)
	}
	columns := make([]int, 0, len(byColumn))
	for index := range byColumn {
		columns = append(columns, index)
	}
	sort.Ints(columns)
	for _, index := range columns {
		sharing := byColumn[index]
		for i := 1; i < len(sharing); i++ {
			found.fail(sharing[i], normalize.CodeInvalidMapping,
				"A coluna %d está mapeada para \"%s\" e para \"%s\"; no cadastro cada coluna alimenta um campo só.",
				index+1, d.fieldLabel(sharing[0]), d.fieldLabel(sharing[i]))
		}
	}
	for _, spec := range d.specs {
		if spec.required && !mapped[spec.key] && !spec.satisfied(m) {
			found.fail(spec.key, model.CodeRequired, "Falta indicar a coluna de \"%s\".", spec.label)
		}
	}
	if d.extraCheck != nil {
		d.extraCheck(m, &found)
	}
	return found
}

func (d *Descriptor) Suggest(table parsed.Table) model.Suggestion {
	m := model.Mapping{HeaderRow: table.HeaderRow, Columns: map[model.Field]int{}}
	suggestion := model.Suggestion{Reasons: map[model.Field]string{}}
	var headers []string
	if table.HeaderRow >= 0 && table.HeaderRow < len(table.Rows) {
		headers = table.Rows[table.HeaderRow]
	}
	taken := map[int]bool{}
	for _, spec := range d.specs {
		for index, raw := range headers {
			if taken[index] {
				continue
			}
			key := normalize.Key(raw)
			if key == "" {
				continue
			}
			matched := false
			for _, synonym := range spec.synonyms {
				if key == synonym {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			m.Columns[spec.key] = index
			taken[index] = true
			suggestion.Reasons[spec.key] = fmt.Sprintf("coluna %d (%q) reconhecida pelo título",
				index+1, normalize.CleanText(raw, 80))
			break
		}
	}
	requiredTotal, requiredFound, optionalTotal, optionalFound := 0, 0, 0, 0
	for _, spec := range d.specs {
		_, ok := m.Columns[spec.key]
		if spec.required {
			requiredTotal++
			if ok {
				requiredFound++
			} else {
				suggestion.Missing = append(suggestion.Missing, spec.key)
			}
			continue
		}
		optionalTotal++
		if ok {
			optionalFound++
		}
	}
	suggestion.Complete = requiredTotal > 0 && requiredFound == requiredTotal
	confidence := 0.0
	if requiredTotal > 0 {
		confidence += 0.75 * float64(requiredFound) / float64(requiredTotal)
	}
	if optionalTotal > 0 {
		confidence += 0.25 * float64(optionalFound) / float64(optionalTotal)
	}
	suggestion.Confidence = confidence
	suggestion.Mapping = m
	return suggestion
}

func (d *Descriptor) Normalize(cells []string, m model.Mapping, opts Options) (Record, []model.Issue) {
	get := func(field model.Field) string {
		index, ok := m.Columns[field]
		if !ok || index < 0 || index >= len(cells) {
			return ""
		}
		return strings.TrimSpace(strings.ReplaceAll(cells[index], " ", " "))
	}
	out := Record{Target: d.target, Values: map[model.Field]string{}}
	var found issues
	d.normalizeRow(get, m, opts, &out, &found)
	return out, found
}

func (d *Descriptor) NaturalKey(r Record) string { return d.naturalKey(r) }

func (d *Descriptor) Resolve(ctx context.Context, tx pgx.Tx, in Lookup, records []*Record) ([][]model.Issue, error) {
	if d.resolve == nil {
		return make([][]model.Issue, len(records)), nil
	}
	return d.resolve(ctx, tx, in, records)
}

func (d *Descriptor) Existing(ctx context.Context, tx pgx.Tx, in Lookup) (map[string]uuid.UUID, error) {
	if len(in.Keys) == 0 {
		return map[string]uuid.UUID{}, nil
	}
	return d.existing(ctx, tx, in)
}

func (d *Descriptor) Promote(ctx context.Context, tx pgx.Tx, in Promotion) ([]uuid.UUID, error) {
	if len(in.Items) == 0 {
		return nil, nil
	}
	return d.promote(ctx, tx, in)
}

var registry = map[model.Target]*Descriptor{
	model.TargetClients:           clientsDescriptor,
	model.TargetCompanies:         companiesDescriptor,
	model.TargetFinancialAccounts: accountsDescriptor,
}

func For(target model.Target) (*Descriptor, bool) {
	descriptor, ok := registry[target]
	return descriptor, ok
}

func Known(target model.Target) bool {
	_, ok := registry[target]
	return ok
}

func Targets() []model.Target {
	return []model.Target{model.TargetClients, model.TargetCompanies, model.TargetFinancialAccounts}
}

func collect(rows pgx.Rows, err error) ([]uuid.UUID, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}
