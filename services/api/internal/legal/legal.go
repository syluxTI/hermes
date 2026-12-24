package legal

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Kind string

const (
	KindTerms   Kind = "terms_of_use"
	KindPrivacy Kind = "privacy_policy"
	KindCookies Kind = "cookie_policy"
)

const (
	ContextFirstAccess = "first_access"
	ContextNewVersion  = "new_version"
	ContextSettings    = "settings"
)

const (
	DecisionAcceptedAll      = "accepted_all"
	DecisionRejectedOptional = "rejected_optional"
	DecisionCustom           = "custom"
	DecisionWithdrawn        = "withdrawn"
)

const (
	CategoryNecessary   = "necessary"
	CategoryPreferences = "preferences"
)

const (
	VisitorCookieName = "hermes_visitor"
	ConsentCookieName = "hermes_consent"
	RefreshCookieName = "hermes_refresh"
	ThemeStorageKey   = "hermes_theme"

	VisitorCookieTTL = 365 * 24 * time.Hour
)

var (
	ErrUnknownKind     = errors.New("tipo de documento legal desconhecido")
	ErrNoDocument      = errors.New("não há versão vigente deste documento")
	ErrStaleVersion    = errors.New("a versão aceita não é mais a vigente")
	ErrContentMismatch = errors.New("o texto aceito não corresponde ao texto vigente")
	ErrInvalidDecision = errors.New("decisão de cookies inválida")
)

var kinds = []Kind{KindTerms, KindPrivacy, KindCookies}

func Kinds() []Kind { return append([]Kind(nil), kinds...) }

func ParseKind(value string) (Kind, error) {
	for _, k := range kinds {
		if string(k) == strings.TrimSpace(strings.ToLower(value)) {
			return k, nil
		}
	}
	return "", ErrUnknownKind
}

func (k Kind) Label() string {
	switch k {
	case KindTerms:
		return "Termos de Uso"
	case KindPrivacy:
		return "Política de Privacidade"
	case KindCookies:
		return "Política de Cookies"
	default:
		return string(k)
	}
}

func (k Kind) Slug() string {
	switch k {
	case KindTerms:
		return "termos"
	case KindPrivacy:
		return "privacidade"
	case KindCookies:
		return "cookies"
	default:
		return string(k)
	}
}

type Document struct {
	ID                uuid.UUID  `json:"id"`
	Kind              Kind       `json:"kind"`
	KindLabel         string     `json:"kind_label"`
	Slug              string     `json:"slug"`
	Version           string     `json:"version"`
	Title             string     `json:"title"`
	Summary           string     `json:"summary"`
	Body              string     `json:"body,omitempty"`
	ContentSHA256     string     `json:"content_sha256"`
	RequiresAccept    bool       `json:"requires_acceptance"`
	EffectiveFrom     time.Time  `json:"effective_from"`
	PublishedAt       time.Time  `json:"published_at"`
	PublishedBy       *string    `json:"published_by"`
	RetiredAt         *time.Time `json:"retired_at"`
	CounselReviewedAt *time.Time `json:"counsel_reviewed_at"`
	CounselReviewedBy *string    `json:"counsel_reviewed_by"`
}

type Acceptance struct {
	ID            uuid.UUID `json:"id"`
	Kind          Kind      `json:"kind"`
	KindLabel     string    `json:"kind_label"`
	Version       string    `json:"version"`
	ContentSHA256 string    `json:"content_sha256"`
	Context       string    `json:"context"`
	AcceptedAt    time.Time `json:"accepted_at"`
	IP            *string   `json:"ip"`
	UserAgent     *string   `json:"user_agent"`
	Current       bool      `json:"current"`
}

type Pending struct {
	Kind          Kind   `json:"kind"`
	KindLabel     string `json:"kind_label"`
	Slug          string `json:"slug"`
	Version       string `json:"version"`
	Title         string `json:"title"`
	Summary       string `json:"summary"`
	ContentSHA256 string `json:"content_sha256"`
	Reason        string `json:"reason"`
}

type CookieConsent struct {
	ID            uuid.UUID  `json:"id"`
	VisitorID     uuid.UUID  `json:"visitor_id"`
	UserID        *uuid.UUID `json:"user_id"`
	PolicyVersion string     `json:"policy_version"`
	Decision      string     `json:"decision"`
	Necessary     bool       `json:"necessary"`
	Preferences   bool       `json:"preferences"`
	RecordedAt    time.Time  `json:"recorded_at"`
	SupersededAt  *time.Time `json:"superseded_at"`
	IP            *string    `json:"ip"`
	UserAgent     *string    `json:"user_agent"`
}

type CookieDef struct {
	Name      string `json:"name"`
	Storage   string `json:"storage"`
	Category  string `json:"category"`
	Purpose   string `json:"purpose"`
	Duration  string `json:"duration"`
	Essential bool   `json:"essential"`
	Why       string `json:"why,omitempty"`
}

