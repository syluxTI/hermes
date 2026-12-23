package entity

import (
	"strings"
	"testing"

	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

func table(rows ...[]string) parsed.Table {
	return parsed.Table{HeaderRow: 0, Rows: rows}
}

func descriptor(t *testing.T, target model.Target) *Descriptor {
	t.Helper()
	d, ok := For(target)
	if !ok {
		t.Fatalf("destino %q sem descritor", target)
	}
	return d
}

func TestRegistroCobreACadeiaCadastral(t *testing.T) {
	targets := Targets()
	if len(targets) != 3 {
		t.Fatalf("esperava três destinos de cadastro, veio %d", len(targets))
	}
	want := []model.Target{model.TargetClients, model.TargetCompanies, model.TargetFinancialAccounts}
	for i, target := range want {
		if targets[i] != target {
			t.Fatalf("ordem da cadeia cadastral trocada na posição %d: %q", i, targets[i])
		}
		if !Known(target) {
			t.Fatalf("destino %q deveria ser conhecido", target)
		}
	}
	if Known(model.TargetTransactions) || Known(model.TargetBankStatement) {
		t.Fatal("destino financeiro não pode ser tratado como cadastro")
	}
}

func TestPermissaoEEscopoPorEntidade(t *testing.T) {
	cases := map[model.Target]struct {
		permission   string
		unrestricted bool
	}{
		model.TargetClients:           {"clients.write", true},
		model.TargetCompanies:         {"companies.write", false},
		model.TargetFinancialAccounts: {"accounts.write", false},
	}
	for target, want := range cases {
		d := descriptor(t, target)
		if d.Permission() != want.permission {
			t.Fatalf("%q exige %q, esperava %q", target, d.Permission(), want.permission)
		}
		if d.RequiresUnrestrictedScope() != want.unrestricted {
			t.Fatalf("%q com exigência de escopo irrestrito %v", target, d.RequiresUnrestrictedScope())
		}
	}
}

func TestSugestaoDeClientesPeloCabecalho(t *testing.T) {
	d := descriptor(t, model.TargetClients)
	suggestion := d.Suggest(table(
		[]string{"Razão Social", "Nome Fantasia", "CNPJ", "Situação", "E-mail"},
		[]string{"Alfa Ltda", "Alfa", "11.222.333/0001-81", "active", "a@b.test"},
	))
	for field, column := range map[model.Field]int{
		model.FieldLegalName: 0, model.FieldTradeName: 1, model.FieldTaxID: 2,
		model.FieldStatus: 3, model.FieldContactEmail: 4,
	} {
		if got, ok := suggestion.Mapping.Columns[field]; !ok || got != column {
			t.Fatalf("campo %q deveria vir da coluna %d, veio %d (%v)", field, column, got, ok)
		}
	}
	if !suggestion.Complete || len(suggestion.Missing) > 0 {
		t.Fatalf("a sugestão deveria estar completa, faltando %v", suggestion.Missing)
	}
	if suggestion.Confidence <= 0 {
		t.Fatal("a sugestão deveria ter confiança positiva")
	}
}

func TestMapeamentoDeCadastroExigeOsCamposObrigatorios(t *testing.T) {
	d := descriptor(t, model.TargetCompanies)
	issues := d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0,
		Columns: map[model.Field]int{model.FieldLegalName: 0}},
		table([]string{"Razão social", "CNPJ"}, []string{"Alfa", "x"}))
	found := false
	for _, issue := range issues {
		if issue.Field == model.FieldTaxID && issue.Code == model.CodeRequired {
			found = true
		}
	}
	if !found {
		t.Fatalf("faltou exigir a coluna de CNPJ: %+v", issues)
	}
}

func TestMapeamentoDeCadastroRecusaCampoDeOutroDestino(t *testing.T) {
	d := descriptor(t, model.TargetClients)
	issues := d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0,
		Columns: map[model.Field]int{model.FieldLegalName: 0, model.FieldTaxID: 1, model.FieldGrossAmount: 1}},
		table([]string{"Razão social", "CNPJ"}, []string{"Alfa", "x"}))
	for _, issue := range issues {
		if issue.Field == model.FieldGrossAmount {
			return
		}
	}
	t.Fatalf("campo financeiro deveria ser recusado no destino de cadastro: %+v", issues)
}

