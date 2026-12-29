package notify

import (
	"regexp"
	"strings"
	"testing"
)

const baseURL = "https://hermes.sylux.com.br"

func varsFor(tpl Template) map[string]string {
	vars := map[string]string{}
	for _, name := range tpl.Vars {
		vars[name] = "valor-" + name
	}
	return vars
}

func requestFor(tpl Template) Request {
	return Request{
		Template:   tpl.Key,
		To:         Recipient{Name: "Luis", Email: "luis@example.com"},
		Vars:       varsFor(tpl),
		ActionPath: "/visao-geral",
		Facts: []Fact{
			{Label: "Cliente", Value: "LF Gestão"},
			{Label: "Valor", Value: "R$ 1.284,50", Mono: true},
		},
	}
}

func TestTodoModeloRenderiza(t *testing.T) {
	for _, tpl := range Catalog() {
		t.Run(tpl.Key, func(t *testing.T) {
			out, err := Render(requestFor(tpl), baseURL)
			if err != nil {
				t.Fatalf("render falhou: %v", err)
			}
			if strings.TrimSpace(out.Subject) == "" {
				t.Fatal("assunto vazio")
			}
			for _, campo := range map[string]string{"assunto": out.Subject, "html": out.HTML, "texto": out.Text} {
				if strings.Contains(campo, "{{") || strings.Contains(campo, "<no value>") {
					t.Fatalf("sobrou marcação de variável não preenchida: %s", campo)
				}
			}
			if strings.TrimSpace(out.Text) == "" {
				t.Fatal("alternativa em texto vazia: cliente sem HTML ficaria sem conteúdo")
			}
			if !strings.Contains(out.HTML, "<!doctype html>") {
				t.Fatal("html sem doctype")
			}
			titulo := between(out.HTML, "<title>", "</title>")
			if strings.Contains(titulo, "*") {
				t.Fatalf("a marcação de ênfase vazou para o título da aba: %q", titulo)
			}
			if !strings.Contains(out.HTML, "color-scheme:light only") {
				t.Fatal("sem color-scheme fixo o cliente escuro inverte as cores e o design system vira outro")
			}
		})
	}
}

func TestVariavelObrigatoriaAusenteFalhaAntesDeEnviar(t *testing.T) {
	req := Request{
		Template: "account.welcome",
		To:       Recipient{Email: "luis@example.com"},
		Vars:     map[string]string{"first_name": "Luis"},
	}
	_, err := Render(req, baseURL)
	if err == nil {
		t.Fatal("modelo com variável faltando precisa falhar, não sair com buraco no texto")
	}
	if !strings.Contains(err.Error(), "actor") {
		t.Fatalf("o erro precisa nomear o que falta: %v", err)
	}
}

func TestVariavelUsadaPrecisaSerDeclarada(t *testing.T) {
	marcador := regexp.MustCompile(`{{\s*\.([a-z_]+)\s*}}`)
	for _, tpl := range Catalog() {
		declaradas := map[string]bool{}
		for _, nome := range tpl.Vars {
			declaradas[nome] = true
		}
		textos := append([]string{tpl.Subject, tpl.Title, tpl.Lead, tpl.Note, tpl.Eyebrow}, tpl.Body...)
		usadas := map[string]bool{}
		for _, texto := range textos {
			for _, achado := range marcador.FindAllStringSubmatch(texto, -1) {
				usadas[achado[1]] = true
				if !declaradas[achado[1]] {
					t.Errorf("%s usa {{.%s}} sem declarar em Vars: a validação não exigiria o valor e o corpo sairia quebrado",
						tpl.Key, achado[1])
				}
			}
		}
		for nome := range declaradas {
			if !usadas[nome] {
				t.Errorf("%s declara a variável %q e não a usa em texto nenhum", tpl.Key, nome)
			}
		}
	}
}

func TestModeloDesconhecidoNaoRenderiza(t *testing.T) {
	_, err := Render(Request{Template: "nao.existe", To: Recipient{Email: "a@b.com"}}, baseURL)
	if err == nil {
		t.Fatal("modelo fora do catálogo precisa falhar")
	}
}

