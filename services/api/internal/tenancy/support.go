package tenancy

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
	ErrNotFound        = errors.New("cliente não encontrado")
	ErrCompanyNotFound = errors.New("empresa não encontrada")
	ErrTaxIDTaken      = errors.New("CNPJ já cadastrado")
	// ErrScopeForbidden indica escrita em clients por quem tem carteira restrita:
	// a política de RLS só admite criar, alterar ou excluir cliente com escopo irrestrito.
	ErrScopeForbidden = errors.New("operação exige escopo irrestrito de clientes")
	ErrInvalidCursor  = errors.New("cursor de paginação inválido")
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

// BlockedError explica por que uma exclusão lógica foi recusada (409).
type BlockedError struct {
	Subject string
	Reasons []string
	Hint    string
}

func (e *BlockedError) Error() string {
	text := e.Subject + " não pode ser excluído(a): " + strings.Join(e.Reasons, "; ") + "."
	if e.Hint != "" {
		text += " " + e.Hint
	}
	return text
}

// Actor identifica quem originou a escrita, para a trilha de auditoria.
type Actor struct {
	UserID    *uuid.UUID
	RequestID string
	IP        string
	UserAgent string
}

func writeLog(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, actor Actor,
	action, entityType string, entityID uuid.UUID, before, after any) error {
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
		 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::inet, $10, $11)`,
		clientID, actor.UserID, actorType, action, entityType, entityID.String(),
		beforeJSON, afterJSON, ip, nullable(actor.UserAgent), nullable(actor.RequestID))
	return err
}

func jsonOrNil(value any) (*string, error) {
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

func pgCode(err error) (code, constraint string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, pgErr.ConstraintName
	}
	return "", ""
}

const (
	pgUniqueViolation    = "23505"
	pgInsufficientRights = "42501"
)

// translateWrite converte as falhas previsíveis de escrita em erros de domínio; o resto segue como erro interno.
func translateWrite(err error) error {
	code, constraint := pgCode(err)
	switch {
	case code == pgUniqueViolation && strings.HasSuffix(constraint, "tax_id_unique"):
		return ErrTaxIDTaken
	case code == pgInsufficientRights:
		return ErrScopeForbidden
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
