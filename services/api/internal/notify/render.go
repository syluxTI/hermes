package notify

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"
)

func Render(req Request, baseURL string) (Rendered, error) {
	if err := req.validate(); err != nil {
		return Rendered{}, err
	}
	tpl := catalog[req.Template]
	vars := req.Vars
	if vars == nil {
		vars = map[string]string{}
	}

	subject, err := interpolate(req.Template+".subject", tpl.Subject, vars)
	if err != nil {
		return Rendered{}, err
	}
	title, err := interpolate(req.Template+".title", tpl.Title, vars)
	if err != nil {
		return Rendered{}, err
	}
	lead, err := interpolate(req.Template+".lead", tpl.Lead, vars)
	if err != nil {
		return Rendered{}, err
	}
	note, err := interpolate(req.Template+".note", tpl.Note, vars)
	if err != nil {
		return Rendered{}, err
	}
	body := make([]string, 0, len(tpl.Body))
	for i, para := range tpl.Body {
		text, err := interpolate(fmt.Sprintf("%s.body[%d]", req.Template, i), para, vars)
		if err != nil {
			return Rendered{}, err
		}
		body = append(body, text)
	}

	c := content{
		Accent:      tpl.Accent,
		Eyebrow:     tpl.Eyebrow,
		Title:       title,
		Lead:        lead,
		Body:        body,
		Facts:       req.Facts,
		ActionLabel: tpl.ActionLabel,
		ActionURL:   actionURL(baseURL, req.ActionPath),
		Note:        note,
		Security:    tpl.Security,
	}
	if c.ActionURL == "" {
		c.ActionLabel = ""
	}
	return Rendered{Subject: subject, HTML: renderHTML(c), Text: renderText(c)}, nil
}

func interpolate(name, text string, vars map[string]string) (string, error) {
	if text == "" || !strings.Contains(text, "{{") {
		return text, nil
	}
	parsed, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("modelo %s inválido: %w", name, err)
	}
	var out bytes.Buffer
	if err := parsed.Execute(&out, vars); err != nil {
		return "", fmt.Errorf("modelo %s não pôde ser preenchido: %w", name, err)
	}
	return out.String(), nil
}

func actionURL(baseURL, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		return path
	}
	return strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(path, "/")
}
