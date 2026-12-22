// Package ai é a camada auxiliar de inteligência artificial (Fase 9, BR-100 a BR-106).
//
// A IA não calcula, não concilia e não aplica cláusula: ela lê um contexto mínimo, sob um papel de
// banco sem escrita em tabela financeira, e devolve propostas revisáveis. Nenhuma ação do sistema
// deriva de texto livre do modelo; a saída é dado, validado contra um esquema fixo.
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// ProviderRequest é o que o serviço pede ao provedor: instruções do sistema (versionadas em código),
// conteúdo do usuário (dado de cliente delimitado) e o esquema JSON obrigatório da resposta.
// Não há ferramentas: o modelo não recebe nenhum meio de agir (BR-104).
type ProviderRequest struct {
	Model     string
	MaxTokens int
	System    string
	User      string
	Schema    json.RawMessage
}

// ProviderResponse é a resposta de uma chamada bem-sucedida.
type ProviderResponse struct {
	MessageID    string
	RequestID    string
	Model        string
	StopReason   string
	Text         string
	InputTokens  int64
	OutputTokens int64
	// SentBody é o corpo efetivamente enviado (sem credencial); Raw é a resposta bruta recebida.
	SentBody json.RawMessage
	Raw      json.RawMessage
	// Calls conta as requisições HTTP feitas, incluídas as repetições.
	Calls int
}

// Provider é o provedor de IA. A implementação real é o cliente da Messages API da Anthropic;
// os testes usam o mesmo cliente contra um servidor HTTP local que emula o contrato.
type Provider interface {
	Name() string
	Complete(ctx context.Context, req ProviderRequest) (*ProviderResponse, error)
}

// ProviderError é a falha de uma chamada. Transient indica que repetir mais tarde pode resolver.
type ProviderError struct {
	Status    int
	Type      string
	Code      string
	Message   string
	RequestID string
	Transient bool
	SentBody  json.RawMessage
	Calls     int

	retryAfter time.Duration
}

func (e *ProviderError) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("provedor de IA inacessível: %s", e.Message)
	}
	return fmt.Sprintf("provedor de IA respondeu %d (%s): %s", e.Status, e.Type, e.Message)
}
