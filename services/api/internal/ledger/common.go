// Package ledger expõe a leitura do núcleo financeiro (transações, movimentações, extratos e taxas)
// e o lançamento manual de transações.
//
// Dinheiro nunca passa por float: os valores NUMERIC são lidos do banco como texto e saem no JSON
// como string decimal com seis casas. Valor desconhecido é null, nunca zero.
package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
)

// Erros de domínio devolvidos pelo repositório.
var (
	ErrNotFound            = errors.New("registro não encontrado")
	ErrInvalidCursor       = errors.New("cursor inválido")
	ErrIdempotencyConflict = errors.New("chave de idempotência já usada com outro conteúdo")
	ErrImportedImmutable   = errors.New("registro importado não pode ser excluído")
)

// FieldError descreve um campo recusado na validação.
type FieldError struct {
	Field string
	Code  string
}

// ValidationError agrupa os campos recusados e a mensagem para o usuário.
type ValidationError struct {
	Detail string
	Fields []FieldError
}

func (e *ValidationError) Error() string { return e.Detail }

func invalid(detail string, fields ...FieldError) *ValidationError {
	return &ValidationError{Detail: detail, Fields: fields}
}

const (
	defaultLimit = 50
	maxLimit     = 200
)

// Page é o resultado de paginação por cursor.
type Page struct {
	NextCursor string
	HasMore    bool
}

// NamedRef identifica um recurso relacionado pelo id e pelo nome de exibição.
type CompanyRef struct {
	ID        uuid.UUID `json:"id"`
	LegalName string    `json:"legal_name"`
}

type AccountRef struct {
	ID          uuid.UUID `json:"id"`
	DisplayName string    `json:"display_name"`
}

func accountRef(id *uuid.UUID, name *string) *AccountRef {
	if id == nil || name == nil {
		return nil
	}
	return &AccountRef{ID: *id, DisplayName: *name}
}

// cursor é o marcador opaco de keyset: a chave de ordenação e o id do último item entregue.
// Seq é a chave intermediária das listagens que desempatam pela sequência de origem; o cursor
// carrega todas as chaves do ORDER BY.
type cursor struct {
	Sort  string `json:"s"`
	Value string `json:"v"`
	Seq   *int64 `json:"q,omitempty"`
	ID    string `json:"i"`
}

func encodeCursor(sort, value string, id uuid.UUID) string {
	raw, _ := json.Marshal(cursor{Sort: sort, Value: value, ID: id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func encodeSequenceCursor(sort, value string, sequence *int64, id uuid.UUID) string {
	seq := sequenceKey(sequence)
	raw, _ := json.Marshal(cursor{Sort: sort, Value: value, Seq: &seq, ID: id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// sequenceKey é o valor de COALESCE(source_sequence, 0): lançamento sem arquivo de origem vale 0.
func sequenceKey(sequence *int64) int64 {
	if sequence == nil {
		return 0
	}
	return *sequence
}

func decodeCursor(token, sort string) (*cursor, error) {
	if token == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, ErrInvalidCursor
	}
	if c.Sort != sort || c.Value == "" {
		return nil, ErrInvalidCursor
	}
	if _, err := uuid.Parse(c.ID); err != nil {
		return nil, ErrInvalidCursor
	}
	return &c, nil
}

func timeCursorValue(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func validTimeCursor(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func validDateCursor(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}

var amountPattern = regexp.MustCompile(`^[0-9]{1,14}(\.[0-9]{1,6})?$`)

// parseAmount aceita apenas magnitude decimal não negativa, com até 14 dígitos inteiros e 6 casas.
func parseAmount(raw string) (decimal.Decimal, bool) {
	if !amountPattern.MatchString(raw) {
		return decimal.Decimal{}, false
	}
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Decimal{}, false
	}
	return value, true
}

func parseLimit(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultLimit, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxLimit {
		return 0, false
	}
	return n, true
}

// dateRange reaproveita a regra de datas do txfilter: AAAA-MM-DD é data civil no fuso da instância
// (date_to inclusivo) e RFC 3339 é instante exato (date_to exclusivo).
type dateRange struct {
	From    *time.Time
	To      *time.Time // exclusivo
	FromRaw string
	ToRaw   string
}

func parseDateRange(q url.Values) (dateRange, []FieldError) {
	values := url.Values{}
	if v := strings.TrimSpace(q.Get("date_from")); v != "" {
		values.Set("date_from", v)
	}
	if v := strings.TrimSpace(q.Get("date_to")); v != "" {
		values.Set("date_to", v)
	}
	f, errs := txfilter.FromQuery(values)
	var out []FieldError
	for _, e := range errs {
		out = append(out, FieldError{Field: e.Field, Code: e.Code})
	}
	return dateRange{From: f.DateFrom, To: f.DateTo, FromRaw: values.Get("date_from"), ToRaw: values.Get("date_to")}, out
}

func parseOptionalUUID(q url.Values, name string, errs *[]FieldError) *uuid.UUID {
	raw := strings.TrimSpace(q.Get(name))
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		*errs = append(*errs, FieldError{Field: name, Code: "invalid_uuid"})
		return nil
	}
	return &id
}

func parseOptionalBool(q url.Values, name string, errs *[]FieldError) *bool {
	switch strings.TrimSpace(q.Get(name)) {
	case "":
		return nil
	case "true":
		v := true
		return &v
	case "false":
		v := false
		return &v
	default:
		*errs = append(*errs, FieldError{Field: name, Code: "invalid_value"})
		return nil
	}
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// canonicalJSON reserializa um documento JSON com chaves ordenadas, sem espaços e preservando
// os números como vieram. É a forma usada para calcular e conferir hashes de conteúdo.
func canonicalJSON(raw []byte, escapeHTML bool) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(escapeHTML)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
