package ingestion

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/tenancy"
)

func testCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	return cipher
}

func cnpjDigit(base string) byte {
	sum, weight := 0, 2
	for i := len(base) - 1; i >= 0; i-- {
		sum += int(base[i]-'0') * weight
		weight++
		if weight > 9 {
			weight = 2
		}
	}
	if rest := sum % 11; rest >= 2 {
		return byte('0' + 11 - rest)
	}
	return '0'
}

func validCNPJ(t *testing.T) string {
	t.Helper()
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("%012d", n)
	id := base + string(cnpjDigit(base))
	id += string(cnpjDigit(id))
	if !tenancy.ValidCNPJ(id) {
		t.Fatalf("gerador de CNPJ produziu documento inválido: %s", id)
	}
	return id
}

func csvFile(lines ...string) []byte {
	return []byte(strings.Join(lines, "\n") + "\n")
}

func (e *env) company(fx dbtest.Fixture, name string) (uuid.UUID, string) {
	e.t.Helper()
	taxID := validCNPJ(e.t)
	var id uuid.UUID
	err := e.admin.QueryRow(ctxT(e.t),
		`INSERT INTO companies (client_id, legal_name, tax_id) VALUES ($1, $2, $3) RETURNING id`,
		fx.ClientID, name, taxID).Scan(&id)
	if err != nil {
		e.t.Fatalf("criação de empresa de apoio: %v", err)
	}
	return id, taxID
}

