package normalize

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

// contentHashVersion entra na serialização: mudar a composição do hash exige mudar a versão,
// porque chaves antigas deixam de ser reproduzidas.
const contentHashVersion = "hermes.normalize.v1"

// Identifier atribui a identidade idempotente das linhas de um arquivo.
//
// Use um Identifier por arquivo e chame Next uma vez por linha promovível, na ordem das linhas.
// O resultado é determinístico: as mesmas linhas, na mesma ordem, recebem as mesmas identidades.
// Não é seguro para uso concorrente.
type Identifier struct {
	sourceSystem string
	seen         map[string]int
}

// NewIdentifier cria o atribuidor para uma origem lógica (model.Identity.SourceSystem).
func NewIdentifier(sourceSystem string) *Identifier {
	return &Identifier{sourceSystem: sourceSystem, seen: make(map[string]int)}
}

// Next devolve a identidade da linha.
//
// Com ExternalID não vazio, SourceRecordID é "id:<ExternalID>"; ids repetidos no arquivo recebem
// a mesma identidade, e decidir que a segunda linha é duplicata cabe ao pipeline.
//
// Sem ExternalID, SourceRecordID é "h:<ContentHash>#<ordinal>", em que ordinal conta, a partir
// de 1, as linhas sem ExternalID com aquele mesmo ContentHash já vistas no arquivo. Duas linhas
// legitimamente idênticas são preservadas (#1 e #2), e reimportar o mesmo extrato, ou outro de
// período sobreposto, reproduz as mesmas chaves.
func (i *Identifier) Next(n model.Normalized) model.Identity {
	identity := model.Identity{SourceSystem: i.sourceSystem, ContentHash: ContentHash(n)}
	if n.ExternalID != nil && strings.TrimSpace(*n.ExternalID) != "" {
		identity.SourceRecordID = "id:" + strings.TrimSpace(*n.ExternalID)
	} else {
		i.seen[identity.ContentHash]++
		identity.SourceRecordID = "h:" + identity.ContentHash + "#" + strconv.Itoa(i.seen[identity.ContentHash])
	}
	sum := sha256.Sum256([]byte(identity.SourceSystem + "\n" + identity.SourceRecordID))
	identity.IdempotencyKey = hex.EncodeToString(sum[:])
	return identity
}

// ContentHash devolve o SHA-256 hexadecimal da serialização canônica dos campos que definem o
// lançamento, nesta ordem:
//
//	target, occurred_at, direction, amount, currency, description, document_number,
//	counterparty_name, counterparty_tax_id, external_reference, installment_number,
//	installment_total, balance_after
//
// A serialização começa com a linha de versão "hermes.normalize.v1" e traz uma linha por campo:
// "<nome>=<tamanho em bytes>:<valor>" para campo presente e "<nome>=~" para campo nulo. O
// prefixo de tamanho torna a serialização inequívoca qualquer que seja o conteúdo do valor, e
// distingue nulo de texto vazio.
//
// Ficam de fora os campos que mudam ao longo da vida do mesmo lançamento ou que são
// classificação, não identidade: status, settled_at, competence_date, kind, movement_type,
// líquido, taxa, imposto e desconto. ExternalID também fica de fora (quando existe, ele é a identidade).
func ContentHash(n model.Normalized) string {
	var b strings.Builder
	b.WriteString(contentHashVersion)
	b.WriteByte('\n')
	text := func(name, value string) {
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(strconv.Itoa(len(value)))
		b.WriteByte(':')
		b.WriteString(value)
		b.WriteByte('\n')
	}
	optional := func(name string, value *string) {
		if value == nil {
			b.WriteString(name)
			b.WriteString("=~\n")
			return
		}
		text(name, *value)
	}
	number := func(name string, value *int) {
		if value == nil {
			optional(name, nil)
			return
		}
		text(name, strconv.Itoa(*value))
	}
	text("target", string(n.Target))
	text("occurred_at", n.OccurredAt)
	text("direction", n.Direction)
	text("amount", n.Amount)
	text("currency", n.Currency)
	text("description", n.Description)
	optional("document_number", n.DocumentNumber)
	optional("counterparty_name", n.CounterpartyName)
	optional("counterparty_tax_id", n.CounterpartyTaxID)
	optional("external_reference", n.ExternalReference)
	number("installment_number", n.InstallmentNumber)
	number("installment_total", n.InstallmentTotal)
	optional("balance_after", n.BalanceAfter)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
