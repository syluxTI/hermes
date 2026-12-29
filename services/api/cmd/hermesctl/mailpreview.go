package main

import (
	"context"
	"flag"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sylux/hermes/services/api/internal/notify"
)

func runMailPreview(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("mail-preview", flag.ExitOnError)
	out := fs.String("out", "tmp/mail-preview", "diretório onde os corpos são escritos")
	base := fs.String("base-url", "https://hermes.sylux.com.br", "base dos links do e-mail")
	only := fs.String("only", "", "gera apenas os modelos cujo nome contenha este texto")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return fmt.Errorf("criação do diretório falhou: %w", err)
	}

	type generated struct {
		Template notify.Template
		File     string
		Subject  string
	}
	var produced []generated

	for _, tpl := range notify.Catalog() {
		if *only != "" && !strings.Contains(tpl.Key, *only) {
			continue
		}
		req := notify.Request{
			Template:   tpl.Key,
			To:         notify.Recipient{Name: "Luis Henrique", Email: "exemplo@sylux.com.br"},
			Vars:       sampleVars(tpl),
			Facts:      sampleFacts(tpl),
			ActionPath: "/visao-geral",
		}
		rendered, err := notify.Render(req, *base)
		if err != nil {
			return fmt.Errorf("modelo %s: %w", tpl.Key, err)
		}
		name := strings.ReplaceAll(tpl.Key, ".", "_") + ".html"
		if err := os.WriteFile(filepath.Join(*out, name), []byte(rendered.HTML), 0o644); err != nil {
			return fmt.Errorf("gravação de %s falhou: %w", name, err)
		}
		produced = append(produced, generated{Template: tpl, File: name, Subject: rendered.Subject})
	}

	sort.Slice(produced, func(i, j int) bool {
		if produced[i].Template.Category != produced[j].Template.Category {
			return produced[i].Template.Category < produced[j].Template.Category
		}
		return produced[i].Template.Key < produced[j].Template.Key
	})

	var index strings.Builder
	index.WriteString(`<!doctype html><html lang="pt-BR"><head><meta charset="utf-8">`)
	index.WriteString(`<title>Hermes · corpos de e-mail</title>`)
	index.WriteString(`<link href="https://fonts.googleapis.com/css2?family=Chakra+Petch:wght@500;600&family=IBM+Plex+Mono:wght@400&family=Inter:wght@200;300;400;500;600&display=swap" rel="stylesheet">`)
	index.WriteString(`<style>
body{margin:0;background:#F0EEE6;color:#0D0D0C;font-family:Inter,sans-serif;padding:48px 32px}
h1{font-weight:200;letter-spacing:-.045em;font-size:40px;margin:0 0 6px}
p.lead{color:#63625F;max-width:60ch;margin:0 0 36px;line-height:1.6}
h2{font-family:'Chakra Petch',sans-serif;font-size:10px;letter-spacing:.26em;text-transform:uppercase;color:#A3A29C;margin:34px 0 10px;font-weight:600}
a.row{display:flex;gap:18px;align-items:baseline;padding:11px 0;border-bottom:1px solid #D5D4CC;text-decoration:none;color:#0D0D0C}
a.row span.k{font-family:'IBM Plex Mono',monospace;font-size:11.5px;color:#A3A29C;min-width:260px}
a.row span.s{font-size:14px}
</style></head><body>`)
	index.WriteString(`<h1>Corpos de e-mail</h1><p class="lead">Cada arquivo é o HTML exato que o destinatário recebe, com dados de exemplo. Abra um a um para conferir o design system.</p>`)
	var current notify.Category
	for _, item := range produced {
		if item.Template.Category != current {
			current = item.Template.Category
			index.WriteString(`<h2>` + html.EscapeString(categoryLabel(current)) + `</h2>`)
		}
		index.WriteString(`<a class="row" href="` + item.File + `"><span class="k">` +
			html.EscapeString(item.Template.Key) + `</span><span class="s">` +
			html.EscapeString(item.Subject) + `</span></a>`)
	}
	index.WriteString(`</body></html>`)
	if err := os.WriteFile(filepath.Join(*out, "index.html"), []byte(index.String()), 0o644); err != nil {
		return fmt.Errorf("gravação do índice falhou: %w", err)
	}

	abs, _ := filepath.Abs(*out)
	fmt.Printf("%d corpos escritos em %s\nabra %s\n", len(produced), abs, filepath.Join(abs, "index.html"))
	return nil
}

func categoryLabel(c notify.Category) string {
	switch c {
	case notify.CategoryAccount:
		return "Conta e acesso"
	case notify.CategoryOps:
		return "Operação"
	case notify.CategoryReview:
		return "Análise e fundamentação"
	case notify.CategoryDispute:
		return "Contestação"
	default:
		return string(c)
	}
}

func sampleVars(tpl notify.Template) map[string]string {
	exemplos := map[string]string{
		"first_name":   "Luis",
		"actor":        "Marina Prado",
		"role":         "analista",
		"remaining":    "7 códigos",
		"file_name":    "extrato-itau-2026-12.ofx",
		"client":       "Padaria Aurora",
		"provider":     "Asaas",
		"days":         "12",
		"audit":        "Taxas de adquirência · dezembro",
		"contract":     "Contrato de adquirência · Cielo",
		"counterparty": "Cielo",
		"amount":       "R$ 4.812,30",
	}
	vars := map[string]string{}
	for _, name := range tpl.Vars {
		if value, ok := exemplos[name]; ok {
			vars[name] = value
			continue
		}
		vars[name] = strings.ReplaceAll(name, "_", " ")
	}
	return vars
}

func sampleFacts(tpl notify.Template) []notify.Fact {
	switch tpl.Key {
	case "account.welcome":
		return []notify.Fact{
			{Label: "Instância", Value: "LF Gestão Financeira"},
			{Label: "Papel", Value: "Analista"},
			{Label: "Segundo fator", Value: "Recomendado"},
		}
	case "ingestion.completed":
		return []notify.Fact{
			{Label: "Promovidas", Value: "1.284 linhas", Mono: true},
			{Label: "Duplicadas", Value: "17 linhas", Mono: true},
			{Label: "Rejeitadas", Value: "3 linhas", Mono: true},
		}
	case "reconciliation.critical":
		return []notify.Fact{
			{Label: "Diferença", Value: "R$ 2.740,18", Mono: true},
			{Label: "Conta", Value: "Itaú · 1234 / 56789-0", Mono: true},
			{Label: "Período", Value: "01/12/2026 a 31/12/2026", Mono: true},
		}
	case "dispute.recovered":
		return []notify.Fact{
			{Label: "Valor", Value: "R$ 4.812,30", Mono: true},
			{Label: "Contraparte", Value: "Cielo"},
			{Label: "Comprovante", Value: "anexado ao achado"},
		}
	default:
		return []notify.Fact{
			{Label: "Cliente", Value: "Padaria Aurora"},
			{Label: "Quando", Value: "27/12/2026 10:42", Mono: true},
		}
	}
}
