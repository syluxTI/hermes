package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Output é a saída estruturada de uma análise. Os cinco blocos de BR-102 — origem, evidências,
// critérios, confiança e limitações — são obrigatórios: resposta sem eles é rejeitada, não exibida.
type Output struct {
	Summary     string            `json:"summary"`
	Origin      Origin            `json:"origin"`
	Evidence    []Evidence        `json:"evidence"`
	Criteria    []string          `json:"criteria"`
	Confidence  Confidence        `json:"confidence"`
	Limitations []string          `json:"limitations"`
	Items       []json.RawMessage `json:"items"`
}

// Origin diz de onde a proposta veio. Description e Sources são do modelo; o restante é preenchido
// pelo sistema com o que de fato foi usado (o modelo não declara a própria identidade).
type Origin struct {
	Description    string   `json:"description"`
	Sources        []string `json:"sources"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model,omitempty"`
	PromptVersion  string   `json:"prompt_version,omitempty"`
	DataCategories []string `json:"data_categories,omitempty"`
}

// Evidence aponta um registro do contexto enviado (ref) e, quando houver, o trecho que sustenta a proposta.
type Evidence struct {
	Ref     string `json:"ref"`
	Excerpt string `json:"excerpt"`
	Note    string `json:"note"`
}

type Confidence struct {
	Level     string `json:"level"`
	Rationale string `json:"rationale"`
}

// Discarded registra um elemento da resposta que não passou na conferência e não entrou na proposta.
type Discarded struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// StoredOutput é o que fica gravado na proposta: os blocos validados, os itens normalizados e o
// que foi descartado na conferência.
type StoredOutput struct {
	Summary     string      `json:"summary"`
	Origin      Origin      `json:"origin"`
	Evidence    []Evidence  `json:"evidence"`
	Criteria    []string    `json:"criteria"`
	Confidence  Confidence  `json:"confidence"`
	Limitations []string    `json:"limitations"`
	Items       []any       `json:"items"`
	Discarded   []Discarded `json:"discarded"`
}

var confidenceLevels = []string{"low", "medium", "high"}

const (
	maxSummaryRunes = 4000
	maxTextRunes    = 2000
	maxListEntries  = 50
)

// outputError é a recusa de uma resposta do provedor; Code vai para failure_code da análise.
type outputError struct {
	Code   string
	Detail string
}

func (e *outputError) Error() string { return e.Detail }

func rejectOutput(detail string, args ...any) error {
	return &outputError{Code: "invalid_output", Detail: fmt.Sprintf(detail, args...)}
}

func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func strEnum(values []string, description string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": description}
}

func nullableStr(description string) map[string]any {
	return map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}},
		"description": description}
}

func arrayOf(items map[string]any, description string) map[string]any {
	return map[string]any{"type": "array", "items": items, "description": description}
}

// object monta um objeto com todas as propriedades obrigatórias e sem propriedades adicionais, como
// a saída estruturada do provedor exige. keys fixa a ordem em que o modelo escreve os campos.
func object(keys []string, properties map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": properties, "required": keys, "additionalProperties": false}
}

// outputSchema devolve o esquema JSON da resposta de uma finalidade.
func outputSchema(itemSchema map[string]any) json.RawMessage {
	schema := object(
		[]string{"summary", "origin", "evidence", "criteria", "confidence", "limitations", "items"},
		map[string]any{
			"summary": str("Resumo objetivo da proposta, em português."),
			"origin": object([]string{"description", "sources"}, map[string]any{
				"description": str("De quais dados fornecidos a proposta foi derivada."),
				"sources":     arrayOf(str("Valor de ref de um registro fornecido."), "Registros fornecidos que serviram de base."),
			}),
			"evidence": arrayOf(object([]string{"ref", "excerpt", "note"}, map[string]any{
				"ref":     str("Valor de ref do registro fornecido que sustenta a proposta."),
				"excerpt": str("Trecho literal do registro, ou texto vazio."),
				"note":    str("O que esta evidência mostra."),
			}), "Evidências: ao menos uma."),
			"criteria": arrayOf(str("Critério usado."), "Critérios aplicados para chegar à proposta: ao menos um."),
			"confidence": object([]string{"level", "rationale"}, map[string]any{
				"level":     strEnum(confidenceLevels, "Grau de confiança."),
				"rationale": str("Por que este grau de confiança."),
			}),
			"limitations": arrayOf(str("Limitação."), "O que a proposta não cobre ou não pôde verificar: ao menos uma."),
			"items":       arrayOf(itemSchema, "Itens da proposta."),
		})
	raw, err := json.Marshal(schema)
	if err != nil {
		panic(err) // o esquema é montado só com tipos serializáveis
	}
	return raw
}