type CookieCategory struct {
	Key         string      `json:"key"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Optional    bool        `json:"optional"`
	Effect      string      `json:"effect"`
	Items       []CookieDef `json:"items"`
}

type CookieState struct {
	PolicyVersion string           `json:"policy_version"`
	PolicySHA256  string           `json:"policy_sha256"`
	Categories    []CookieCategory `json:"categories"`
	Consent       *CookieConsent   `json:"consent"`
	NeedsDecision bool             `json:"needs_decision"`
}

func Catalog(refreshTTL time.Duration) []CookieCategory {
	return []CookieCategory{
		{
			Key:      CategoryNecessary,
			Label:    "Estritamente necessários",
			Optional: false,
			Description: "Sem estes itens não há sessão autenticada nem como registrar a sua própria " +
				"decisão sobre cookies. Nenhum deles é usado para perfilamento, medição ou compartilhamento.",
			Effect: "Não podem ser recusados aqui. Bloqueá-los pelo navegador impede a autenticação.",
			Items: []CookieDef{
				{
					Name: RefreshCookieName, Storage: "cookie", Category: CategoryNecessary, Essential: true,
					Purpose: "Mantém a sessão autenticada e renova o acesso sem pedir a senha de novo. " +
						"É HttpOnly, Secure e SameSite=Strict, restrito ao caminho de autenticação.",
					Duration: humanDuration(refreshTTL),
					Why:      "Recusá-lo equivale a não conseguir usar o sistema.",
				},
				{
					Name: VisitorCookieName, Storage: "cookie", Category: CategoryNecessary, Essential: true,
					Purpose: "Identificador aleatório deste navegador, usado apenas para registrar e " +
						"recuperar a sua manifestação sobre cookies. Não carrega dado pessoal.",
					Duration: "12 meses",
					Why:      "Existe para cumprir esta própria política: sem ele não há como registrar a decisão.",
				},
				{
					Name: ConsentCookieName, Storage: "cookie", Category: CategoryNecessary, Essential: true,
					Purpose:  "Guarda a decisão tomada e a versão da política aceita, para não exibir o aviso de novo.",
					Duration: "12 meses",
					Why:      "Sem ele o aviso reapareceria a cada acesso.",
				},
			},
		},
		{
			Key:         CategoryPreferences,
			Label:       "Preferências",
			Optional:    true,
			Description: "Lembram escolhas de apresentação entre visitas. Nada aqui sai do seu navegador.",
			Effect: "Ao recusar, o tema deixa de ser gravado, o sistema passa a seguir a preferência de cor " +
				"do sistema operacional e o valor já gravado é apagado do navegador na hora.",
			Items: []CookieDef{
				{
					Name: ThemeStorageKey, Storage: "local_storage", Category: CategoryPreferences, Essential: false,
					Purpose:  "Lembra o tema escolhido (Hermes Ink ou Hermes Paper).",
					Duration: "Até ser removido pelo usuário",
				},
			},
		},
	}
}

func CatalogNames(refreshTTL time.Duration) []string {
	var names []string
	for _, category := range Catalog(refreshTTL) {
		for _, item := range category.Items {
			names = append(names, item.Name)
		}
	}
	return names
}

func humanDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "sessão"
	case d >= 24*time.Hour:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "1 dia"
		}
		return fmt.Sprintf("%d dias", days)
	case d >= time.Hour:
		hours := int(d.Hours())
		if hours == 1 {
			return "1 hora"
		}
		return fmt.Sprintf("%d horas", hours)
	default:
		return fmt.Sprintf("%d minutos", int(d.Minutes()))
	}
}

func ValidDecision(decision string, preferences bool) error {
	switch decision {
	case DecisionAcceptedAll:
		if !preferences {
			return fmt.Errorf("%w: aceitar tudo exige preferências ativas", ErrInvalidDecision)
		}
	case DecisionRejectedOptional, DecisionWithdrawn:
		if preferences {
			return fmt.Errorf("%w: recusar o opcional exige preferências desativadas", ErrInvalidDecision)
		}
	case DecisionCustom:
	default:
		return ErrInvalidDecision
	}
	return nil
}

//go:embed texts/termos-de-uso.md
var textTerms string

//go:embed texts/politica-de-privacidade.md
var textPrivacy string

//go:embed texts/politica-de-cookies.md
var textCookies string

type seedDoc struct {
	Kind    Kind
	Version string
	Title   string
	Summary string
	Body    string
}

func seeds() []seedDoc {
	return []seedDoc{
		{
			Kind: KindTerms, Version: "2026-12-23", Title: "Termos de Uso do Hermes",
			Summary: "Versão inicial: condições de acesso nominal, o que o sistema garante sobre a origem " +
				"de cada número e o que ele explicitamente não substitui.",
			Body: textTerms,
		},
		{
			Kind: KindPrivacy, Version: "2026-12-23", Title: "Política de Privacidade do Hermes",
			Summary: "Versão inicial: dados tratados, bases legais, os três operadores subcontratados, " +
				"prazos de retenção por competência e os limites honestos do direito de eliminação.",
			Body: textPrivacy,
		},
		{
			Kind: KindCookies, Version: "2026-12-23", Title: "Política de Cookies do Hermes",
			Summary: "Versão inicial: quatro itens no total, três indispensáveis, nenhum de publicidade, " +
				"rastreamento ou medição de audiência.",
			Body: textCookies,
		},
	}
}
