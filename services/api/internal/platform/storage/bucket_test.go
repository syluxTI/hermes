package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

const bucketMaxSize = 8 << 20

func bucketConfig(t *testing.T) storage.BucketConfig {
	t.Helper()
	endpoint := strings.TrimSpace(os.Getenv("HERMES_TEST_BUCKET_ENDPOINT"))
	if endpoint == "" {
		t.Skip("HERMES_TEST_BUCKET_ENDPOINT não definida: teste de bucket ignorado")
	}
	return storage.BucketConfig{
		Endpoint:        endpoint,
		Bucket:          envOuPadrao("HERMES_TEST_BUCKET_NAME", "files"),
		AccessKeyID:     os.Getenv("HERMES_TEST_BUCKET_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("HERMES_TEST_BUCKET_SECRET_ACCESS_KEY"),
		Region:          envOuPadrao("HERMES_TEST_BUCKET_REGION", "auto"),
		URLStyle:        envOuPadrao("HERMES_TEST_BUCKET_URL_STYLE", "path"),
	}
}

func envOuPadrao(nome, padrao string) string {
	if valor := strings.TrimSpace(os.Getenv(nome)); valor != "" {
		return valor
	}
	return padrao
}

func novoBucket(t *testing.T, prefixo string) *storage.BucketStore {
	t.Helper()
	store, err := storage.NewBucket(withPrefix(bucketConfig(t), prefixo), bucketMaxSize)
	if err != nil {
		t.Fatalf("criação do armazenamento em bucket falhou: %v", err)
	}
	return store
}

func withPrefix(cfg storage.BucketConfig, prefixo string) storage.BucketConfig {
	cfg.Prefix = prefixo
	return cfg
}

func descartar(t *testing.T, store *storage.BucketStore, chaves ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, chave := range chaves {
			_ = store.Delete(context.Background(), chave)
		}
	})
}

func somaDe(conteudo []byte) string {
	soma := sha256.Sum256(conteudo)
	return hex.EncodeToString(soma[:])
}

func amostras() []struct {
	Nome     string
	Conteudo []byte
} {
	png := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte{0x00, 0x01}, 64)...)
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}, bytes.Repeat([]byte{0x7F}, 64)...)
	gif := append([]byte("GIF89a"), bytes.Repeat([]byte{0x21}, 64)...)
	mp4 := append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, bytes.Repeat([]byte{0x11}, 64)...)
	mp3 := append([]byte{'I', 'D', '3', 0x03, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0x55}, 64)...)
	pdf := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("1 0 obj\n"), 16)...)
	ooxml := append([]byte{'P', 'K', 0x03, 0x04}, bytes.Repeat([]byte{0x14, 0x00}, 64)...)
	xls := append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, bytes.Repeat([]byte{0x00}, 64)...)

	return []struct {
		Nome     string
		Conteudo []byte
	}{
		{"png", png},
		{"jpeg", jpeg},
		{"gif", gif},
		{"mp4", mp4},
		{"mp3", mp3},
		{"pdf", pdf},
		{"docx_xlsx_pptx", ooxml},
		{"xls_biff", xls},
		{"xml", []byte(`<?xml version="1.0" encoding="UTF-8"?><Workbook><Row>1</Row></Workbook>`)},
		{"csv", []byte("data;descricao;valor\n2026-01-02;Teste;10,00\n")},
		{"binario_opaco", bytes.Repeat([]byte{0x00, 0xFF, 0xFE, 0x01}, 64)},
		{"utf8_com_acento", []byte("Histórico: MANUTENÇÃO, JOÃO, CRÉDITO, CARTÕES — ação 1/2")},
		{"bytes_nulos", append([]byte("inicio\x00meio\x00fim"), 0x00)},
		{"um_byte", []byte{0x7A}},
	}
}

