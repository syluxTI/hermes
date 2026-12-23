package normalize

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
)

func ptr[T any](v T) *T { return &v }

func movement(day, description, amount string) model.Normalized {
	return model.Normalized{
		Target:         model.TargetBankStatement,
		OccurredAt:     "2026-12-" + day + "T03:00:00Z",
		CompetenceDate: "2026-12-" + day,
		Direction:      DirectionOutflow,
		Amount:         amount,
		Currency:       "BRL",
		Description:    description,
	}
}

func TestIdentifierDeterministico(t *testing.T) {
	rows := []model.Normalized{
		movement("10", "TARIFA", "10.000000"),
		movement("10", "PIX", "50.000000"),
		movement("10", "TARIFA", "10.000000"),
		movement("11", "TARIFA", "10.000000"),
		movement("10", "TARIFA", "10.000000"),
	}
	run := func() []model.Identity {
		identifier := NewIdentifier("file:conta-1")
		out := make([]model.Identity, len(rows))
		for i, row := range rows {
			out[i] = identifier.Next(row)
		}
		return out
	}
	first, second := run(), run()
	hexKey := regexp.MustCompile(`^[0-9a-f]{64}$`)
	seen := map[string]bool{}
	for i := range first {
		if first[i] != second[i] {
			t.Errorf("linha %d: identidades diferentes entre execuções: %+v e %+v", i, first[i], second[i])
		}
		if !hexKey.MatchString(first[i].IdempotencyKey) || !hexKey.MatchString(first[i].ContentHash) {
			t.Errorf("linha %d: chaves não são SHA-256 hexadecimal: %+v", i, first[i])
		}
		sum := sha256.Sum256([]byte(first[i].SourceSystem + "\n" + first[i].SourceRecordID))
		if first[i].IdempotencyKey != hex.EncodeToString(sum[:]) {
			t.Errorf("linha %d: a chave de idempotência não é SHA-256(SourceSystem + \\n + SourceRecordID)", i)
		}
		if first[i].SourceSystem != "file:conta-1" {
			t.Errorf("linha %d: SourceSystem %q", i, first[i].SourceSystem)
		}
		if seen[first[i].IdempotencyKey] {
			t.Errorf("linha %d: chave repetida para linhas que devem ser preservadas", i)
		}
		seen[first[i].IdempotencyKey] = true
	}

	// Linhas idênticas recebem o mesmo hash e ordinais 1, 2, 3, na ordem do arquivo.
	hash := first[0].ContentHash
	for i, ordinal := range map[int]string{0: "#1", 2: "#2", 4: "#3"} {
		if first[i].ContentHash != hash || first[i].SourceRecordID != "h:"+hash+ordinal {
			t.Errorf("linha %d: SourceRecordID %q, esperado h:<hash>%s", i, first[i].SourceRecordID, ordinal)
		}
	}
	if first[1].ContentHash == hash || first[3].ContentHash == hash {
		t.Errorf("linhas diferentes com o mesmo hash")
	}
	if !strings.HasSuffix(first[1].SourceRecordID, "#1") || !strings.HasSuffix(first[3].SourceRecordID, "#1") {
		t.Errorf("o ordinal é por hash, não por arquivo: %q %q", first[1].SourceRecordID, first[3].SourceRecordID)
	}
}