// decodeStrict decodifica JSON recusando campo desconhecido e qualquer conteúdo depois do valor.
func decodeStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("conteúdo depois do objeto JSON")
	}
	return nil
}

func clean(text string) string { return strings.TrimSpace(text) }

func tooLong(text string, limit int) bool { return utf8.RuneCountInString(text) > limit }

// parseOutput valida a resposta do modelo contra a estrutura obrigatória (BR-102). refs é o conjunto
// de registros que foram de fato enviados: evidência que aponta para fora dele é descartada, e uma
// proposta sem nenhuma evidência conferida é rejeitada.
func parseOutput(text string, refs map[string]bool) (*Output, []Discarded, error) {
	var out Output
	if err := decodeStrict([]byte(text), &out); err != nil {
		return nil, nil, rejectOutput("a resposta não é o JSON esperado: %v", err)
	}
	out.Summary = clean(out.Summary)
	if out.Summary == "" || tooLong(out.Summary, maxSummaryRunes) {
		return nil, nil, rejectOutput("resumo ausente ou longo demais")
	}
	out.Origin.Description = clean(out.Origin.Description)
	if out.Origin.Description == "" || tooLong(out.Origin.Description, maxTextRunes) {
		return nil, nil, rejectOutput("bloco de origem ausente")
	}
	// Só o sistema declara provedor, modelo, prompt e categorias: o que o modelo escrever ali é recusado
	// pela decodificação estrita do esquema (esses campos não fazem parte dele) ou sobrescrito adiante.
	out.Origin.Provider, out.Origin.Model, out.Origin.PromptVersion, out.Origin.DataCategories = "", "", "", nil

	var discarded []Discarded
	sources := make([]string, 0, len(out.Origin.Sources))
	seen := map[string]bool{}
	for _, ref := range out.Origin.Sources {
		ref = clean(ref)
		if !refs[ref] {
			discarded = append(discarded, Discarded{Kind: "origin_source", Reason: "unknown_ref", Detail: truncate(ref, 120)})
			continue
		}
		if !seen[ref] {
			seen[ref] = true
			sources = append(sources, ref)
		}
	}
	if len(sources) == 0 {
		return nil, nil, rejectOutput("a origem não aponta nenhum registro fornecido")
	}
	out.Origin.Sources = sources

	if len(out.Evidence) > maxListEntries {
		return nil, nil, rejectOutput("evidências demais")
	}
	evidence := make([]Evidence, 0, len(out.Evidence))
	for _, e := range out.Evidence {
		e.Ref, e.Excerpt, e.Note = clean(e.Ref), clean(e.Excerpt), clean(e.Note)
		if !refs[e.Ref] {
			discarded = append(discarded, Discarded{Kind: "evidence", Reason: "unknown_ref", Detail: truncate(e.Ref, 120)})
			continue
		}
		if tooLong(e.Excerpt, maxTextRunes) || tooLong(e.Note, maxTextRunes) {
			discarded = append(discarded, Discarded{Kind: "evidence", Reason: "too_long", Detail: e.Ref})
			continue
		}
		evidence = append(evidence, e)
	}
	if len(evidence) == 0 {
		return nil, nil, rejectOutput("nenhuma evidência aponta um registro fornecido")
	}
	out.Evidence = evidence

	var err error
	if out.Criteria, err = cleanList(out.Criteria, "critérios"); err != nil {
		return nil, nil, err
	}
	if out.Limitations, err = cleanList(out.Limitations, "limitações"); err != nil {
		return nil, nil, err
	}
	out.Confidence.Rationale = clean(out.Confidence.Rationale)
	if !containsString(confidenceLevels, out.Confidence.Level) || out.Confidence.Rationale == "" ||
		tooLong(out.Confidence.Rationale, maxTextRunes) {
		return nil, nil, rejectOutput("bloco de confiança ausente ou inválido")
	}
	if out.Items == nil {
		return nil, nil, rejectOutput("lista de itens ausente")
	}
	if len(out.Items) > maxListEntries {
		return nil, nil, rejectOutput("itens demais")
	}
	return &out, discarded, nil
}

func cleanList(values []string, name string) ([]string, error) {
	if len(values) > maxListEntries {
		return nil, rejectOutput("%s demais", name)
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = clean(value)
		if value == "" {
			continue
		}
		if tooLong(value, maxTextRunes) {
			return nil, rejectOutput("%s: texto longo demais", name)
		}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil, rejectOutput("bloco de %s ausente", name)
	}
	return out, nil
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
