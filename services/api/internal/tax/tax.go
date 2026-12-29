// Package tax implementa a inteligência tributária de apoio: perfil tributário por empresa com
// vigência, legislação versionada (tax_rules), alertas de alteração legislativa e a análise
// determinística que aplica regras vigentes e verificadas a dados reais do núcleo financeiro.
//
// Três garantias estruturam o pacote: o regime tributário nunca é presumido (BR-080), nenhuma
// regra é aplicada fora da própria vigência (BR-082) e regra não verificada não produz número
// (BR-083). A base de regras nasce vazia: nada aqui inventa legislação.
package tax

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/sylux/hermes/services/api/internal/notify"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ledger/txfilter"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

// Disclaimer é a ressalva de BR-085. Acompanha toda saída de análise tributária, na API e na tela.
const Disclaimer = "A plataforma é uma ferramenta de apoio à análise. Este resultado não é parecer e não substitui o contador ou o advogado responsável."

// EngineVersion identifica o motor de análise; muda quando o critério de apuração muda (BR-015).
const EngineVersion = "tax-analysis/1.0.0"

const (
	RegimeUndefined = "undefined"

	defaultLimit = 50
	maxLimit     = 200

	exclusionViolation = "23P01"
	uniqueViolation    = "23505"
)

var (
	// ErrNotFound cobre o recurso inexistente e o que a RLS não mostra ao escopo.
	ErrNotFound = errors.New("recurso não encontrado")
	// ErrOverlap indica vigência sobreposta a outra versão em vigor.
	ErrOverlap = errors.New("vigência sobreposta a outra versão em vigor")
	// ErrRuleKeyTaken indica identificador de regra já usado.
	ErrRuleKeyTaken = errors.New("identificador de regra já cadastrado")
	// ErrReplaced indica operação sobre versão já substituída por correção.
	ErrReplaced = errors.New("a versão já foi substituída por uma correção")
	// ErrNotLatest indica sucessão pedida sobre versão que não é a mais recente em vigor.
	ErrNotLatest = errors.New("só a versão mais recente pode ser sucedida")
	// ErrNoPrevious indica sucessão ou correção sem versão anterior.
	ErrNoPrevious = errors.New("não há versão anterior para suceder ou corrigir")
	// ErrProfileExists indica criação inicial quando a empresa já tem perfil.
	ErrProfileExists = errors.New("a empresa já tem perfil tributário")
	// ErrAlreadyAssessed indica alteração legislativa já avaliada.
	ErrAlreadyAssessed = errors.New("a alteração já tem avaliação de impacto registrada")
	ErrInvalidCursor   = errors.New("cursor de paginação inválido")
)

var (
	Regimes          = []string{"simples_nacional", "lucro_presumido", "lucro_real", RegimeUndefined}
	Scopes           = []string{"federal", "state", "municipal"}
	TaxTypes         = []string{"iss", "icms", "pis", "cofins", "irpj", "csll", "inss", "simples", "withholding", "ancillary_obligation", "other"}
	Sources          = []string{"receita_federal", "planalto", "dou", "sped", "state_portal", "city_portal", "bacen"}
	CalculationBases = []string{"none", "sales_gross", "inflow_gross"}
	VerifyStatuses   = []string{"verified", "disputed", "unverified"}
)

var (
	ruleKeyPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,79}$`)
	urlPattern          = regexp.MustCompile(`^https://[^\s]+$`)
	statePattern        = regexp.MustCompile(`^[A-Z]{2}$`)
	municipalityPattern = regexp.MustCompile(`^[0-9]{7}$`)
	cnaePattern         = regexp.MustCompile(`^[0-9]{7}$`)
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

// Actor identifica quem pediu a escrita, para a trilha.
type Actor struct {
	UserID    *uuid.UUID
	IP        string
	UserAgent string
	RequestID string
}