func TestBucketIdaEVoltaPorFamiliaDeArquivo(t *testing.T) {
	store := novoBucket(t, "familias")
	ctx := context.Background()

	for _, amostra := range amostras() {
		t.Run(amostra.Nome, func(t *testing.T) {
			chave, soma, tamanho, err := store.Put(ctx, bytes.NewReader(amostra.Conteudo))
			if err != nil {
				t.Fatalf("gravação falhou: %v", err)
			}
			descartar(t, store, chave)

			if soma != somaDe(amostra.Conteudo) {
				t.Fatalf("hash devolvido %s não corresponde ao conteúdo", soma)
			}
			if tamanho != int64(len(amostra.Conteudo)) {
				t.Fatalf("tamanho %d difere do conteúdo %d", tamanho, len(amostra.Conteudo))
			}
			if medido, err := store.Stat(ctx, chave); err != nil || medido != tamanho {
				t.Fatalf("Stat devolveu %d (erro %v), esperado %d", medido, err, tamanho)
			}

			leitor, err := store.Open(ctx, chave)
			if err != nil {
				t.Fatalf("leitura falhou: %v", err)
			}
			defer func() { _ = leitor.Close() }()
			lido, err := io.ReadAll(leitor)
			if err != nil {
				t.Fatalf("leitura do conteúdo falhou: %v", err)
			}
			if !bytes.Equal(lido, amostra.Conteudo) {
				t.Fatalf("conteúdo difere do original (%d bytes lidos, %d esperados)",
					len(lido), len(amostra.Conteudo))
			}
			if err := store.Verify(ctx, chave); err != nil {
				t.Fatalf("verificação falhou: %v", err)
			}
		})
	}
}

func TestBucketLeituraParcialComPosicionamento(t *testing.T) {
	store := novoBucket(t, "posicionamento")
	ctx := context.Background()
	conteudo := []byte("0123456789abcdefghijklmnopqrstuvwxyz")

	chave, _, _, err := store.Put(ctx, bytes.NewReader(conteudo))
	if err != nil {
		t.Fatalf("gravação falhou: %v", err)
	}
	descartar(t, store, chave)

	leitor, err := store.Open(ctx, chave)
	if err != nil {
		t.Fatalf("leitura falhou: %v", err)
	}
	defer func() { _ = leitor.Close() }()
	if _, err := leitor.Seek(10, io.SeekStart); err != nil {
		t.Fatalf("posicionamento falhou: %v", err)
	}
	resto, err := io.ReadAll(leitor)
	if err != nil {
		t.Fatalf("leitura após posicionamento falhou: %v", err)
	}
	if string(resto) != "abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("conteúdo após posicionamento inesperado: %q", resto)
	}
}

func TestBucketMesmoConteudoNaoReescreve(t *testing.T) {
	store := novoBucket(t, "dedup")
	ctx := context.Background()
	conteudo := []byte("extrato identico enviado duas vezes para o bucket")

	primeira, soma1, tamanho1, err := store.Put(ctx, bytes.NewReader(conteudo))
	if err != nil {
		t.Fatalf("primeira gravação falhou: %v", err)
	}
	descartar(t, store, primeira)
	segunda, soma2, tamanho2, err := store.Put(ctx, bytes.NewReader(conteudo))
	if err != nil {
		t.Fatalf("segunda gravação falhou: %v", err)
	}
	if primeira != segunda || soma1 != soma2 || tamanho1 != tamanho2 {
		t.Fatalf("gravações idênticas divergiram: %s/%s", primeira, segunda)
	}
}

func TestBucketPrefixosSaoIsoladosEntreSi(t *testing.T) {
	ctx := context.Background()
	ingestao := novoBucket(t, "ingestao")
	biblioteca := novoBucket(t, "biblioteca")
	conteudo := []byte("mesmo arquivo em dois acervos distintos do bucket")

	chaveIngestao, _, _, err := ingestao.Put(ctx, bytes.NewReader(conteudo))
	if err != nil {
		t.Fatalf("gravação na ingestão falhou: %v", err)
	}
	descartar(t, ingestao, chaveIngestao)
	chaveBiblioteca, _, _, err := biblioteca.Put(ctx, bytes.NewReader(conteudo))
	if err != nil {
		t.Fatalf("gravação na biblioteca falhou: %v", err)
	}
	descartar(t, biblioteca, chaveBiblioteca)

	if chaveIngestao != chaveBiblioteca {
		t.Fatal("o endereço por conteúdo deveria ser o mesmo nos dois acervos")
	}
	if err := ingestao.Delete(ctx, chaveIngestao); err != nil {
		t.Fatalf("descarte da ingestão falhou: %v", err)
	}
	if _, err := ingestao.Stat(ctx, chaveIngestao); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("documento da ingestão deveria ter sumido, erro foi %v", err)
	}
	if _, err := biblioteca.Stat(ctx, chaveBiblioteca); err != nil {
		t.Fatalf("o original da biblioteca não pode ser alcançado pelo descarte da ingestão: %v", err)
	}
	if err := biblioteca.Verify(ctx, chaveBiblioteca); err != nil {
		t.Fatalf("verificação do original da biblioteca falhou: %v", err)
	}
}