// Dois extratos de períodos sobrepostos reproduzem as mesmas chaves para os dias em comum.
func TestIdentifierPeriodoSobreposto(t *testing.T) {
	day10 := []model.Normalized{movement("10", "TARIFA", "10.000000"), movement("10", "PIX", "50.000000"), movement("10", "TARIFA", "10.000000")}
	day11 := []model.Normalized{movement("11", "TARIFA", "10.000000"), movement("11", "TARIFA", "10.000000")}
	day09 := []model.Normalized{movement("09", "TARIFA", "10.000000")}
	day12 := []model.Normalized{movement("12", "TARIFA", "10.000000"), movement("12", "PIX", "50.000000")}

	keys := func(days ...[]model.Normalized) map[string]int {
		identifier := NewIdentifier("file:conta-1")
		out := map[string]int{}
		for _, day := range days {
			for _, row := range day {
				out[row.CompetenceDate+"|"+identifier.Next(row).IdempotencyKey]++
			}
		}
		return out
	}
	fileA := keys(day09, day10, day11)
	fileB := keys(day10, day11, day12)
	shared := 0
	for key := range fileA {
		if strings.HasPrefix(key, "2026-12-10|") || strings.HasPrefix(key, "2026-12-11|") {
			shared++
			if fileB[key] != 1 {
				t.Errorf("a chave %s do primeiro arquivo não foi reproduzida pelo segundo", key)
			}
		} else if fileB[key] != 0 {
			t.Errorf("a chave %s não deveria existir no segundo arquivo", key)
		}
	}
	if shared != 5 || len(fileA) != 6 || len(fileB) != 7 {
		t.Errorf("chaves: %d compartilhadas, %d e %d por arquivo", shared, len(fileA), len(fileB))
	}

	// Outra conta (outra origem lógica) nunca colide.
	other := NewIdentifier("file:conta-2").Next(day10[0])
	same := NewIdentifier("file:conta-1").Next(day10[0])
	if other.IdempotencyKey == same.IdempotencyKey || other.ContentHash != same.ContentHash {
		t.Errorf("origens diferentes: %+v e %+v", other, same)
	}
}

func TestIdentifierIdExterno(t *testing.T) {
	identifier := NewIdentifier("file:conta-1")
	withID := movement("10", "PIX", "50.000000")
	withID.ExternalID = ptr("FIT-1")
	first := identifier.Next(withID)
	if first.SourceRecordID != "id:FIT-1" {
		t.Errorf("SourceRecordID %q", first.SourceRecordID)
	}

	// O mesmo id externo recebe a mesma identidade, ainda que o conteúdo mude: decidir que é
	// duplicata cabe ao pipeline.
	changed := movement("11", "PIX ALTERADO", "51.000000")
	changed.ExternalID = ptr(" FIT-1 ")
	second := identifier.Next(changed)
	if second.SourceRecordID != first.SourceRecordID || second.IdempotencyKey != first.IdempotencyKey {
		t.Errorf("id externo repetido: %+v e %+v", first, second)
	}
	if second.ContentHash == first.ContentHash {
		t.Errorf("o hash de conteúdo deveria refletir a mudança de conteúdo")
	}

	// Linha com id externo não consome ordinal das linhas sem id.
	plain := movement("10", "PIX", "50.000000")
	if got := identifier.Next(plain).SourceRecordID; !strings.HasSuffix(got, "#1") {
		t.Errorf("ordinal da primeira linha sem id: %q", got)
	}

	// Id externo vazio não é identidade.
	blank := movement("10", "PIX", "50.000000")
	blank.ExternalID = ptr("  ")
	if got := identifier.Next(blank).SourceRecordID; !strings.HasPrefix(got, "h:") || !strings.HasSuffix(got, "#2") {
		t.Errorf("id externo vazio: %q", got)
	}

	// O id externo não entra no hash de conteúdo.
	if ContentHash(withID) != ContentHash(plain) {
		t.Errorf("o id externo não deveria alterar o hash de conteúdo")
	}
}