func (e *env) runCadastro(fx dbtest.Fixture, scope db.Scope, target model.Target, name string, data []byte,
	m model.Mapping) (*Ingestion, *CommitResult, error) {
	e.t.Helper()
	in := UploadInput{CompanyID: fx.CompanyID, Target: target, Files: []UploadFile{memFile(name, data)}}
	results, err := e.svc.Upload(ctxT(e.t), scope, audit(fx), in)
	if err != nil {
		return nil, nil, err
	}
	if len(results) != 1 || results[0].Outcome != OutcomeAccepted || results[0].Ingestion == nil {
		reason := ""
		if len(results) == 1 && results[0].Reason != nil {
			reason = *results[0].Reason
		}
		e.t.Fatalf("upload de %s recusado: %s", name, reason)
	}
	item := results[0].Ingestion
	e.mustDrain()
	if _, err := e.svc.SaveMapping(ctxT(e.t), scope, audit(fx), item.ID, m); err != nil {
		return item, nil, err
	}
	if _, err := e.svc.RequestValidation(ctxT(e.t), scope, audit(fx), item.ID); err != nil {
		return item, nil, err
	}
	e.mustDrain()
	current, err := e.svc.Get(ctxT(e.t), scope, item.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if current.Status != StatusStaged {
		return current, nil, nil
	}
	result, err := e.svc.Commit(ctxT(e.t), scope, audit(fx), item.ID,
		CommitInput{IncludeWarnings: true, IdempotencyKey: uuid.NewString()})
	return current, result, err
}

func (e *env) rowCount(table, where string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(ctxT(e.t), `SELECT count(*) FROM `+table+` WHERE `+where, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) expectProof(ingestionID uuid.UUID, checksum string, recordType string, expected int) {
	e.t.Helper()
	rows, err := e.admin.Query(ctxT(e.t),
		`SELECT s.row_number, s.promoted_entity_type, s.promoted_entity_id, r.record_type, r.external_id,
			r.payload_hash, r.payload->>'file_checksum_sha256', (r.payload->>'row_number')::int,
			r.payload->>'content_hash', r.payload ? 'data'
		 FROM staging_records s JOIN raw_records r ON r.id = s.raw_record_id
		 WHERE s.ingestion_id = $1 ORDER BY s.row_number`, ingestionID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var rowNumber, payloadRow int
		var entityType, kind, externalID, hash, fileChecksum, contentHash string
		var entityID uuid.UUID
		var hasData bool
		if err := rows.Scan(&rowNumber, &entityType, &entityID, &kind, &externalID, &hash, &fileChecksum,
			&payloadRow, &contentHash, &hasData); err != nil {
			e.t.Fatal(err)
		}
		seen++
		switch {
		case entityType != recordType || kind != recordType:
			e.t.Fatalf("linha %d: tipo de entidade %q e raw_record %q, esperava %q", rowNumber, entityType, kind, recordType)
		case entityID == uuid.Nil:
			e.t.Fatalf("linha %d promovida sem apontar o cadastro criado", rowNumber)
		case fileChecksum != checksum:
			e.t.Fatalf("linha %d: raw_record aponta para o arquivo %q, esperava %q", rowNumber, fileChecksum, checksum)
		case payloadRow != rowNumber:
			e.t.Fatalf("linha %d: raw_record registra a linha %d", rowNumber, payloadRow)
		case len(hash) != 64:
			e.t.Fatalf("linha %d: payload_hash com %d caracteres", rowNumber, len(hash))
		case contentHash == "":
			e.t.Fatalf("linha %d: raw_record sem content_hash", rowNumber)
		case !hasData:
			e.t.Fatalf("linha %d: raw_record sem a linha original em data", rowNumber)
		case externalID == "":
			e.t.Fatalf("linha %d: raw_record sem a chave natural em external_id", rowNumber)
		}
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	if seen != expected {
		e.t.Fatalf("prova de origem: esperava %d linha(s) com raw_record, veio %d", expected, seen)
	}
}

func clientsMapping() model.Mapping {
	return model.Mapping{Table: 0, HeaderRow: 0, Columns: map[model.Field]int{
		model.FieldLegalName:    0,
		model.FieldTradeName:    1,
		model.FieldTaxID:        2,
		model.FieldStatus:       3,
		model.FieldContactName:  4,
		model.FieldContactEmail: 5,
	}}
}

func TestImportaClientesComProvaDeOrigem(t *testing.T) {
	e := newEnv(t, nil)
	alfa, beta := validCNPJ(t), validCNPJ(t)
	data := csvFile(
		"Razão social,Nome fantasia,CNPJ,Situação,Contato,E-mail",
		"Alfa Comércio Ltda,Alfa,"+alfa+",active,Maria Alfa,MARIA@ALFA.TEST",
		"Beta Serviços SA,,"+beta+",,,",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Unrestricted(), model.TargetClients, "clientes.csv", data, clientsMapping())
	if err != nil {
		t.Fatalf("importação de clientes: %v", describe(err))
	}
	if result == nil || result.Promoted != 2 {
		t.Fatalf("esperava 2 clientes promovidos, veio %+v", result)
	}
	if len(result.EntityIDs) != 2 {
		t.Fatalf("esperava 2 identificadores criados, veio %d", len(result.EntityIDs))
	}
	t.Cleanup(func() { dbtest.Purge(t, e.admin, result.EntityIDs...) })

	var legalName, status, email string
	var tradeName *string
	var onboarded *string
	err = e.admin.QueryRow(ctxT(t),
		`SELECT legal_name, trade_name, status, contacts->0->>'email', to_char(onboarded_at, 'YYYY')
		 FROM clients WHERE tax_id = $1`, alfa).Scan(&legalName, &tradeName, &status, &email, &onboarded)
	if err != nil {
		t.Fatalf("cliente importado não encontrado: %v", err)
	}
	if legalName != "Alfa Comércio Ltda" || tradeName == nil || *tradeName != "Alfa" {
		t.Fatalf("razão social ou fantasia erradas: %q / %v", legalName, tradeName)
	}
	if status != "active" || onboarded == nil {
		t.Fatalf("situação %q e onboarded_at %v: ativo deveria carimbar a data", status, onboarded)
	}
	if email != "maria@alfa.test" {
		t.Fatalf("e-mail do contato deveria entrar em minúsculas, veio %q", email)
	}

	var betaStatus string
	if err := e.admin.QueryRow(ctxT(t), `SELECT status FROM clients WHERE tax_id = $1`, beta).Scan(&betaStatus); err != nil {
		t.Fatalf("segundo cliente não encontrado: %v", err)
	}
	if betaStatus != tenancy.ClientStatusDefault {
		t.Fatalf("sem coluna de situação o cliente deveria nascer em %q, veio %q", tenancy.ClientStatusDefault, betaStatus)
	}
	e.expectProof(item.ID, item.ChecksumSHA256, "client", 2)
	e.expectStatus(e.fx, item.ID, StatusImported)
}

func TestImportaClientesRecusaCNPJInvalido(t *testing.T) {
	e := newEnv(t, nil)
	bom := validCNPJ(t)
	data := csvFile(
		"Razão social,Nome fantasia,CNPJ,Situação,Contato,E-mail",
		"Gama Ltda,Gama,11111111111111,active,,",
		"Sem Nome,,"+bom+",active,,",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Unrestricted(), model.TargetClients, "ruins.csv", data, clientsMapping())
	if err != nil {
		t.Fatalf("importação de clientes inválidos: %v", describe(err))
	}
	if result == nil || result.Promoted != 1 {
		t.Fatalf("a linha válida deveria ser promovida e só ela, veio %+v", result)
	}
	t.Cleanup(func() { dbtest.Purge(t, e.admin, result.EntityIDs...) })
	if n := e.rowCount("clients", "tax_id = $1 AND deleted_at IS NULL", bom); n != 1 {
		t.Fatalf("a linha válida deveria criar um cliente, veio %d", n)
	}
	if e.rowCount("clients", "tax_id = $1", "11111111111111") != 0 {
		t.Fatal("CNPJ inválido entrou na base pela importação")
	}
	records, summary := e.staging(e.fx, item.ID, "")
	if summary.Invalid != 1 {
		t.Fatalf("esperava 1 linha inválida em staging, veio %d", summary.Invalid)
	}
	found := false
	for _, record := range records {
		if strings.Contains(string(record.Issues), model.CodeInvalidTaxID) {
			found = true
		}
	}
	if !found {
		t.Fatal("a linha recusada deveria trazer o código de CNPJ inválido")
	}
}

func TestImportaClientesNaoDuplicaOMesmoArquivo(t *testing.T) {
	e := newEnv(t, nil)
	taxID := validCNPJ(t)
	data := csvFile(
		"Razão social,Nome fantasia,CNPJ,Situação,Contato,E-mail",
		"Delta Ltda,Delta,"+taxID+",active,,",
	)
	_, result, err := e.runCadastro(e.fx, e.fx.Unrestricted(), model.TargetClients, "delta.csv", data, clientsMapping())
	if err != nil {
		t.Fatalf("primeira importação: %v", describe(err))
	}
	t.Cleanup(func() { dbtest.Purge(t, e.admin, result.EntityIDs...) })
	if result.Promoted != 1 {
		t.Fatalf("primeira importação deveria promover 1, veio %d", result.Promoted)
	}

	second, repeated, err := e.runCadastro(e.fx, e.fx.Unrestricted(), model.TargetClients, "delta-2.csv",
		csvFile(
			"Razão social,Nome fantasia,CNPJ,Situação,Contato,E-mail",
			"Delta Ltda,Delta,"+taxID+",active,,",
			"",
		), clientsMapping())
	if err != nil {
		t.Fatalf("segunda importação: %v", describe(err))
	}
	if repeated != nil && repeated.Promoted != 0 {
		t.Fatalf("a segunda importação não pode promover nada, veio %d", repeated.Promoted)
	}
	if n := e.rowCount("clients", "tax_id = $1 AND deleted_at IS NULL", taxID); n != 1 {
		t.Fatalf("o cliente deveria existir uma única vez, veio %d", n)
	}
	if second != nil {
		item := e.get(e.fx, second.ID)
		if item.Status != StatusRejected && item.PromotedCount != 0 {
			t.Fatalf("a segunda importação deveria terminar sem promoção, veio %s/%d", item.Status, item.PromotedCount)
		}
	}
}

func TestImportaClientesExigeEscopoIrrestrito(t *testing.T) {
	e := newEnv(t, nil)
	data := csvFile("Razão social,CNPJ", "Epsilon Ltda,"+validCNPJ(t))
	in := UploadInput{CompanyID: e.fx.CompanyID, Target: model.TargetClients,
		Files: []UploadFile{memFile("epsilon.csv", data)}}
	if _, err := e.svc.Upload(ctxT(t), e.fx.Scope(), audit(e.fx), in); err == nil {
		t.Fatal("importar clientes com carteira restrita deveria ser recusado")
	} else if !strings.Contains(err.Error(), "irrestrito") {
		t.Fatalf("erro inesperado: %v", err)
	}
}

func companiesMapping() model.Mapping {
	return model.Mapping{Table: 0, HeaderRow: 0, Columns: map[model.Field]int{
		model.FieldLegalName:         0,
		model.FieldTaxID:             1,
		model.FieldTaxRegime:         2,
		model.FieldMainActivityCNAE:  3,
		model.FieldAddressCity:       4,
		model.FieldAddressState:      5,
		model.FieldAddressPostalCode: 6,
	}}
}

func TestImportaEmpresasSemPresumirRegime(t *testing.T) {
	e := newEnv(t, nil)
	simples, desconhecido, semColuna := validCNPJ(t), validCNPJ(t), validCNPJ(t)
	data := csvFile(
		"Razão social,CNPJ,Regime tributário,CNAE,Cidade,UF,CEP",
		"Gama Indústria Ltda,"+simples+",Simples Nacional,6201-5/01,São Paulo,SP,01311-000",
		"Delta Comércio ME,"+desconhecido+",regime caseiro,,Campinas,sp,13000000",
		"Zeta Participações SA,"+semColuna+",,,,,",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetCompanies, "empresas.csv", data, companiesMapping())
	if err != nil {
		t.Fatalf("importação de empresas: %v", describe(err))
	}
	if result == nil || result.Promoted != 3 {
		t.Fatalf("esperava 3 empresas promovidas, veio %+v", result)
	}
	regimes := map[string]string{}
	rows, err := e.admin.Query(ctxT(t),
		`SELECT tax_id, tax_regime FROM companies WHERE client_id = $1 AND tax_id = ANY($2)`,
		e.fx.ClientID, []string{simples, desconhecido, semColuna})
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var taxID, regime string
		if err := rows.Scan(&taxID, &regime); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		regimes[taxID] = regime
	}
	rows.Close()
	if regimes[simples] != "simples_nacional" {
		t.Fatalf("regime reconhecido deveria ser simples_nacional, veio %q", regimes[simples])
	}
	if regimes[desconhecido] != tenancy.TaxRegimeUndefined {
		t.Fatalf("regime ilegível deveria nascer indefinido, veio %q", regimes[desconhecido])
	}
	if regimes[semColuna] != tenancy.TaxRegimeUndefined {
		t.Fatalf("sem regime no arquivo a empresa deveria nascer indefinida, veio %q", regimes[semColuna])
	}

	var cnae, city, state, postal string
	err = e.admin.QueryRow(ctxT(t),
		`SELECT main_activity_cnae, address->>'city', address->>'state', address->>'postal_code'
		 FROM companies WHERE tax_id = $1`, simples).Scan(&cnae, &city, &state, &postal)
	if err != nil {
		t.Fatal(err)
	}
	if cnae != "6201501" || city != "São Paulo" || state != "SP" || postal != "01311000" {
		t.Fatalf("endereço ou CNAE normalizados fora do padrão do cadastro: %q %q %q %q", cnae, city, state, postal)
	}
	var upper string
	if err := e.admin.QueryRow(ctxT(t), `SELECT address->>'state' FROM companies WHERE tax_id = $1`,
		desconhecido).Scan(&upper); err != nil {
		t.Fatal(err)
	}
	if upper != "SP" {
		t.Fatalf("a UF deveria ser normalizada para maiúsculas, veio %q", upper)
	}

	records, summary := e.staging(e.fx, item.ID, "")
	if summary.Warning != 1 {
		t.Fatalf("o regime ilegível deveria gerar exatamente 1 aviso, veio %d", summary.Warning)
	}
	warned := false
	for _, record := range records {
		if strings.Contains(string(record.Issues), "nunca é presumido") {
			warned = true
		}
	}
	if !warned {
		t.Fatal("o aviso de regime não explica que o enquadramento não é presumido")
	}
	e.expectProof(item.ID, item.ChecksumSHA256, "company", 3)
}

func TestImportaEmpresasMarcaDuplicataNaSegundaVez(t *testing.T) {
	e := newEnv(t, nil)
	taxID := validCNPJ(t)
	data := csvFile(
		"Razão social,CNPJ,Regime tributário,CNAE,Cidade,UF,CEP",
		"Ômega Ltda,"+taxID+",lucro real,,,,",
	)
	_, result, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetCompanies, "omega.csv", data, companiesMapping())
	if err != nil {
		t.Fatalf("primeira importação de empresas: %v", describe(err))
	}
	if result.Promoted != 1 {
		t.Fatalf("esperava 1 empresa promovida, veio %d", result.Promoted)
	}
	second, repeated, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetCompanies, "omega-2.csv",
		csvFile(
			"Razão social,CNPJ,Regime tributário,CNAE,Cidade,UF,CEP",
			"Ômega Ltda,"+taxID+",lucro real,,,,",
			"",
		), companiesMapping())
	if err != nil {
		t.Fatalf("segunda importação de empresas: %v", describe(err))
	}
	if repeated != nil {
		t.Fatalf("a segunda importação nem deveria chegar ao commit, veio %+v", repeated)
	}
	if second.Status != StatusRejected {
		t.Fatalf("a segunda importação deveria ser rejeitada na validação, veio %s", second.Status)
	}
	if n := e.rowCount("companies", "tax_id = $1 AND deleted_at IS NULL", taxID); n != 1 {
		t.Fatalf("a empresa deveria existir uma única vez, veio %d", n)
	}
	_, summary := e.staging(e.fx, second.ID, "")
	if summary.Duplicate != 1 {
		t.Fatalf("esperava 1 linha duplicada em staging, veio %d", summary.Duplicate)
	}
}

