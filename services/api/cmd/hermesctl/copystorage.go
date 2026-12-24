package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/platform/storagecopy"
)

var acervos = []string{"operational", "documents"}

func runCopyStorage(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("copy-storage", flag.ExitOnError)
	de := fs.String("from", "volume", "origem: volume ou bucket")
	para := fs.String("to", "bucket", "destino: volume ou bucket")
	raiz := fs.String("root", "", "raiz do volume (padrão: HERMES_STORAGE_ROOT)")
	acervo := fs.String("realm", "all", "acervo: operational, documents ou all")
	trabalhadores := fs.Int("workers", 4, "cópias simultâneas (1 a 64)")
	ensaio := fs.Bool("dry-run", false, "enumera e confere a origem sem gravar nada no destino")
	conferir := fs.Bool("verify", false, "reconfere também o que já estava no destino")
	limite := fs.Int("limit", 0, "para depois de N objetos por acervo (0 = sem limite)")
	somenteComparar := fs.Bool("compare", false, "apenas compara os dois acervos e lista o que falta")
	maxMB := fs.Int("max-mb", 0, "tamanho máximo por objeto em MB (padrão: HERMES_STORAGE_MAX_UPLOAD_MB ou 64)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	origemTipo := strings.ToLower(strings.TrimSpace(*de))
	destinoTipo := strings.ToLower(strings.TrimSpace(*para))
	if origemTipo == destinoTipo {
		return fmt.Errorf("origem e destino são iguais (%s): informe -from e -to diferentes", origemTipo)
	}
	for _, tipo := range []string{origemTipo, destinoTipo} {
		if tipo != storage.DriverVolume && tipo != storage.DriverBucket {
			return fmt.Errorf("tipo de armazenamento %q desconhecido: use volume ou bucket", tipo)
		}
	}

	escolhidos := acervos
	if alvo := strings.ToLower(strings.TrimSpace(*acervo)); alvo != "all" {
		encontrado := false
		for _, nome := range acervos {
			if nome == alvo {
				encontrado, escolhidos = true, []string{alvo}
			}
		}
		if !encontrado {
			return fmt.Errorf("acervo %q desconhecido: use operational, documents ou all", alvo)
		}
	}

	volumeRaiz := strings.TrimSpace(*raiz)
	if volumeRaiz == "" {
		volumeRaiz = strings.TrimSpace(os.Getenv("HERMES_STORAGE_ROOT"))
	}
	if volumeRaiz == "" {
		return errors.New("informe -root ou defina HERMES_STORAGE_ROOT com a raiz do volume")
	}

	tamanhoMax := int64(*maxMB) << 20
	if tamanhoMax <= 0 {
		tamanhoMax = int64(envInt("HERMES_STORAGE_MAX_UPLOAD_MB", 64)) << 20
	}

	bucketBase := storage.BucketConfig{
		Endpoint:        strings.TrimSpace(os.Getenv("BUCKET_ENDPOINT")),
		Bucket:          strings.TrimSpace(os.Getenv("BUCKET_NAME")),
		AccessKeyID:     strings.TrimSpace(os.Getenv("BUCKET_ACCESS_KEY_ID")),
		SecretAccessKey: strings.TrimSpace(os.Getenv("BUCKET_SECRET_ACCESS_KEY")),
		Region:          envOuPadrao("BUCKET_REGION", "auto"),
		URLStyle:        envOuPadrao("BUCKET_URL_STYLE", storage.URLStyleVirtualHost),
	}

	abrir := func(tipo, nomeAcervo string) (storagecopy.Source, error) {
		if tipo == storage.DriverVolume {
			caminho := volumeRaiz
			if nomeAcervo == "documents" {
				caminho = filepath.Join(volumeRaiz, "documents")
			}
			return storage.New(caminho, tamanhoMax)
		}
		cfg := bucketBase
		cfg.Prefix = nomeAcervo
		return storage.NewBucket(cfg, tamanhoMax)
	}

	fmt.Printf("cópia de acervo: %s para %s\n", origemTipo, destinoTipo)
	if *ensaio {
		fmt.Println("ENSAIO: nada será gravado no destino")
	}

	totalFalhas := 0
	for _, nomeAcervo := range escolhidos {
		origem, err := abrir(origemTipo, nomeAcervo)
		if err != nil {
			return fmt.Errorf("acervo %s na origem: %w", nomeAcervo, err)
		}
		destino, err := abrir(destinoTipo, nomeAcervo)
		if err != nil {
			return fmt.Errorf("acervo %s no destino: %w", nomeAcervo, err)
		}

		fmt.Printf("\nacervo %s\n  origem:  %s\n  destino: %s\n", nomeAcervo, origem.Root(), destino.Root())

		if *somenteComparar {
			faltando, divergentes, err := storagecopy.Compare(ctx, origem, destino)
			if err != nil {
				return fmt.Errorf("acervo %s: %w", nomeAcervo, err)
			}
			fmt.Printf("  %d objeto(s) ausente(s) no destino, %d com tamanho divergente\n",
				len(faltando), len(divergentes))
			for _, chave := range primeiros(faltando, 10) {
				fmt.Printf("    ausente:     %s\n", chave)
			}
			for _, chave := range primeiros(divergentes, 10) {
				fmt.Printf("    divergente:  %s\n", chave)
			}
			totalFalhas += len(divergentes)
			continue
		}

		resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{
			Workers:   *trabalhadores,
			DryRun:    *ensaio,
			Verify:    *conferir,
			StopAfter: *limite,
			Progress:  func(formato string, args ...any) { fmt.Printf(formato+"\n", args...) },
		})
		verbo := "copiado(s)"
		if *ensaio {
			verbo = "a copiar"
		}
		fmt.Printf("  %d enumerado(s), %d %s, %d já presente(s), %d com falha, %.1f MB em %s\n",
			resultado.Listed, resultado.Copied, verbo, resultado.Skipped, resultado.Failed,
			float64(resultado.BytesRead)/(1<<20), resultado.Elapsed.Round(1e6))
		for _, falha := range primeirasFalhas(resultado.Failures, 10) {
			fmt.Printf("    FALHA %s: %s\n", falha.Key, falha.Reason)
		}
		if len(resultado.Failures) > 10 {
			fmt.Printf("    ... e mais %d falha(s)\n", len(resultado.Failures)-10)
		}
		totalFalhas += resultado.Failed
		if err != nil {
			return fmt.Errorf("acervo %s: %w", nomeAcervo, err)
		}
	}

	if totalFalhas > 0 {
		return fmt.Errorf("%d objeto(s) não puderam ser copiados: nada foi removido da origem", totalFalhas)
	}
	if *somenteComparar {
		fmt.Println("\ncomparação concluída")
		return nil
	}
	if *ensaio {
		fmt.Println("\nensaio concluído: nada foi gravado")
		return nil
	}
	fmt.Println("\ncópia concluída. A origem não foi alterada: confira com -compare antes de remover qualquer coisa.")
	return nil
}

func primeiros(itens []string, n int) []string {
	if len(itens) > n {
		return itens[:n]
	}
	return itens
}

func primeirasFalhas(itens []storagecopy.Failure, n int) []storagecopy.Failure {
	if len(itens) > n {
		return itens[:n]
	}
	return itens
}

func envOuPadrao(nome, padrao string) string {
	if valor := strings.TrimSpace(os.Getenv(nome)); valor != "" {
		return valor
	}
	return padrao
}
