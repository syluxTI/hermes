package notify

import (
	"fmt"
	"html"
	"strings"
)

const (
	colorPaper  = "#F0EEE6"
	colorPaper2 = "#E7E4DA"
	colorGlass  = "#F8F7F3"
	colorInk    = "#0D0D0C"
	colorBody   = "#63625F"
	colorLabel  = "#A3A29C"
	colorLine   = "#D5D4CC"
	colorOK     = "#1C7F4E"
	colorWarn   = "#9A6B12"
	colorHot    = "#E8503A"
	colorCold   = "#6FB6FF"

	fontSans = "'Inter','Helvetica Neue',Helvetica,Arial,sans-serif"
	fontMono = "'IBM Plex Mono','SFMono-Regular',Consolas,'Liberation Mono',monospace"
	fontMark = "'Chakra Petch','Inter',Helvetica,Arial,sans-serif"
)

func accentColor(a Accent) string {
	switch a {
	case AccentOK:
		return colorOK
	case AccentWarn:
		return colorWarn
	case AccentHot:
		return colorHot
	case AccentCold:
		return colorCold
	default:
		return colorLabel
	}
}

type Rendered struct {
	Subject string
	HTML    string
	Text    string
}

type content struct {
	Accent      Accent
	Eyebrow     string
	Title       string
	Lead        string
	Body        []string
	Facts       []Fact
	ActionLabel string
	ActionURL   string
	Note        string
	Security    bool
}

func renderHTML(c content) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="pt-BR"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width,initial-scale=1">`)
	b.WriteString(`<meta name="color-scheme" content="light only"><meta name="supported-color-schemes" content="light only">`)
	b.WriteString(`<title>` + esc(plain(c.Title)) + `</title>`)
	b.WriteString(`<style>:root{color-scheme:light only;supported-color-schemes:light only}</style>`)
	b.WriteString(`<link href="https://fonts.googleapis.com/css2?family=Chakra+Petch:wght@500;600&family=IBM+Plex+Mono:wght@400&family=Inter:wght@200;300;400;500;600&display=swap" rel="stylesheet">`)
	b.WriteString(`</head><body style="margin:0;padding:0;background:` + colorPaper + `;">`)

	b.WriteString(`<div style="display:none;max-height:0;overflow:hidden;opacity:0;">` + esc(preheader(c)) + `</div>`)

	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:` +
		colorPaper + `;margin:0;padding:0;"><tr><td align="center" style="padding:32px 16px;">`)
	b.WriteString(`<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="width:100%;max-width:600px;">`)

	b.WriteString(`<tr><td style="padding:0 0 28px;font-family:` + fontMark +
		`;font-size:11px;font-weight:600;letter-spacing:.3em;text-transform:uppercase;color:` + colorInk + `;">HERMES</td></tr>`)

	b.WriteString(`<tr><td style="background:` + colorGlass + `;border:1px solid #FFFFFF;border-radius:20px;padding:34px 32px;">`)

	if c.Eyebrow != "" {
		dot := ""
		if c.Accent != AccentNeutral {
			dot = `<span style="display:inline-block;width:7px;height:7px;border-radius:50%;background:` +
				accentColor(c.Accent) + `;margin-right:8px;"></span>`
		}
		b.WriteString(`<p style="margin:0 0 14px;font-family:` + fontMark +
			`;font-size:10px;font-weight:500;letter-spacing:.26em;text-transform:uppercase;color:` + colorLabel + `;">` +
			dot + esc(c.Eyebrow) + `</p>`)
	}

	b.WriteString(`<h1 style="margin:0;font-family:` + fontSans +
		`;font-size:28px;line-height:1.12;font-weight:300;letter-spacing:-.035em;color:` + colorInk + `;">` +
		strongify(c.Title) + `</h1>`)

	if c.Lead != "" {
		b.WriteString(`<p style="margin:18px 0 0;font-family:` + fontSans +
			`;font-size:15px;line-height:1.6;font-weight:400;color:` + colorBody + `;">` + strongify(c.Lead) + `</p>`)
	}
	for _, para := range c.Body {
		b.WriteString(`<p style="margin:14px 0 0;font-family:` + fontSans +
			`;font-size:14px;line-height:1.62;color:` + colorBody + `;">` + strongify(para) + `</p>`)
	}

	if len(c.Facts) > 0 {
		b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:24px 0 0;">`)
		for i, fact := range c.Facts {
			border := "1px solid " + colorLine
			if i == len(c.Facts)-1 {
				border = "0"
			}
			font := fontSans
			if fact.Mono {
				font = fontMono
			}
			b.WriteString(`<tr><td style="padding:10px 12px 10px 0;border-bottom:` + border + `;font-family:` + fontMark +
				`;font-size:9.5px;font-weight:500;letter-spacing:.2em;text-transform:uppercase;color:` + colorLabel +
				`;vertical-align:top;white-space:nowrap;">` + esc(fact.Label) + `</td>`)
			b.WriteString(`<td style="padding:10px 0;border-bottom:` + border + `;font-family:` + font +
				`;font-size:13px;line-height:1.5;color:` + colorInk + `;text-align:right;">` + esc(fact.Value) + `</td></tr>`)
		}
		b.WriteString(`</table>`)
	}

	if c.ActionLabel != "" && c.ActionURL != "" {
		b.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 0;">`)
		b.WriteString(`<tr><td style="background:` + colorInk + `;border-radius:999px;">`)
		b.WriteString(`<a href="` + esc(c.ActionURL) + `" style="display:inline-block;padding:14px 30px;font-family:` + fontSans +
			`;font-size:13.5px;font-weight:600;letter-spacing:.01em;color:` + colorPaper + `;text-decoration:none;border-radius:999px;">` +
			esc(c.ActionLabel) + `</a></td></tr></table>`)
	}

	if c.Note != "" {
		b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:26px 0 0;">`)
		b.WriteString(`<tr><td style="border:1px solid ` + colorLine + `;border-radius:9px;padding:16px 18px;font-family:` + fontSans +
			`;font-size:12.5px;line-height:1.55;color:` + colorBody + `;">` + strongify(c.Note) + `</td></tr></table>`)
	}

	b.WriteString(`</td></tr>`)

	b.WriteString(`<tr><td style="padding:26px 4px 0;">`)
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr><td style="border-top:1px solid ` +
		colorLine + `;padding-top:16px;font-family:` + fontSans + `;font-size:11.5px;line-height:1.6;color:` + colorLabel + `;">`)
	if c.Security {
		b.WriteString(`Este é um aviso de segurança da sua conta e é enviado mesmo que você tenha dispensado os demais e-mails. ` +
			`Se não foi você, troque a senha e procure quem administra a instância.<br><br>`)
	} else {
		b.WriteString(`Você recebe este e-mail porque participa da operação no Hermes. ` +
			`As preferências de envio ficam em Configurações, na própria plataforma.<br><br>`)
	}
	b.WriteString(`<span style="font-family:` + fontMark +
		`;font-size:9.5px;font-weight:500;letter-spacing:.24em;text-transform:uppercase;">© 2026 Sylux Technologies</span>`)
	b.WriteString(`</td></tr></table></td></tr>`)

	b.WriteString(`</table></td></tr></table></body></html>`)
	return b.String()
}