func TestMapeamentoDeContasExigeTipoOuPadrao(t *testing.T) {
	d := descriptor(t, model.TargetFinancialAccounts)
	columns := map[model.Field]int{model.FieldDisplayName: 0, model.FieldInstitutionName: 1}
	head := table([]string{"Nome da conta", "Instituição"}, []string{"Conta", "Banco"})

	issues := d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0, Columns: columns}, head)
	required := false
	for _, issue := range issues {
		if issue.Field == model.FieldAccountKind && issue.Code == model.CodeRequired {
			required = true
		}
	}
	if !required {
		t.Fatalf("sem coluna nem padrão o tipo deveria ser exigido: %+v", issues)
	}

	issues = d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0, Columns: columns, DefaultKind: "bank_account"}, head)
	if len(issues) > 0 {
		t.Fatalf("com o tipo padrão escolhido o mapeamento deveria passar: %+v", issues)
	}

	issues = d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0, Columns: columns, DefaultKind: "inventado"}, head)
	if len(issues) == 0 {
		t.Fatal("tipo padrão desconhecido deveria ser recusado")
	}
}

func TestNormalizaClienteComAsRegrasDoCadastro(t *testing.T) {
	d := descriptor(t, model.TargetClients)
	m := model.Mapping{Table: 0, HeaderRow: 0, Columns: map[model.Field]int{
		model.FieldLegalName: 0, model.FieldTaxID: 1, model.FieldStatus: 2, model.FieldContactName: 3,
		model.FieldContactEmail: 4,
	}}
	record, issues := d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-81", "Active", "Maria", "x@y.test"}, m, Options{})
	if len(issues) > 0 {
		t.Fatalf("linha válida gerou problemas: %+v", issues)
	}
	if record.Get(model.FieldTaxID) != "11222333000181" {
		t.Fatalf("CNPJ não foi normalizado: %q", record.Get(model.FieldTaxID))
	}
	if record.Get(model.FieldStatus) != "active" {
		t.Fatalf("situação não foi normalizada: %q", record.Get(model.FieldStatus))
	}

	_, issues = d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-80", "active", "", ""}, m, Options{})
	if len(issues) == 0 || issues[0].Code != model.CodeInvalidTaxID {
		t.Fatalf("CNPJ com dígito errado deveria ser recusado: %+v", issues)
	}

	_, issues = d.Normalize([]string{"", "11.222.333/0001-81", "", "", ""}, m, Options{})
	if len(issues) == 0 || issues[0].Code != model.CodeRequired {
		t.Fatalf("razão social vazia deveria ser recusada: %+v", issues)
	}

	_, issues = d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-81", "inventada", "", ""}, m, Options{})
	if len(issues) == 0 || issues[0].Code != model.CodeInvalidValue {
		t.Fatalf("situação desconhecida deveria ser recusada: %+v", issues)
	}

	_, issues = d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-81", "active", "Maria", "sem arroba"}, m, Options{})
	if len(issues) == 0 || issues[0].Field != model.FieldContactEmail {
		t.Fatalf("e-mail inválido deveria ser recusado: %+v", issues)
	}

	_, issues = d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-81", "active", "", "x@y.test"}, m, Options{})
	if len(issues) == 0 || issues[0].Field != model.FieldContactName {
		t.Fatalf("e-mail sem nome de contato deveria ser recusado: %+v", issues)
	}

	issues = d.CheckMapping(model.Mapping{Table: 0, HeaderRow: 0, Columns: map[model.Field]int{
		model.FieldLegalName: 0, model.FieldTaxID: 1, model.FieldContactEmail: 2,
	}}, table([]string{"Razão social", "CNPJ", "E-mail"}, []string{"Alfa", "x", "a@b.test"}))
	if len(issues) == 0 || issues[0].Field != model.FieldContactName {
		t.Fatalf("mapear e-mail sem nome de contato deveria ser recusado no mapeamento: %+v", issues)
	}
}