func TestContentHashSensivelACadaCampo(t *testing.T) {
	base := model.Normalized{
		Target: model.TargetTransactions, OccurredAt: "2026-12-10T03:00:00Z", CompetenceDate: "2026-12-10",
		Direction: DirectionInflow, Amount: "100.000000", Currency: "BRL", Description: "VENDA",
		DocumentNumber: ptr("D1"), CounterpartyName: ptr("MARIA"), CounterpartyTaxID: ptr("52998224725"),
		ExternalReference: ptr("PED-1"), InstallmentNumber: ptr(1), InstallmentTotal: ptr(3), BalanceAfter: ptr("500.000000"),
		Kind: "sale", Status: "pending",
	}
	reference := ContentHash(base)

	changes := map[string]func(n *model.Normalized){
		"target":              func(n *model.Normalized) { n.Target = model.TargetBankStatement },
		"occurred_at":         func(n *model.Normalized) { n.OccurredAt = "2026-12-10T03:00:01Z" },
		"direction":           func(n *model.Normalized) { n.Direction = DirectionOutflow },
		"amount":              func(n *model.Normalized) { n.Amount = "100.000001" },
		"currency":            func(n *model.Normalized) { n.Currency = "USD" },
		"description":         func(n *model.Normalized) { n.Description = "VENDA " },
		"document_number":     func(n *model.Normalized) { n.DocumentNumber = ptr("D2") },
		"document_number nil": func(n *model.Normalized) { n.DocumentNumber = nil },
		"counterparty_name":   func(n *model.Normalized) { n.CounterpartyName = ptr("MARIO") },
		"counterparty_tax_id": func(n *model.Normalized) { n.CounterpartyTaxID = nil },
		"external_reference":  func(n *model.Normalized) { n.ExternalReference = ptr("PED-2") },
		"installment_number":  func(n *model.Normalized) { n.InstallmentNumber = ptr(2) },
		"installment_total":   func(n *model.Normalized) { n.InstallmentTotal = nil },
		"balance_after":       func(n *model.Normalized) { n.BalanceAfter = ptr("500.000001") },
		"balance_after vazio": func(n *model.Normalized) { n.BalanceAfter = ptr("") },
	}
	seen := map[string]string{reference: "base"}
	for name, change := range changes {
		modified := base
		change(&modified)
		hash := ContentHash(modified)
		if other, ok := seen[hash]; ok {
			t.Errorf("mudar %q produz o mesmo hash de %q", name, other)
		}
		seen[hash] = name
	}

	// Campos que evoluem com o tempo ou são classificação não mudam a identidade.
	stable := map[string]func(n *model.Normalized){
		"status":          func(n *model.Normalized) { n.Status = "settled" },
		"settled_at":      func(n *model.Normalized) { n.SettledAt = ptr("2026-12-12T03:00:00Z") },
		"kind":            func(n *model.Normalized) { n.Kind = "charge" },
		"competence_date": func(n *model.Normalized) { n.CompetenceDate = "2026-11-30" },
		"net_amount":      func(n *model.Normalized) { n.NetAmount = ptr("97.000000") },
		"fee_amount":      func(n *model.Normalized) { n.FeeAmount = ptr("3.000000") },
		"movement_type":   func(n *model.Normalized) { n.MovementType = "PIX" },
		"external_id":     func(n *model.Normalized) { n.ExternalID = ptr("X") },
	}
	for name, change := range stable {
		modified := base
		change(&modified)
		if ContentHash(modified) != reference {
			t.Errorf("mudar %q não deveria alterar o hash de conteúdo", name)
		}
	}

	// A serialização é inequívoca: deslocar texto entre campos vizinhos muda o hash.
	a := base
	a.Description, a.DocumentNumber = "AB", ptr("C")
	b := base
	b.Description, b.DocumentNumber = "A", ptr("BC")
	c := base
	c.Description, c.DocumentNumber = "A\ndocument_number=1:B", ptr("C")
	if ContentHash(a) == ContentHash(b) || ContentHash(a) == ContentHash(c) || ContentHash(b) == ContentHash(c) {
		t.Errorf("a serialização canônica permite colisão entre campos vizinhos")
	}
}

// A composição do hash é contrato: se este valor mudar, chaves já gravadas deixam de ser
// reproduzidas e reimportações passam a duplicar. Mudar exige nova versão e migração.
func TestContentHashComposicaoFixa(t *testing.T) {
	n := model.Normalized{
		Target: model.TargetBankStatement, OccurredAt: "2026-12-10T03:00:00Z", Direction: DirectionOutflow,
		Amount: "10.000000", Currency: "BRL", Description: "TARIFA", DocumentNumber: ptr("123"),
	}
	canonical := "hermes.normalize.v1\n" +
		"target=14:bank_statement\n" +
		"occurred_at=20:2026-12-10T03:00:00Z\n" +
		"direction=7:outflow\n" +
		"amount=9:10.000000\n" +
		"currency=3:BRL\n" +
		"description=6:TARIFA\n" +
		"document_number=3:123\n" +
		"counterparty_name=~\n" +
		"counterparty_tax_id=~\n" +
		"external_reference=~\n" +
		"installment_number=~\n" +
		"installment_total=~\n" +
		"balance_after=~\n"
	sum := sha256.Sum256([]byte(canonical))
	if got := ContentHash(n); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("a serialização canônica mudou: %s", got)
	}
}