func renderText(c content) string {
	var b strings.Builder
	b.WriteString("HERMES\n\n")
	if c.Eyebrow != "" {
		b.WriteString(strings.ToUpper(c.Eyebrow) + "\n")
	}
	b.WriteString(plain(c.Title) + "\n\n")
	if c.Lead != "" {
		b.WriteString(plain(c.Lead) + "\n\n")
	}
	for _, para := range c.Body {
		b.WriteString(plain(para) + "\n\n")
	}
	for _, fact := range c.Facts {
		b.WriteString(fact.Label + ": " + fact.Value + "\n")
	}
	if len(c.Facts) > 0 {
		b.WriteString("\n")
	}
	if c.ActionLabel != "" && c.ActionURL != "" {
		b.WriteString(plain(c.ActionLabel) + ": " + c.ActionURL + "\n\n")
	}
	if c.Note != "" {
		b.WriteString(plain(c.Note) + "\n\n")
	}
	if c.Security {
		b.WriteString("Aviso de segurança da conta. Se não foi você, troque a senha e avise quem administra a instância.\n")
	} else {
		b.WriteString("As preferências de envio ficam em Configurações, dentro da plataforma.\n")
	}
	b.WriteString("© 2026 Sylux Technologies\n")
	return b.String()
}

func preheader(c content) string {
	if c.Lead != "" {
		return plain(c.Lead)
	}
	return plain(c.Title)
}

func esc(s string) string { return html.EscapeString(s) }

func strongify(s string) string {
	parts := strings.Split(s, "**")
	var b strings.Builder
	for i, part := range parts {
		if i%2 == 1 {
			b.WriteString(`<strong style="font-weight:600;color:` + colorInk + `;">` + esc(part) + `</strong>`)
			continue
		}
		b.WriteString(esc(part))
	}
	return b.String()
}

func plain(s string) string { return strings.ReplaceAll(s, "**", "") }

func quantity(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