func accountsMapping() model.Mapping {
	return model.Mapping{Table: 0, HeaderRow: 0, DefaultKind: "bank_account", Columns: map[model.Field]int{
		model.FieldCompanyTaxID:    0,
		model.FieldDisplayName:     1,
		model.FieldInstitutionName: 2,
		model.FieldBranch:          3,
		model.FieldAccountNumber:   4,
		model.FieldCurrency:        5,
	}}
}

func TestImportaContasCifraONumeroEMascaraAProva(t *testing.T) {
	e := newEnv(t, nil)
	companyID, companyTaxID := e.company(e.fx, "Empresa das Contas")
	data := csvFile(
		"CNPJ da empresa,Nome da conta,Instituição,Agência,Número da conta,Moeda",
		companyTaxID+",Conta movimento,Banco Teste,1234,123456-7,BRL",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetFinancialAccounts, "contas.csv", data,
		accountsMapping())
	if err != nil {
		t.Fatalf("importação de contas: %v", describe(err))
	}
	if result == nil || result.Promoted != 1 {
		t.Fatalf("esperava 1 conta promovida, veio %+v", result)
	}
	var masked, kind, currency string
	var encrypted []byte
	var owner uuid.UUID
	err = e.admin.QueryRow(ctxT(t),
		`SELECT company_id, kind, currency::text, account_number_masked, account_number_encrypted
		 FROM financial_accounts WHERE id = $1`, result.EntityIDs[0]).
		Scan(&owner, &kind, &currency, &masked, &encrypted)
	if err != nil {
		t.Fatal(err)
	}
	if owner != companyID {
		t.Fatal("a conta foi para outra empresa que não a do CNPJ da linha")
	}
	if kind != "bank_account" || currency != "BRL" {
		t.Fatalf("tipo %q e moeda %q fora do esperado", kind, currency)
	}
	if strings.Contains(masked, "456") || !strings.HasPrefix(masked, "*") {
		t.Fatalf("o número mascarado não deveria revelar o miolo: %q", masked)
	}
	if len(encrypted) == 0 {
		t.Fatal("o número da conta deveria estar cifrado em repouso")
	}
	if strings.Contains(string(encrypted), "123456") {
		t.Fatal("o número da conta aparece em claro na coluna cifrada")
	}

	var stagingRaw, normalized string
	err = e.admin.QueryRow(ctxT(t),
		`SELECT raw_payload::text, normalized::text FROM staging_records WHERE ingestion_id = $1`, item.ID).
		Scan(&stagingRaw, &normalized)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"staging": stagingRaw, "normalizado": normalized} {
		if strings.Contains(body, "123456-7") {
			t.Fatalf("o número da conta vazou em claro no %s", name)
		}
	}
	var rawPayload string
	if err := e.admin.QueryRow(ctxT(t),
		`SELECT r.payload::text FROM raw_records r JOIN staging_records s ON s.raw_record_id = r.id
		 WHERE s.ingestion_id = $1`, item.ID).Scan(&rawPayload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawPayload, "123456-7") {
		t.Fatal("o número da conta vazou em claro no raw_record")
	}
	e.expectProof(item.ID, item.ChecksumSHA256, "financial_account", 1)
}

