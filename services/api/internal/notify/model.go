package notify

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	QueueName = "mail"
	TaskType  = "mail.send"
)

type Accent string

const (
	AccentNeutral Accent = ""
	AccentOK      Accent = "ok"
	AccentWarn    Accent = "warn"
	AccentHot     Accent = "hot"
	AccentCold    Accent = "cold"
)

type Category string

const (
	CategoryAccount Category = "account"
	CategoryOps     Category = "ops"
	CategoryReview  Category = "review"
	CategoryDispute Category = "dispute"
)

type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Mono  bool   `json:"mono"`
}

type Template struct {
	Key         string
	Category    Category
	Accent      Accent
	Subject     string
	Eyebrow     string
	Title       string
	Lead        string
	Body        []string
	ActionLabel string
	Note        string
	Vars        []string
	Security    bool
}

type Request struct {
	Template       string            `json:"template"`
	To             Recipient         `json:"to"`
	ClientID       *uuid.UUID        `json:"client_id,omitempty"`
	UserID         *uuid.UUID        `json:"user_id,omitempty"`
	EntityType     string            `json:"entity_type,omitempty"`
	EntityID       string            `json:"entity_id,omitempty"`
	Vars           map[string]string `json:"vars,omitempty"`
	Facts          []Fact            `json:"facts,omitempty"`
	ActionPath     string            `json:"action_path,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
}

type Recipient struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

var ErrUnknownTemplate = errors.New("modelo de e-mail desconhecido")

func (r Request) validate() error {
	tpl, known := catalog[r.Template]
	if !known {
		return fmt.Errorf("%w: %s", ErrUnknownTemplate, r.Template)
	}
	if strings.TrimSpace(r.To.Email) == "" {
		return errors.New("destinatário sem endereço")
	}
	var missing []string
	for _, name := range tpl.Vars {
		if strings.TrimSpace(r.Vars[name]) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("modelo %s exige %s", r.Template, strings.Join(missing, ", "))
	}
	return nil
}

func (r Request) idempotency() string {
	if key := strings.TrimSpace(r.IdempotencyKey); key != "" {
		return key
	}
	parts := []string{r.Template, strings.ToLower(strings.TrimSpace(r.To.Email))}
	if r.EntityType != "" {
		parts = append(parts, r.EntityType, r.EntityID)
	}
	return strings.Join(parts, ":")
}

// Dispatcher é o que os outros pacotes recebem para enfileirar e-mail. O serviço de e-mail implementa
// os três caminhos: endereço explícito, um usuário pelo id, e a audiência de um cliente.
type Dispatcher interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, req Request) error
	EnqueueToUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, req Request) error
	EnqueueToClientTx(ctx context.Context, tx pgx.Tx, clientID uuid.UUID, permission string, req Request) error
}