func TestDesignSystemNoCorpo(t *testing.T) {
	out, err := Render(requestFor(catalog["reconciliation.critical"]), baseURL)
	if err != nil {
		t.Fatalf("render falhou: %v", err)
	}
	obrigatorios := map[string]string{
		"fundo Paper":             colorPaper,
		"texto Ink":               colorInk,
		"corpo a 62%":             colorBody,
		"rótulo a 34%":            colorLabel,
		"linha a 12%":             colorLine,
		"acento do estado":        colorHot,
		"pílula do botão":         "border-radius:999px",
		"card de 20px":            "border-radius:20px",
		"wordmark Chakra Petch":   "Chakra Petch",
		"dado em IBM Plex Mono":   "IBM Plex Mono",
		"rodapé com a assinatura": "© 2026 Sylux Technologies",
	}
	for nome, trecho := range obrigatorios {
		if !strings.Contains(out.HTML, trecho) {
			t.Errorf("o corpo perdeu %s (%q)", nome, trecho)
		}
	}
	for nome, proibido := range map[string]string{
		"cinza fora da escada": "#888",
		"branco puro de fundo": "background:#FFFFFF;",
		"canto vivo em botão":  "border-radius:4px",
	} {
		if strings.Contains(out.HTML, proibido) {
			t.Errorf("o corpo introduziu %s (%q), proibido pelo checklist do design system", nome, proibido)
		}
	}
}

func TestUmAcentoPorCorpo(t *testing.T) {
	acentos := []string{colorOK, colorWarn, colorHot, colorCold}
	for _, tpl := range Catalog() {
		out, err := Render(requestFor(tpl), baseURL)
		if err != nil {
			t.Fatalf("%s: render falhou: %v", tpl.Key, err)
		}
		usados := 0
		for _, cor := range acentos {
			if strings.Contains(out.HTML, cor) {
				usados++
			}
		}
		if usados > 1 {
			t.Errorf("%s mostra %d acentos de estado ao mesmo tempo; o checklist permite um", tpl.Key, usados)
		}
	}
}

func TestLinkDeAcaoUsaABaseDaInstancia(t *testing.T) {
	out, err := Render(requestFor(catalog["report.ready"]), baseURL)
	if err != nil {
		t.Fatalf("render falhou: %v", err)
	}
	if !strings.Contains(out.HTML, baseURL+"/visao-geral") {
		t.Fatal("o botão precisa apontar para a instância configurada")
	}
	semAcao := requestFor(catalog["report.ready"])
	semAcao.ActionPath = ""
	out, err = Render(semAcao, baseURL)
	if err != nil {
		t.Fatalf("render sem ação falhou: %v", err)
	}
	if strings.Contains(out.HTML, "Baixar o relatório") {
		t.Fatal("sem caminho de ação o botão não pode aparecer, para não levar a lugar nenhum")
	}
}

func TestRodapeDeSegurancaEDeOperacaoSaoDiferentes(t *testing.T) {
	seguranca, err := Render(requestFor(catalog["account.password_changed"]), baseURL)
	if err != nil {
		t.Fatalf("render falhou: %v", err)
	}
	operacao, err := Render(requestFor(catalog["report.ready"]), baseURL)
	if err != nil {
		t.Fatalf("render falhou: %v", err)
	}
	if !strings.Contains(seguranca.HTML, "aviso de segurança") {
		t.Fatal("e-mail de segurança precisa dizer que é enviado mesmo com os avisos dispensados")
	}
	if strings.Contains(operacao.HTML, "aviso de segurança") {
		t.Fatal("e-mail operacional não deve se apresentar como aviso de segurança")
	}
	if !strings.Contains(operacao.HTML, "preferências de envio") {
		t.Fatal("e-mail operacional precisa dizer onde desligar o envio")
	}
}

func TestIdempotenciaDerivaDoFato(t *testing.T) {
	req := Request{Template: "report.ready", To: Recipient{Email: "Luis@Example.com"},
		EntityType: "report", EntityID: "abc"}
	if got, want := req.idempotency(), "report.ready:luis@example.com:report:abc"; got != want {
		t.Fatalf("chave de idempotência inesperada: %q", got)
	}
	req.IdempotencyKey = "explicita"
	if got := req.idempotency(); got != "explicita" {
		t.Fatalf("chave explícita deveria vencer: %q", got)
	}
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	rest := s[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return rest
	}
	return rest[:j]
}