func TestImportaContasRecusaEmpresaForaDaCarteira(t *testing.T) {
	e := newEnv(t, nil)
	other := e.fixture()
	_, foreignTaxID := e.company(other, "Empresa de Outra Carteira")
	data := csvFile(
		"CNPJ da empresa,Nome da conta,Instituição,Agência,Número da conta,Moeda",
		foreignTaxID+",Conta alheia,Banco Teste,1,1234567,BRL",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetFinancialAccounts, "alheia.csv", data,
		accountsMapping())
	if err != nil {
		t.Fatalf("importação de contas: %v", describe(err))
	}
	if result != nil {
		t.Fatalf("a importação não deveria ter o que promover, veio %+v", result)
	}
	if item.Status != StatusRejected {
		t.Fatalf("esperava a importação rejeitada, veio %s", item.Status)
	}
	if n := e.rowCount("financial_accounts", "client_id = $1", other.ClientID); n != 1 {
		t.Fatalf("a carteira vizinha ganhou conta pela importação: %d contas", n)
	}
	records, _ := e.staging(e.fx, item.ID, "")
	if len(records) != 1 || !strings.Contains(string(records[0].Issues), model.CodeNotFound) {
		t.Fatalf("a linha deveria falhar por empresa inexistente na carteira: %s", string(records[0].Issues))
	}
}

