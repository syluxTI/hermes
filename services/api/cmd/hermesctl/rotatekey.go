package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/sylux/hermes/services/api/internal/platform/crypto"
	"github.com/sylux/hermes/services/api/internal/platform/keyrotation"
)

func runRotateKey(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rotate-encryption-key", flag.ExitOnError)
	url := fs.String("url", "", "url de conexão administrativa")
	fromVersion := fs.Int("from", 0, "versão da chave atual dos registros (padrão: a anterior à vigente)")
	toVersion := fs.Int("to", 0, "versão da chave nova (padrão: HERMES_ENCRYPTION_KEY_VERSION)")
	batch := fs.Int("batch", 200, "linhas recifradas por transação")
	actor := fs.String("actor", "", "quem está executando a rotação, para a trilha")
	dryRun := fs.Bool("dry-run", false, "apenas conta e confere, sem gravar")
	if err := fs.Parse(args); err != nil {
		return err
	}

	newKey := strings.TrimSpace(os.Getenv("HERMES_ENCRYPTION_KEY"))
	oldKey := strings.TrimSpace(os.Getenv("HERMES_ENCRYPTION_KEY_PREVIOUS"))
	if newKey == "" {
		return errors.New("HERMES_ENCRYPTION_KEY não definida: ela precisa conter a chave NOVA")
	}
	if oldKey == "" {
		return errors.New("HERMES_ENCRYPTION_KEY_PREVIOUS não definida: ela precisa conter a chave ANTIGA, " +
			"sem a qual nada pode ser decifrado e a rotação perderia todos os segredos")
	}
	if newKey == oldKey {
		return errors.New("a chave nova e a anterior são idênticas: não há o que rotacionar")
	}

	target := *toVersion
	if target == 0 {
		target = envInt("HERMES_ENCRYPTION_KEY_VERSION", crypto.KeyVersion+1)
	}
	source := *fromVersion
	if source == 0 {
		source = target - 1
	}

	cipher, err := crypto.NewVersionedCipher(newKey, target, map[int]string{source: oldKey})
	if err != nil {
		return err
	}

	who := strings.TrimSpace(*actor)
	if who == "" {
		who = strings.TrimSpace(os.Getenv("USERNAME"))
	}

	connURL, err := adminURL(*url)
	if err != nil {
		return err
	}
	conn, err := connect(ctx, connURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()

	fmt.Printf("rotação da chave de criptografia: versão %d para %d\n", source, target)
	result, err := keyrotation.Run(ctx, conn, cipher, keyrotation.Options{
		FromVersion: source,
		ToVersion:   target,
		Batch:       *batch,
		Actor:       who,
		DryRun:      *dryRun,
		Progress:    func(format string, args ...any) { fmt.Printf(format+"\n", args...) },
	})
	if err != nil {
		return err
	}

	total := 0
	for _, count := range result.Pending {
		total += count
	}
	switch {
	case total == 0:
		fmt.Println("nada a recifrar: nenhuma linha na versão de origem")
	case result.DryRun:
		fmt.Printf("ensaio: %d linha(s) seriam recifradas; nada foi gravado\n", total)
	default:
		fmt.Printf("rotação concluída em %s. Remova HERMES_ENCRYPTION_KEY_PREVIOUS e mantenha "+
			"HERMES_ENCRYPTION_KEY_VERSION=%d nos serviços.\n", result.Elapsed.Round(1e6), target)
	}
	return nil
}

func envInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	var value int
	if _, err := fmt.Sscanf(raw, "%d", &value); err != nil || value < 1 {
		return fallback
	}
	return value
}
