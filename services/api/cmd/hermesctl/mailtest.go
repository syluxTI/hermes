package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/platform/mail"
)

func runMailTest(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mail-test", flag.ExitOnError)
	to := fs.String("to", "", "endereço de destino")
	name := fs.String("name", "", "nome do destinatário")
	template := fs.String("template", "account.welcome", "modelo do catálogo")
	base := fs.String("base-url", "", "base dos links; padrão HERMES_APP_BASE_URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*to) == "" {
		return errors.New("informe -to com o endereço de destino")
	}
	tpl, known := notify.Lookup(*template)
	if !known {
		return fmt.Errorf("modelo desconhecido: %s", *template)
	}

	key := strings.TrimSpace(os.Getenv("HERMES_BREVO_API_KEY"))
	if key == "" {
		return errors.New("HERMES_BREVO_API_KEY não está no ambiente: este comando não lê o cofre da instância")
	}
	from := envOrDefault("HERMES_MAIL_FROM", "no-reply@sylux.com.br")
	fromName := envOrDefault("HERMES_MAIL_FROM_NAME", "Hermes")
	baseURL := strings.TrimRight(firstNonEmpty(*base, os.Getenv("HERMES_APP_BASE_URL"), "https://hermes.sylux.com.br"), "/")

	req := notify.Request{
		Template:   tpl.Key,
		To:         notify.Recipient{Name: strings.TrimSpace(*name), Email: strings.TrimSpace(*to)},
		Vars:       sampleVars(tpl),
		Facts:      sampleFacts(tpl),
		ActionPath: "/visao-geral",
	}
	rendered, err := notify.Render(req, baseURL)
	if err != nil {
		return fmt.Errorf("render do modelo falhou: %w", err)
	}

	sender := mail.NewBrevo(mail.BrevoOptions{APIKey: key, Timeout: 30 * time.Second})
	if sender == nil {
		return errors.New("chave vazia depois do trim")
	}
	result, err := sender.Send(ctx, mail.Message{
		From:    mail.Address{Name: fromName, Email: from},
		To:      []mail.Address{{Name: req.To.Name, Email: req.To.Email}},
		Subject: rendered.Subject,
		HTML:    rendered.HTML,
		Text:    rendered.Text,
		Tags:    []string{"hermesctl", tpl.Key},
		Headers: map[string]string{"X-Hermes-Template": tpl.Key},
	})
	if err != nil {
		return fmt.Errorf("o provedor recusou o envio: %w", err)
	}
	fmt.Printf("enviado\nmodelo: %s\nassunto: %s\nde: %s <%s>\npara: %s\nidentificador do provedor: %s\n",
		tpl.Key, rendered.Subject, fromName, from, req.To.Email, result.MessageID)
	fmt.Println("\nEste comando NÃO grava em email_messages: ele prova a credencial e a entrega, não o fluxo da aplicação.")
	return nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