func (a Actor) entry(clientID *uuid.UUID, action, entityType, entityID string, before, after any) ops.Entry {
	return ops.Entry{ClientID: clientID, ActorUserID: a.UserID, Action: action, EntityType: entityType,
		EntityID: entityID, Before: before, After: after, IP: a.IP, UserAgent: a.UserAgent, RequestID: a.RequestID}
}

// Repository concentra o acesso às tabelas tributárias.
type Repository struct {
	database *db.DB
}

func NewRepository(database *db.DB) *Repository {
	return &Repository{database: database}
}

// Service expõe as operações do módulo; now é substituível nos testes de borda de data.
type Service struct {
	repo   *Repository
	now    func() time.Time
	mailer notify.Dispatcher
}

// UseMailer liga o aviso de regra tributária alterada por e-mail.
func (s *Service) UseMailer(m notify.Dispatcher) *Service {
	s.mailer = m
	return s
}

func NewService(repo *Repository) *Service {
	return &Service{repo: repo, now: time.Now}
}

// today devolve a data civil de hoje no fuso da instância.
func (s *Service) today() string {
	return s.now().In(txfilter.Location()).Format(time.DateOnly)
}

func parseDate(value string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, strings.TrimSpace(value))
	return t, err == nil
}

func mustDate(value string) time.Time {
	t, _ := time.Parse(time.DateOnly, value)
	return t
}

func dayBefore(date string) string {
	return mustDate(date).AddDate(0, 0, -1).Format(time.DateOnly)
}

func dayAfter(date string) string {
	return mustDate(date).AddDate(0, 0, 1).Format(time.DateOnly)
}

// covers informa se a vigência [from, to] contém a data; to nulo é vigência aberta.
func covers(from string, to *string, date string) bool {
	return from <= date && (to == nil || *to >= date)
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func trimPtr(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// parseRate aceita percentual como texto decimal com ponto, não negativo, com até 8 casas.
func parseRate(value string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(strings.TrimSpace(value))
	if err != nil || d.IsNegative() || d.Exponent() < -8 || d.GreaterThanOrEqual(decimal.New(1, 4)) {
		return decimal.Decimal{}, false
	}
	return d, true
}

type cursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"id"`
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal(cursor{At: at.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(value string) (*cursor, error) {
	if value == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var cur cursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.At.IsZero() || cur.ID == uuid.Nil {
		return nil, ErrInvalidCursor
	}
	return &cur, nil
}

// PageRequest é a paginação por cursor já validada.
type PageRequest struct {
	Limit  int
	Cursor string
}

func (p PageRequest) limit() int {
	if p.Limit < 1 {
		return defaultLimit
	}
	return min(p.Limit, maxLimit)
}

func pageOf(next string) *httpx.Page {
	return &httpx.Page{NextCursor: next, HasMore: next != ""}
}

func pgCode(err error) (code, constraint string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, pgErr.ConstraintName
	}
	return "", ""
}

// translateWrite converte as violações de restrição esperadas nos erros do domínio.
func translateWrite(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	switch code, constraint := pgCode(err); {
	case code == exclusionViolation:
		return ErrOverlap
	case code == uniqueViolation && constraint == "tax_rules_key_version_unique":
		return ErrRuleKeyTaken
	}
	return err
}

// companyRef é o mínimo que o módulo precisa da empresa.
type companyRef struct {
	ID        uuid.UUID
	ClientID  uuid.UUID
	LegalName string
	TaxRegime string
}

// loadCompany devolve ErrNotFound para empresa inexistente, excluída ou fora do escopo.
func loadCompany(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*companyRef, error) {
	query := `SELECT id, client_id, legal_name, tax_regime FROM companies WHERE id = $1 AND deleted_at IS NULL`
	if lock {
		query += ` FOR UPDATE`
	}
	var c companyRef
	err := tx.QueryRow(ctx, query, id).Scan(&c.ID, &c.ClientID, &c.LegalName, &c.TaxRegime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}