func TestImportaCadastroIgnoraLinhaRepetidaNoArquivo(t *testing.T) {
	e := newEnv(t, nil)
	taxID := validCNPJ(t)
	data := csvFile(
		"Razão social,CNPJ,Regime tributário,CNAE,Cidade,UF,CEP",
		"Repetida Ltda,"+taxID+",,,,,",
		"Repetida Ltda,"+taxID+",,,,,",
	)
	item, result, err := e.runCadastro(e.fx, e.fx.Scope(), model.TargetCompanies, "repetida.csv", data,
		companiesMapping())
	if err != nil {
		t.Fatalf("importação com linha repetida: %v", describe(err))
	}
	if result == nil || result.Promoted != 1 {
		t.Fatalf("só a primeira ocorrência pode ser promovida, veio %+v", result)
	}
	if n := e.rowCount("companies", "tax_id = $1 AND deleted_at IS NULL", taxID); n != 1 {
		t.Fatalf("a empresa deveria existir uma única vez, veio %d", n)
	}
	_, summary := e.staging(e.fx, item.ID, "")
	if summary.Duplicate != 1 {
		t.Fatalf("esperava 1 duplicata no arquivo, veio %d", summary.Duplicate)
	}
}

func TestCommitDeCadastroExigeIdempotencyKey(t *testing.T) {
	e := newEnv(t, nil)
	data := csvFile(
		"Razão social,CNPJ,Regime tributário,CNAE,Cidade,UF,CEP",
		"Chave Ltda,"+validCNPJ(t)+",,,,,",
	)
	in := UploadInput{CompanyID: e.fx.CompanyID, Target: model.TargetCompanies,
		Files: []UploadFile{memFile("chave.csv", data)}}
	results, err := e.svc.Upload(ctxT(t), e.fx.Scope(), audit(e.fx), in)
	if err != nil {
		t.Fatal(err)
	}
	item := results[0].Ingestion
	e.mustDrain()
	e.mapAndValidate(e.fx, item.ID, companiesMapping())
	if _, err := e.svc.Commit(ctxT(t), e.fx.Scope(), audit(e.fx), item.ID,
		CommitInput{IncludeWarnings: true}); validationCode(err) != "validation_failed" {
		t.Fatalf("commit sem Idempotency-Key deveria falhar na validação, veio %v", err)
	}
	key := uuid.NewString()
	first, err := e.svc.Commit(ctxT(t), e.fx.Scope(), audit(e.fx), item.ID,
		CommitInput{IncludeWarnings: true, IdempotencyKey: key})
	if err != nil {
		t.Fatalf("commit: %v", describe(err))
	}
	again, err := e.svc.Commit(ctxT(t), e.fx.Scope(), audit(e.fx), item.ID,
		CommitInput{IncludeWarnings: true, IdempotencyKey: key})
	if err != nil {
		t.Fatalf("repetição do commit com a mesma chave: %v", describe(err))
	}
	if again.Promoted != first.Promoted {
		t.Fatalf("a repetição deveria devolver o mesmo resultado: %d vs %d", again.Promoted, first.Promoted)
	}
	if n := e.rowCount("companies", "client_id = $1", e.fx.ClientID); n != 2 {
		t.Fatalf("a repetição promoveu de novo: %d empresas na carteira", n)
	}
}

func TestDescritoresDeCadastroSugeremPeloCabecalho(t *testing.T) {
	for _, target := range entity.Targets() {
		descriptor, ok := entity.For(target)
		if !ok {
			t.Fatalf("destino %q sem descritor", target)
		}
		if descriptor.Permission() == "" || descriptor.RecordType() == "" {
			t.Fatalf("descritor de %q sem permissão ou tipo de registro", target)
		}
		required := 0
		for _, field := range descriptor.Fields() {
			if field.Required {
				required++
			}
		}
		if required == 0 {
			t.Fatalf("descritor de %q não exige nenhum campo", target)
		}
	}
}
