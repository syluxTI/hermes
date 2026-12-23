package accounts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

var (
	ErrNotFound      = errors.New("conta financeira não encontrada")
	ErrInvalidCursor = errors.New("cursor de paginação inválido")
)

// ValidationError carrega o que o handler devolve como 422.
type ValidationError struct {
	Messages []string
	Fields   []httpx.FieldError
}

func (e *ValidationError) Error() string { return strings.Join(e.Messages, "; ") }

func (e *ValidationError) add(field, code, message string) {
	e.Messages = append(e.Messages, message)
	e.Fields = append(e.Fields, httpx.FieldError{Field: field, Code: code})
}

func (e *ValidationError) orNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

func invalid(field, code, message string) error {
	e := &ValidationError{}
	e.add(field, code, message)
	return e
}

// BlockedError explica por que a operação foi recusada pelo estado atual da conta (409).
type BlockedError struct {
	Detail string
}

func (e *BlockedError) Error() string { return e.Detail }

// Actor identifica quem originou a escrita, para a trilha de auditoria.
type Actor struct {
	UserID    *uuid.UUID
	RequestID string
	IP        string
	UserAgent string
}

// writeLog grava a trilha. before/after recebem apenas Account, que não tem campo para o número
// em claro nem para o cifrado: a trilha só conhece o número mascarado.
func writeLog(ctx context.Context, tx pgx.Tx, actor Actor, action string, before, after *Account) error {
	subject := after
	if subject == nil {
		subject = before
	}
	beforeJSON, err := jsonOrNil(before)
	if err != nil {
		return err
	}
	afterJSON, err := jsonOrNil(after)
	if err != nil {
		return err
	}
	actorType := "user"
	if actor.UserID == nil {
		actorType = "system"
	}
	var ip *string
	if parsed := net.ParseIP(actor.IP); parsed != nil {
		text := parsed.String()
		ip = &text
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO activity_logs
		   (client_id, actor_user_id, actor_type, action, entity_type, entity_id, before, after, ip, user_agent, request_id)
		 VALUES ($1, $2, $3, $4, 'financial_account', $5, $6::jsonb, $7::jsonb, $8::inet, $9, $10)`,
		subject.ClientID, actor.UserID, actorType, action, subject.ID.String(),
		beforeJSON, afterJSON, ip, nullable(actor.UserAgent), nullable(actor.RequestID))
	return err
}

func jsonOrNil(value *Account) (*string, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	return &text, nil
}

func nullable(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// PageRequest é a página pedida: tamanho e posição (chave de ordenação + id do último item visto).
type PageRequest struct {
	Limit int
	After *Cursor
}

type Cursor struct {
	Key string    `json:"k"`
	ID  uuid.UUID `json:"id"`
}

func EncodeCursor(key string, id uuid.UUID) string {
	raw, _ := json.Marshal(Cursor{Key: key, ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func DecodeCursor(value string) (*Cursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var cursor Cursor
	if err := json.Unmarshal(raw, &cursor); err != nil || cursor.ID == uuid.Nil {
		return nil, ErrInvalidCursor
	}
	return &cursor, nil
}

func (p PageRequest) limit() int {
	switch {
	case p.Limit <= 0:
		return DefaultPageSize
	case p.Limit > MaxPageSize:
		return MaxPageSize
	}
	return p.Limit
}

// Opt distingue campo ausente, campo nulo e campo com valor em corpos de PATCH.
type Opt[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (o *Opt[T]) UnmarshalJSON(raw []byte) error {
	o.Set = true
	if string(raw) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(raw, &o.Value)
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likePattern(term string) string {
	return "%" + likeEscaper.Replace(term) + "%"
}

const pgForeignKeyViolation = "23503"

// translateWrite converte a violação da FK composta (empresa de outro cliente) em erro de validação.
// A consulta prévia da empresa já cobre o caso comum; isto cobre a corrida e qualquer caminho futuro.
func translateWrite(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation &&
		pgErr.ConstraintName == "financial_accounts_company_fk" {
		return invalid("company_id", "invalid_reference", "company_id deve ser uma empresa do mesmo cliente da conta")
	}
	return err
}

func trimmedPtr(value *string) *string {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(*value)
	if text == "" {
		return nil
	}
	return &text
}

func oneOf(value string, allowed []string) bool {
	for _, item := range allowed {
		if item == value {
			return true
		}
	}
	return false
}