func TestBucketOcorrenciasAdversas(t *testing.T) {
	store := novoBucket(t, "adversos")
	ctx := context.Background()

	t.Run("conteúdo vazio é recusado", func(t *testing.T) {
		if _, _, _, err := store.Put(ctx, bytes.NewReader(nil)); err == nil {
			t.Fatal("conteúdo vazio deveria ser recusado")
		}
	})

	t.Run("acima do limite devolve ErrTooLarge", func(t *testing.T) {
		grande := bytes.Repeat([]byte{0x41}, bucketMaxSize+1)
		if _, _, _, err := store.Put(ctx, bytes.NewReader(grande)); !errors.Is(err, storage.ErrTooLarge) {
			t.Fatalf("esperava ErrTooLarge, veio %v", err)
		}
	})

	t.Run("exatamente no limite é aceito e volta íntegro", func(t *testing.T) {
		limite := bytes.Repeat([]byte{0x42}, bucketMaxSize)
		chave, _, tamanho, err := store.Put(ctx, bytes.NewReader(limite))
		if err != nil {
			t.Fatalf("conteúdo no limite deveria ser aceito: %v", err)
		}
		descartar(t, store, chave)
		if tamanho != bucketMaxSize {
			t.Fatalf("tamanho %d diferente do limite", tamanho)
		}
		if err := store.Verify(ctx, chave); err != nil {
			t.Fatalf("verificação no limite falhou: %v", err)
		}
	})

	t.Run("leitor que falha no meio não grava nada", func(t *testing.T) {
		falho := io.MultiReader(bytes.NewReader([]byte("comeco valido")), leitorComFalha{})
		if _, _, _, err := store.Put(ctx, falho); err == nil {
			t.Fatal("falha de leitura deveria abortar a gravação")
		}
		chave, err := storage.KeyFor(somaDe([]byte("comeco valido")))
		if err != nil {
			t.Fatalf("montagem da chave falhou: %v", err)
		}
		if _, err := store.Stat(ctx, chave); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("nada deveria ter sido gravado, erro foi %v", err)
		}
	})

	t.Run("contexto cancelado não grava", func(t *testing.T) {
		cancelado, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, _, err := store.Put(cancelado, bytes.NewReader([]byte("conteudo"))); !errors.Is(err, context.Canceled) {
			t.Fatalf("esperava context.Canceled, veio %v", err)
		}
	})

	t.Run("leitor nulo é recusado", func(t *testing.T) {
		if _, _, _, err := store.Put(ctx, nil); err == nil {
			t.Fatal("leitor nulo deveria ser recusado")
		}
	})

	chavesInvalidas := map[string]string{
		"vazia":                "",
		"sem prefixo":          "ab/cd/" + strings.Repeat("a", 64),
		"travessia":            "sha256/../../etc/passwd",
		"travessia codificada": "sha256/%2e%2e/%2e%2e/etc/passwd",
		"hash curto":           "sha256/ab/cd/" + strings.Repeat("a", 63),
		"hash longo":           "sha256/ab/cd/" + strings.Repeat("a", 65),
		"hash nao hex":         "sha256/zz/cd/" + strings.Repeat("z", 64),
		"maiuscula":            "sha256/AB/CD/" + strings.Repeat("A", 64),
		"diretorio divergente": "sha256/ff/ff/" + strings.Repeat("a", 64),
		"barra invertida":      `sha256\ab\cd\` + strings.Repeat("a", 64),
		"nulo embutido":        "sha256/ab/cd/" + strings.Repeat("a", 63) + "\x00",
		"consulta embutida":    "sha256/ab/cd/" + strings.Repeat("a", 64) + "?versionId=1",
	}
	for nome, chave := range chavesInvalidas {
		t.Run("chave inválida: "+nome, func(t *testing.T) {
			if _, err := store.Open(ctx, chave); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Open deveria recusar com ErrInvalidKey, veio %v", err)
			}
			if _, err := store.Stat(ctx, chave); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Stat deveria recusar com ErrInvalidKey, veio %v", err)
			}
			if err := store.Delete(ctx, chave); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Delete deveria recusar com ErrInvalidKey, veio %v", err)
			}
			if err := store.Verify(ctx, chave); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Verify deveria recusar com ErrInvalidKey, veio %v", err)
			}
		})
	}

	t.Run("chave inexistente devolve ErrNotFound", func(t *testing.T) {
		ausente, err := storage.KeyFor(somaDe([]byte("nunca gravado no bucket")))
		if err != nil {
			t.Fatalf("montagem da chave falhou: %v", err)
		}
		if _, err := store.Open(ctx, ausente); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("Open: esperava ErrNotFound, veio %v", err)
		}
		if _, err := store.Stat(ctx, ausente); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("Stat: esperava ErrNotFound, veio %v", err)
		}
		if err := store.Delete(ctx, ausente); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("Delete: esperava ErrNotFound, veio %v", err)
		}
		if err := store.Verify(ctx, ausente); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("Verify: esperava ErrNotFound, veio %v", err)
		}
	})
}

func TestBucketCredencialInvalidaNaoGrava(t *testing.T) {
	base := bucketConfig(t)
	ctx := context.Background()

	casos := map[string]func(storage.BucketConfig) storage.BucketConfig{
		"segredo errado": func(c storage.BucketConfig) storage.BucketConfig {
			c.SecretAccessKey = c.SecretAccessKey + "errado"
			return c
		},
		"chave de acesso inexistente": func(c storage.BucketConfig) storage.BucketConfig {
			c.AccessKeyID = "inexistente"
			return c
		},
	}
	for nome, ajustar := range casos {
		t.Run(nome, func(t *testing.T) {
			cfg := ajustar(withPrefix(base, "credencial"))
			store, err := storage.NewBucket(cfg, bucketMaxSize)
			if err != nil {
				t.Fatalf("criação falhou: %v", err)
			}
			_, _, _, err = store.Put(ctx, bytes.NewReader([]byte("nao deveria entrar")))
			if err == nil {
				t.Fatal("credencial inválida não pode gravar no bucket")
			}
			if !strings.Contains(err.Error(), "credencial do bucket inválida") {
				t.Fatalf("o erro precisa dizer que a credencial foi recusada, veio: %v", err)
			}
			if strings.Contains(err.Error(), cfg.SecretAccessKey) {
				t.Fatal("o segredo do bucket vazou na mensagem de erro")
			}
		})
	}
}

func TestBucketGravacaoConcorrenteDoMesmoConteudo(t *testing.T) {
	store := novoBucket(t, "concorrencia")
	ctx := context.Background()
	conteudo := []byte("mesmo arquivo chegando de varios processos ao mesmo tempo no bucket")

	const paralelas = 8
	chaves := make([]string, paralelas)
	erros := make([]error, paralelas)
	var wg sync.WaitGroup
	for i := range paralelas {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			chave, _, _, err := store.Put(ctx, bytes.NewReader(conteudo))
			chaves[i], erros[i] = chave, err
		}(i)
	}
	wg.Wait()

	for i, err := range erros {
		if err != nil {
			t.Fatalf("gravação concorrente %d falhou: %v", i, err)
		}
		if chaves[i] != chaves[0] {
			t.Fatalf("gravação %d devolveu chave divergente: %s", i, chaves[i])
		}
	}
	descartar(t, store, chaves[0])
	if err := store.Verify(ctx, chaves[0]); err != nil {
		t.Fatalf("conteúdo corrompido após gravação concorrente: %v", err)
	}
}

func TestBucketConfiguracaoInvalidaERecusada(t *testing.T) {
	validas := storage.BucketConfig{
		Endpoint: "https://bucket.exemplo", Bucket: "files",
		AccessKeyID: "chave", SecretAccessKey: "segredo", Prefix: "acervo",
	}
	casos := map[string]storage.BucketConfig{
		"sem endpoint":        {Bucket: "files", AccessKeyID: "a", SecretAccessKey: "b", Prefix: "acervo"},
		"sem bucket":          {Endpoint: "https://x", AccessKeyID: "a", SecretAccessKey: "b", Prefix: "acervo"},
		"sem chave de acesso": {Endpoint: "https://x", Bucket: "files", SecretAccessKey: "b", Prefix: "acervo"},
		"sem segredo":         {Endpoint: "https://x", Bucket: "files", AccessKeyID: "a", Prefix: "acervo"},
		"endpoint sem host":   {Endpoint: "https://", Bucket: "files", AccessKeyID: "a", SecretAccessKey: "b", Prefix: "acervo"},
		"prefixo com espaço":  withPrefix(validas, "acervo invalido"),
		"prefixo maiúsculo":   withPrefix(validas, "Acervo"),
		"prefixo vazio":       withPrefix(validas, ""),
	}
	for nome, cfg := range casos {
		t.Run(nome, func(t *testing.T) {
			if _, err := storage.NewBucket(cfg, bucketMaxSize); err == nil {
				t.Fatal("configuração inválida deveria ser recusada")
			}
		})
	}
	if _, err := storage.NewBucket(validas, 0); err == nil {
		t.Fatal("limite zero deveria ser recusado")
	}
	if _, err := storage.NewBucket(validas, bucketMaxSize); err != nil {
		t.Fatalf("configuração válida foi recusada: %v", err)
	}
}

func TestBucketRespostasAdversasDoProvedor(t *testing.T) {
	ctx := context.Background()
	conteudo := []byte("conteudo de prova para respostas adversas")
	chave, err := storage.KeyFor(somaDe(conteudo))
	if err != nil {
		t.Fatalf("montagem da chave falhou: %v", err)
	}

	casos := []struct {
		nome      string
		handler   http.HandlerFunc
		esperado  error
		contendo  string
		soLeitura bool
	}{
		{
			nome: "403 sem corpo",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
			},
			contendo: "credencial do bucket inválida",
		},
		{
			nome: "500 com XML de erro na gravação",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`<Error><Code>InternalError</Code><Message>tente de novo</Message></Error>`))
			},
			contendo: "InternalError: tente de novo",
		},
		{
			nome: "objeto existente com tamanho divergente",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "999")
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(http.StatusOK)
			},
			esperado: storage.ErrCorrupted,
		},
		{
			nome: "503 com página HTML de WAF",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`<html><body>Service Unavailable</body></html>`))
			},
			contendo: "HTTP 503",
		},
		{
			nome: "200 com conteúdo trocado",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "41")
					w.WriteHeader(http.StatusOK)
					return
				}
				_, _ = w.Write([]byte("conteudo completamente diferente do pedido"))
			},
			esperado:  storage.ErrCorrupted,
			soLeitura: true,
		},
		{
			nome: "200 com corpo vazio",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "0")
				}
				w.WriteHeader(http.StatusOK)
			},
			esperado:  storage.ErrCorrupted,
			soLeitura: true,
		},
		{
			nome: "HEAD com Content-Length ilegível",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "muitos")
				w.WriteHeader(http.StatusOK)
			},
			contendo:  "indisponível",
			soLeitura: true,
		},
	}

	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			servidor := httptest.NewServer(caso.handler)
			defer servidor.Close()
			store, err := storage.NewBucket(storage.BucketConfig{
				Endpoint: servidor.URL, Bucket: "files", AccessKeyID: "chave",
				SecretAccessKey: "segredo", Prefix: "adversos",
				HTTPClient: &http.Client{Timeout: 10 * time.Second},
			}, bucketMaxSize)
			if err != nil {
				t.Fatalf("criação falhou: %v", err)
			}

			var obtido error
			if caso.nome == "HEAD com Content-Length ilegível" {
				_, obtido = store.Stat(ctx, chave)
			} else if caso.soLeitura {
				obtido = store.Verify(ctx, chave)
			} else {
				_, _, _, obtido = store.Put(ctx, bytes.NewReader(conteudo))
			}
			if obtido == nil {
				t.Fatal("resposta adversa deveria produzir erro")
			}
			if caso.esperado != nil && !errors.Is(obtido, caso.esperado) {
				t.Fatalf("esperava %v, veio %v", caso.esperado, obtido)
			}
			if caso.contendo != "" && !strings.Contains(obtido.Error(), caso.contendo) {
				t.Fatalf("erro deveria conter %q, veio: %v", caso.contendo, obtido)
			}
		})
	}

	t.Run("servidor que nunca responde respeita o cancelamento", func(t *testing.T) {
		bloqueado := make(chan struct{})
		servidor := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			<-bloqueado
		}))
		defer func() {
			close(bloqueado)
			servidor.Close()
		}()
		store, err := storage.NewBucket(storage.BucketConfig{
			Endpoint: servidor.URL, Bucket: "files", AccessKeyID: "chave",
			SecretAccessKey: "segredo", Prefix: "adversos",
		}, bucketMaxSize)
		if err != nil {
			t.Fatalf("criação falhou: %v", err)
		}
		comPrazo, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		inicio := time.Now()
		if _, err := store.Stat(comPrazo, chave); err == nil {
			t.Fatal("requisição sem resposta deveria falhar")
		}
		if decorrido := time.Since(inicio); decorrido > 5*time.Second {
			t.Fatalf("o cancelamento demorou demais: %s", decorrido)
		}
	})

	t.Run("endpoint inexistente devolve indisponível", func(t *testing.T) {
		store, err := storage.NewBucket(storage.BucketConfig{
			Endpoint: "http://127.0.0.1:9", Bucket: "files", AccessKeyID: "chave",
			SecretAccessKey: "segredo", Prefix: "adversos",
			HTTPClient: &http.Client{Timeout: 3 * time.Second},
		}, bucketMaxSize)
		if err != nil {
			t.Fatalf("criação falhou: %v", err)
		}
		if _, err := store.Stat(ctx, chave); err == nil || !strings.Contains(err.Error(), "indisponível") {
			t.Fatalf("esperava bucket indisponível, veio %v", err)
		}
	})
}

func TestBucketAssinaturaSegueOVetorOficialDaAWS(t *testing.T) {
	recebidas := make(chan string, 1)
	servidor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case recebidas <- r.Header.Get("Authorization"):
		default:
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer servidor.Close()

	store, err := storage.NewBucket(storage.BucketConfig{
		Endpoint:        servidor.URL,
		Bucket:          "files",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
		Region:          "us-east-1",
		Prefix:          "acervo",
		Now:             func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) },
	}, bucketMaxSize)
	if err != nil {
		t.Fatalf("criação falhou: %v", err)
	}

	chave, err := storage.KeyFor(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatalf("montagem da chave falhou: %v", err)
	}
	if _, err := store.Stat(context.Background(), chave); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("esperava ErrNotFound, veio %v", err)
	}

	autorizacao := <-recebidas
	for _, esperado := range []string{
		"AWS4-HMAC-SHA256",
		"Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request",
		"SignedHeaders=host;x-amz-content-sha256;x-amz-date",
		"Signature=",
	} {
		if !strings.Contains(autorizacao, esperado) {
			t.Fatalf("cabeçalho Authorization sem %q: %s", esperado, autorizacao)
		}
	}
	if strings.Contains(autorizacao, "wJalrXUtnFEMI") {
		t.Fatal("o segredo apareceu no cabeçalho de autorização")
	}
}

type leitorComFalha struct{}

func (leitorComFalha) Read([]byte) (int, error) {
	return 0, errors.New("falha de leitura simulada no meio do arquivo")
}

var _ = fmt.Sprintf
