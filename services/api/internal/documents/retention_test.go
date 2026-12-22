package documents

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

func day(value string) *time.Time {
	at, err := time.Parse(time.DateOnly, value)
	if err != nil {
		panic(err)
	}
	return &at
}

// Os prazos: fiscal conta do primeiro dia do exercício seguinte; contratual, do fim da vigência.
// Prazo que não dá para calcular é desconhecido, e desconhecido nunca é vencido.
func TestRetentionPolicy(t *testing.T) {
	policy := RetentionPolicy{FiscalYears: 5, ContractYears: 10}
	cases := []struct {
		name    string
		in      retentionInput
		today   string
		until   string
		expired bool
	}{
		{"fiscal: último dia de guarda", retentionInput{basis: retentionFiscal, anchor: day("2020-06-15")}, "2025-12-31", "2025-12-31", false},
		{"fiscal: dia seguinte ao último", retentionInput{basis: retentionFiscal, anchor: day("2020-06-15")}, "2026-01-01", "2025-12-31", true},
		{"fiscal: operação em 31/12 conta do exercício seguinte", retentionInput{basis: retentionFiscal, anchor: day("2020-12-31")}, "2025-12-31", "2025-12-31", false},
		{"fiscal: operação em 01/01 ganha um exercício", retentionInput{basis: retentionFiscal, anchor: day("2021-01-01")}, "2026-06-01", "2026-12-31", false},
		{"fiscal: sem data de competência", retentionInput{basis: retentionFiscal}, "2099-01-01", "", false},
		{"contratual: sem contrato", retentionInput{basis: retentionContractual}, "2099-01-01", "", false},
		{"contratual: contrato em vigor", retentionInput{basis: retentionContractual, contractCount: 1, contractOpen: true, contractEnd: day("2010-01-01")}, "2099-01-01", "", false},
		{"contratual: último dia", retentionInput{basis: retentionContractual, contractCount: 1, contractEnd: day("2015-03-10")}, "2025-03-10", "2025-03-10", false},
		{"contratual: dia seguinte", retentionInput{basis: retentionContractual, contractCount: 1, contractEnd: day("2015-03-10")}, "2025-03-11", "2025-03-10", true},
	}
	for _, c := range cases {
		got := policy.evaluate(c.in, *day(c.today))
		until := ""
		if got.Until != nil {
			until = *got.Until
		}
		if until != c.until || got.Expired != c.expired || got.Explanation == "" || got.LegalBasis == "" {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if got := (RetentionPolicy{}).withDefaults(); got.FiscalYears != 5 || got.ContractYears != 10 || got.PurgeEnabled {
		t.Errorf("padrões: %+v", got)
	}
}

// contract insere, pela conexão administrativa, um contrato que aponta para o documento.
func (e *env) contract(fx dbtest.Fixture, documentID uuid.UUID, status, from string, to *string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	var terminatedAt, reason *string
	if status == "terminated" {
		terminatedAt = to
		text := "Encerrado para o teste"
		reason = &text
	}
	err := e.admin.QueryRow(ctxT(e.t),
		`INSERT INTO contracts (client_id, company_id, title, counterparty_name, counterparty_key, counterparty_kind,
		                        document_id, effective_from, effective_to, status, terminated_at, termination_reason)
		 VALUES ($1, $2, 'Contrato de teste', 'Adquirente Teste', 'adquirenteteste', 'acquirer', $3, $4::date,
		         $5::date, $6, $7::date, $8) RETURNING id`,
		fx.ClientID, fx.CompanyID, documentID, from, to, status, terminatedAt, reason).Scan(&id)
	if err != nil {
		e.t.Fatalf("contrato de teste: %v", err)
	}
	return id
}

// Expurgo de retenção: só o vencido, nunca o que tem vínculo ativo, nunca o de prazo desconhecido;
// apaga o original e o texto, mantém metadados, extrações e trilha.
func TestPurgeExpiredRespectsRetentionAndActiveLinks(t *testing.T) {
	e := newEnv(t, nil)
	ctx := ctxT(t)
	old := func(m *Metadata) { m.ReferenceDate = day("2015-05-10") }
	recent := func(m *Metadata) { m.ReferenceDate = day(time.Now().Format(time.DateOnly)) }
	ended := "2012-01-31"

	expired := e.create(e.fx, "invoice", "nota-antiga.txt", []byte("Nota fiscal antiga: total de R$ 100,00."), old)
	current := e.create(e.fx, "invoice", "nota-recente.txt", []byte("Nota fiscal recente: total de R$ 200,00."), recent)
	undated := e.create(e.fx, "invoice", "nota-sem-data.txt", []byte("Nota sem data de competência: R$ 300,00."))
	// Fiscal vencido, mas é a origem de um contrato ativo: vínculo ativo impede o expurgo.
	linked := e.create(e.fx, "fee_table", "tabela-antiga.txt", []byte("Tabela de taxas antiga: 2,49%."), old)
	e.contract(e.fx, linked.ID, "active", "2015-01-01", nil)
	// Contratual: contrato encerrado há mais de dez anos → vencido; contrato em vigor → sem prazo.
	oldContract := e.create(e.fx, "contract", "contrato-encerrado.txt", []byte("Contrato encerrado: taxa de 3%."))
	e.contract(e.fx, oldContract.ID, "terminated", "2010-01-01", &ended)
	liveContract := e.create(e.fx, "contract", "contrato-vigente.txt", []byte("Contrato vigente: taxa de 4%."))
	e.contract(e.fx, liveContract.ID, "active", "2010-01-01", nil)
	// Fiscal vencido, mas é o documento de origem do perfil tributário em vigor da empresa.
	taxSource := e.create(e.fx, "tax_doc", "opcao-regime.txt", []byte("Termo de opção antigo pelo regime."), old)
	if _, err := e.admin.Exec(ctx,
		`INSERT INTO tax_profiles (client_id, company_id, version, regime, effective_from, declared_by_name, reason,
		                           source_document_id)
		 VALUES ($1, $2, 1, 'lucro_presumido', '2015-01-01', 'Contador de teste', 'Massa de teste', $3)`,
		e.fx.ClientID, e.fx.CompanyID, taxSource.ID); err != nil {
		t.Fatal(err)
	}
	if failures := e.drain(); len(failures) != 0 {
		t.Fatal(failures)
	}
	// Mesmo conteúdo do documento vencido guardado também como original de uma ingestão: o objeto é
	// compartilhado e não pode ser apagado enquanto a ingestão apontar para ele.
	sharedKey := e.storedKey(oldContract.ID, 1)
	if _, err := e.admin.Exec(ctx,
		`INSERT INTO ingestions (client_id, company_id, target, file_name, file_size, storage_key, checksum_sha256)
		 VALUES ($1, $2, 'transactions', 'contrato-encerrado.txt', 10, $3, $4)`,
		e.fx.ClientID, e.fx.CompanyID, sharedKey, oldContract.Current.ChecksumSHA256); err != nil {
		t.Fatal(err)
	}

	// A leitura já explica a retenção de cada um.
	if r := e.get(e.fx, expired.ID).Retention; !r.Expired || r.ActiveLink || r.Until == nil || *r.Until != "2020-12-31" || r.LegalBasis != "CTN-173" {
		t.Fatalf("retenção do vencido: %+v", r)
	}
	if r := e.get(e.fx, undated.ID).Retention; r.Until != nil || r.Expired {
		t.Fatalf("sem data o prazo é desconhecido: %+v", r)
	}
	if r := e.get(e.fx, linked.ID).Retention; !r.Expired || !r.ActiveLink {
		t.Fatalf("vencido com vínculo ativo: %+v", r)
	}
	if r := e.get(e.fx, oldContract.ID).Retention; !r.Expired || r.Until == nil || *r.Until != "2022-01-31" || r.LegalBasis != "CC-205" {
		t.Fatalf("contratual vencido: %+v", r)
	}
	if r := e.get(e.fx, liveContract.ID).Retention; r.Until != nil || r.Expired || !r.ActiveLink {
		t.Fatalf("contrato em vigor: %+v", r)
	}
	listed, _, err := e.svc.List(ctx, e.fx.Scope(), ListFilter{Retention: "expired"})
	if err != nil || len(listed) != 4 {
		t.Fatalf("filtro de retenção vencida deveria trazer 4 documentos: %d %v", len(listed), err)
	}
	if r := e.get(e.fx, taxSource.ID).Retention; !r.Expired || !r.ActiveLink {
		t.Fatalf("origem de perfil tributário em vigor: %+v", r)
	}

	// Com a flag desligada nada é expurgado.
	disabled := NewService(NewRepository(e.app, RetentionPolicy{FiscalYears: 5, ContractYears: 10}), e.store,
		jobs.NewQueue(e.app, nil, nil), nil)
	if n, err := disabled.purgeExpired(ctx, e.clients); err != nil || n != 0 {
		t.Fatalf("expurgo desligado: %d %v", n, err)
	}
	if e.get(e.fx, expired.ID).PurgedAt != nil {
		t.Fatal("expurgo desligado não pode expurgar")
	}

	expiredKey := e.storedKey(expired.ID, 1)
	// Restrito aos clientes desta fixture: o banco é compartilhado e o teste não toca em mais nada.
	if n, err := e.svc.purgeExpired(ctx, e.clients); err != nil || n != 2 {
		t.Fatalf("expurgo: %d documento(s), erro %v", n, err)
	}

	// Expurgados: o fiscal vencido e o contratual vencido. Os demais ficam intactos.
	for name, id := range map[string]uuid.UUID{"fiscal vencido": expired.ID, "contratual vencido": oldContract.ID} {
		doc := e.get(e.fx, id)
		if doc.PurgedAt == nil || doc.PurgeReason == nil || doc.Current.ContentPurgedAt == nil || doc.Current.TextStatus != TextPurged {
			t.Errorf("%s deveria estar expurgado: %+v", name, doc)
		}
		if _, err := e.svc.Open(ctx, e.fx.Scope(), audit(e.fx), id, 0); !errors.Is(err, ErrPurged) {
			t.Errorf("%s: download depois do expurgo: %v", name, err)
		}
		pages, err := e.svc.Pages(ctx, e.fx.Scope(), id, 0)
		if err != nil || len(pages.Pages) != 1 || pages.Pages[0].Text != nil {
			t.Errorf("%s: o texto extraído deveria ter sido apagado: %+v %v", name, pages, err)
		}
		// Metadados, checksum e extrações permanecem como registro do que existiu.
		if doc.Current.ChecksumSHA256 == "" || len(e.extractions(e.fx, id)) == 0 {
			t.Errorf("%s: metadados e extrações deveriam permanecer", name)
		}
	}
	if _, err := e.store.Stat(ctx, expiredKey); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("o original vencido deveria ter saído do armazenamento: %v", err)
	}
	if _, err := e.store.Stat(ctx, sharedKey); err != nil {
		t.Errorf("objeto compartilhado com uma ingestão não pode ser apagado: %v", err)
	}
	for name, id := range map[string]uuid.UUID{"recente": current.ID, "sem data": undated.ID,
		"vínculo ativo": linked.ID, "contrato em vigor": liveContract.ID, "origem de perfil tributário": taxSource.ID} {
		doc := e.get(e.fx, id)
		if doc.PurgedAt != nil || doc.Current.ContentPurgedAt != nil {
			t.Errorf("%s não podia ser expurgado", name)
		}
		if err := e.store.Verify(ctx, e.storedKey(id, 1)); err != nil {
			t.Errorf("%s: original deveria estar intacto: %v", name, err)
		}
	}
	if got := e.logCount(e.fx.ClientID, "documents.purged"); got != 2 {
		t.Errorf("o expurgo deveria ter dois registros na trilha, tem %d", got)
	}

	// Repetir não expurga de novo, e documento expurgado não recebe versão nova.
	if n, err := e.svc.purgeExpired(ctx, e.clients); err != nil || n != 0 {
		t.Fatalf("expurgo repetido: %d documento(s), erro %v", n, err)
	}
	if got := e.logCount(e.fx.ClientID, "documents.purged"); got != 2 {
		t.Errorf("expurgo repetido: %d registros", got)
	}
	if _, err := e.svc.AddVersion(ctx, e.fx.Scope(), audit(e.fx), expired.ID, nil, upload("nova.txt", []byte("nova versão"))); !errors.Is(err, ErrPurged) {
		t.Errorf("nova versão em documento expurgado: %v", err)
	}
}