func TestRegimeTributarioNuncaEPresumido(t *testing.T) {
	d := descriptor(t, model.TargetCompanies)
	m := model.Mapping{Table: 0, HeaderRow: 0, Columns: map[model.Field]int{
		model.FieldLegalName: 0, model.FieldTaxID: 1, model.FieldTaxRegime: 2,
	}}
	cases := []struct {
		raw     string
		regime  string
		warning bool
	}{
		{"Simples Nacional", "simples_nacional", false},
		{"lucro presumido", "lucro_presumido", false},
		{"LUCRO REAL", "lucro_real", false},
		{"", "undefined", false},
		{"regime caseiro", "undefined", true},
	}
	for _, c := range cases {
		record, issues := d.Normalize([]string{"Alfa Ltda", "11.222.333/0001-81", c.raw}, m, Options{})
		if record.Get(model.FieldTaxRegime) != c.regime {
			t.Fatalf("regime de %q deveria ser %q, veio %q", c.raw, c.regime, record.Get(model.FieldTaxRegime))
		}
		warned := false
		for _, issue := range issues {
			if issue.Field == model.FieldTaxRegime {
				if issue.Severity != model.SeverityWarning {
					t.Fatalf("regime ilegível deveria ser aviso, veio %q", issue.Severity)
				}
				warned = true
			}
		}
		if warned != c.warning {
			t.Fatalf("regime de %q: aviso %v, esperava %v", c.raw, warned, c.warning)
		}
	}
}

type fakeSealer struct{}

func (fakeSealer) Seal(plain []byte) ([]byte, error) { return append([]byte("cifra:"), plain...), nil }

func TestNumeroDaContaSaiMascaradoECifrado(t *testing.T) {
	d := descriptor(t, model.TargetFinancialAccounts)
	m := model.Mapping{Table: 0, HeaderRow: 0, DefaultKind: "bank_account", Columns: map[model.Field]int{
		model.FieldDisplayName: 0, model.FieldInstitutionName: 1, model.FieldAccountNumber: 2,
	}}
	record, issues := d.Normalize([]string{"Conta movimento", "Banco Teste", "123456-7"}, m,
		Options{CompanyTaxID: "11222333000181", Sealer: fakeSealer{}})
	if len(issues) > 0 {
		t.Fatalf("linha válida gerou problemas: %+v", issues)
	}
	masked := record.Get(model.FieldAccountNumber)
	if masked == "123456-7" || !strings.HasPrefix(masked, "*") {
		t.Fatalf("o número deveria sair mascarado, veio %q", masked)
	}
	if record.Sealed[model.FieldAccountNumber] == "" {
		t.Fatal("o número deveria sair cifrado")
	}

	_, issues = d.Normalize([]string{"Conta", "Banco", "123456-7"}, m, Options{CompanyTaxID: "11222333000181"})
	if len(issues) == 0 || issues[0].Field != model.FieldAccountNumber {
		t.Fatalf("sem cifragem disponível a coluna de número deveria ser recusada: %+v", issues)
	}
}

func TestChaveNaturalEHashDeConteudo(t *testing.T) {
	clients := descriptor(t, model.TargetClients)
	record := Record{Target: model.TargetClients, Values: map[model.Field]string{
		model.FieldTaxID: "11222333000181", model.FieldLegalName: "Alfa",
	}}
	if key := clients.NaturalKey(record); key != "cnpj:11222333000181" {
		t.Fatalf("chave natural do cliente: %q", key)
	}

	same := Record{Target: model.TargetClients, Values: map[model.Field]string{
		model.FieldLegalName: "Alfa", model.FieldTaxID: "11222333000181",
	}}
	if ContentHash(record) != ContentHash(same) {
		t.Fatal("o hash de conteúdo deveria independer da ordem dos campos")
	}
	other := Record{Target: model.TargetClients, Values: map[model.Field]string{
		model.FieldLegalName: "Beta", model.FieldTaxID: "11222333000181",
	}}
	if ContentHash(record) == ContentHash(other) {
		t.Fatal("razões sociais distintas deveriam dar hashes distintos")
	}
	sealed := record
	sealed.Sealed = map[model.Field]string{model.FieldAccountNumber: "abc"}
	if ContentHash(record) != ContentHash(sealed) {
		t.Fatal("o texto cifrado não pode entrar no hash de conteúdo")
	}
}

func TestRedacaoDeCampoSensivel(t *testing.T) {
	accounts := descriptor(t, model.TargetFinancialAccounts)
	if redacted := accounts.Redact(model.FieldAccountNumber, "123456-7"); strings.Contains(redacted, "3456") {
		t.Fatalf("a redação deveria esconder o miolo do número: %q", redacted)
	}
	clients := descriptor(t, model.TargetClients)
	if len(clients.Sensitive()) != 0 {
		t.Fatal("clientes não têm campo sensível")
	}
}
