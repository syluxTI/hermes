package storagecopy_test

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
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/storage"
	"github.com/sylux/hermes/services/api/internal/platform/storagecopy"
)

const maxSize = 8 << 20

func somaDe(conteudo []byte) string {
	soma := sha256.Sum256(conteudo)
	return hex.EncodeToString(soma[:])
}

func novoVolume(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.New(t.TempDir(), maxSize)
	if err != nil {
		t.Fatalf("criação do volume falhou: %v", err)
	}
	return store
}

func semear(t *testing.T, store storage.Backend, quantos int) map[string][]byte {
	t.Helper()
	ctx := context.Background()
	gravados := map[string][]byte{}
	for i := range quantos {
		conteudo := fmt.Appendf(nil, "documento de prova %d - %s", i, uuid.NewString())
		chave, _, _, err := store.Put(ctx, bytes.NewReader(conteudo))
		if err != nil {
			t.Fatalf("semeadura falhou: %v", err)
		}
		gravados[chave] = conteudo
	}
	return gravados
}

func conferirConteudo(t *testing.T, store storage.Backend, esperado map[string][]byte) {
	t.Helper()
	ctx := context.Background()
	for chave, conteudo := range esperado {
		leitor, err := store.Open(ctx, chave)
		if err != nil {
			t.Fatalf("leitura de %s falhou: %v", chave, err)
		}
		lido, err := io.ReadAll(leitor)
		_ = leitor.Close()
		if err != nil {
			t.Fatalf("leitura do conteúdo de %s falhou: %v", chave, err)
		}
		if !bytes.Equal(lido, conteudo) {
			t.Fatalf("%s: conteúdo no destino difere do original", chave)
		}
	}
}

func chavesDe(t *testing.T, store storage.Lister) []string {
	t.Helper()
	var chaves []string
	if err := store.Keys(context.Background(), func(chave string, _ int64) error {
		chaves = append(chaves, chave)
		return nil
	}); err != nil {
		t.Fatalf("enumeração falhou: %v", err)
	}
	return chaves
}

func TestCopiaVolumeParaVolumeLevaTudoEConfere(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	destino := novoVolume(t)
	semeados := semear(t, origem, 25)

	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 4, Verify: true})
	if err != nil {
		t.Fatalf("cópia falhou: %v", err)
	}
	if resultado.Listed != 25 || resultado.Copied != 25 || resultado.Skipped != 0 || resultado.Failed != 0 {
		t.Fatalf("contagens inesperadas: %+v", resultado)
	}
	if !resultado.Complete() {
		t.Fatal("a cópia deveria estar completa")
	}
	conferirConteudo(t, destino, semeados)

	faltando, divergentes, err := storagecopy.Compare(ctx, origem, destino)
	if err != nil {
		t.Fatalf("comparação falhou: %v", err)
	}
	if len(faltando) != 0 || len(divergentes) != 0 {
		t.Fatalf("após a cópia não pode faltar nada: %d ausentes, %d divergentes", len(faltando), len(divergentes))
	}
}

func TestSegundaExecucaoNaoRecopiaNada(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	destino := novoVolume(t)
	semear(t, origem, 12)

	if _, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 3}); err != nil {
		t.Fatalf("primeira cópia falhou: %v", err)
	}
	segunda, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 3, Verify: true})
	if err != nil {
		t.Fatalf("segunda cópia falhou: %v", err)
	}
	if segunda.Copied != 0 || segunda.Skipped != 12 {
		t.Fatalf("a segunda execução deveria pular tudo: %+v", segunda)
	}
	if segunda.BytesRead != 0 {
		t.Fatalf("a segunda execução não deveria ler bytes, leu %d", segunda.BytesRead)
	}
}

func TestCopiaInterrompidaRetomaDeOndeParou(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	destino := novoVolume(t)
	semeados := semear(t, origem, 20)

	parcial, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 1, StopAfter: 7})
	if err != nil {
		t.Fatalf("cópia parcial falhou: %v", err)
	}
	if parcial.Listed != 7 || parcial.Copied != 7 {
		t.Fatalf("a cópia parcial deveria levar 7 objetos: %+v", parcial)
	}

	faltando, _, err := storagecopy.Compare(ctx, origem, destino)
	if err != nil {
		t.Fatalf("comparação falhou: %v", err)
	}
	if len(faltando) != 13 {
		t.Fatalf("esperava 13 ausentes depois da interrupção, encontrou %d", len(faltando))
	}

	resto, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 4})
	if err != nil {
		t.Fatalf("retomada falhou: %v", err)
	}
	if resto.Copied != 13 || resto.Skipped != 7 {
		t.Fatalf("a retomada deveria copiar 13 e pular 7: %+v", resto)
	}
	conferirConteudo(t, destino, semeados)
}

func TestEnsaioNaoGravaNada(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	destino := novoVolume(t)
	semear(t, origem, 8)

	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 2, DryRun: true})
	if err != nil {
		t.Fatalf("ensaio falhou: %v", err)
	}
	if resultado.Listed != 8 || resultado.Copied != 8 {
		t.Fatalf("o ensaio deveria contar os 8 objetos: %+v", resultado)
	}
	if !resultado.DryRun {
		t.Fatal("o resultado precisa declarar que foi ensaio")
	}
	if chaves := chavesDe(t, destino); len(chaves) != 0 {
		t.Fatalf("o ensaio gravou %d objeto(s) no destino", len(chaves))
	}
}

func TestOrigemCorrompidaNaoEntregaConteudoErrado(t *testing.T) {
	ctx := context.Background()
	raiz := t.TempDir()
	origem, err := storage.New(raiz, maxSize)
	if err != nil {
		t.Fatalf("criação do volume falhou: %v", err)
	}
	destino := novoVolume(t)
	semeados := semear(t, origem, 5)

	var alvo string
	for chave := range semeados {
		alvo = chave
		break
	}
	soma := strings.TrimPrefix(alvo, "sha256/")
	partes := strings.Split(soma, "/")
	caminho := filepath.Join(raiz, "sha256", partes[0], partes[1], partes[2])
	if err := os.Chmod(caminho, 0o600); err != nil {
		t.Fatalf("liberação do arquivo falhou: %v", err)
	}
	if err := os.WriteFile(caminho, []byte("conteudo trocado por baixo do endereco"), 0o600); err != nil {
		t.Fatalf("corrupção simulada falhou: %v", err)
	}

	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 2})
	if err != nil {
		t.Fatalf("a cópia não deveria abortar por um objeto ruim: %v", err)
	}
	if resultado.Failed != 1 {
		t.Fatalf("esperava exatamente 1 falha, veio %d (%+v)", resultado.Failed, resultado.Failures)
	}
	if resultado.Complete() {
		t.Fatal("com falha a cópia não pode ser declarada completa")
	}
	if len(resultado.Failures) != 1 || resultado.Failures[0].Key != alvo {
		t.Fatalf("a falha deveria apontar %s: %+v", alvo, resultado.Failures)
	}
	if !strings.Contains(resultado.Failures[0].Reason, "não confere com o próprio endereço") {
		t.Fatalf("o motivo precisa dizer que a origem não confere: %s", resultado.Failures[0].Reason)
	}
	if _, err := destino.Stat(ctx, alvo); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("o objeto corrompido não pode ter sido copiado, erro foi %v", err)
	}
	if resultado.Copied != 4 {
		t.Fatalf("os outros 4 objetos deveriam ter sido copiados, foram %d", resultado.Copied)
	}
}

func TestDestinoComTamanhoDivergenteERecusado(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	raizDestino := t.TempDir()
	destino, err := storage.New(raizDestino, maxSize)
	if err != nil {
		t.Fatalf("criação do volume falhou: %v", err)
	}
	semeados := semear(t, origem, 3)

	var alvo string
	for chave := range semeados {
		alvo = chave
		break
	}
	partes := strings.Split(strings.TrimPrefix(alvo, "sha256/"), "/")
	destinoDir := filepath.Join(raizDestino, "sha256", partes[0], partes[1])
	if err := os.MkdirAll(destinoDir, 0o750); err != nil {
		t.Fatalf("criação do diretório falhou: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destinoDir, partes[2]), []byte("tamanho diferente"), 0o600); err != nil {
		t.Fatalf("plantio no destino falhou: %v", err)
	}

	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 1})
	if err != nil {
		t.Fatalf("a cópia não deveria abortar: %v", err)
	}
	if resultado.Failed != 1 {
		t.Fatalf("esperava 1 falha por divergência de tamanho, veio %d (%+v)", resultado.Failed, resultado.Failures)
	}
	if !strings.Contains(resultado.Failures[0].Reason, "destino já tem") {
		t.Fatalf("o motivo precisa explicar a divergência: %s", resultado.Failures[0].Reason)
	}
}

func TestAcervosDoVolumeNaoSeMisturam(t *testing.T) {
	raiz := t.TempDir()
	operacional, err := storage.New(raiz, maxSize)
	if err != nil {
		t.Fatalf("criação do acervo operacional falhou: %v", err)
	}
	biblioteca, err := storage.New(filepath.Join(raiz, "documents"), maxSize)
	if err != nil {
		t.Fatalf("criação da biblioteca falhou: %v", err)
	}
	semear(t, operacional, 6)
	semear(t, biblioteca, 4)

	if n := len(chavesDe(t, operacional)); n != 6 {
		t.Fatalf("o acervo operacional deveria enumerar 6 objetos, enumerou %d — a biblioteca vazou", n)
	}
	if n := len(chavesDe(t, biblioteca)); n != 4 {
		t.Fatalf("a biblioteca deveria enumerar 4 objetos, enumerou %d", n)
	}
}

func TestTemporariosNaoSaoEnumerados(t *testing.T) {
	raiz := t.TempDir()
	store, err := storage.New(raiz, maxSize)
	if err != nil {
		t.Fatalf("criação do volume falhou: %v", err)
	}
	semear(t, store, 3)

	if err := os.WriteFile(filepath.Join(raiz, "tmp", "put-abandonado.part"), []byte("lixo"), 0o600); err != nil {
		t.Fatalf("criação do temporário falhou: %v", err)
	}
	soltos := filepath.Join(raiz, "sha256", "zz")
	if err := os.MkdirAll(soltos, 0o750); err != nil {
		t.Fatalf("criação do diretório falhou: %v", err)
	}
	if err := os.WriteFile(filepath.Join(soltos, "arquivo-fora-do-padrao"), []byte("lixo"), 0o600); err != nil {
		t.Fatalf("criação do arquivo solto falhou: %v", err)
	}

	if n := len(chavesDe(t, store)); n != 3 {
		t.Fatalf("esperava 3 objetos enumerados, veio %d: temporário ou arquivo fora do padrão entrou", n)
	}
}

func TestAcervoVazioNaoEErro(t *testing.T) {
	ctx := context.Background()
	origem := novoVolume(t)
	destino := novoVolume(t)

	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 2})
	if err != nil {
		t.Fatalf("acervo vazio não é erro: %v", err)
	}
	if resultado.Listed != 0 || resultado.Copied != 0 || resultado.Failed != 0 {
		t.Fatalf("acervo vazio deveria devolver tudo zerado: %+v", resultado)
	}
	if !resultado.Complete() {
		t.Fatal("acervo vazio é uma cópia completa")
	}
}

func TestConfiguracaoInvalidaERecusada(t *testing.T) {
	ctx := context.Background()
	store := novoVolume(t)
	outro := novoVolume(t)

	if _, err := storagecopy.Run(ctx, nil, outro, storagecopy.Options{}); err == nil {
		t.Fatal("origem nula deveria ser recusada")
	}
	if _, err := storagecopy.Run(ctx, store, nil, storagecopy.Options{}); err == nil {
		t.Fatal("destino nulo deveria ser recusado")
	}
	if _, err := storagecopy.Run(ctx, store, store, storagecopy.Options{}); err == nil {
		t.Fatal("copiar um acervo sobre ele mesmo deveria ser recusado")
	}
	if _, err := storagecopy.Run(ctx, store, outro, storagecopy.Options{Workers: 65}); err == nil {
		t.Fatal("65 trabalhadores deveriam ser recusados")
	}
	if _, err := storagecopy.Run(ctx, store, outro, storagecopy.Options{Workers: -1}); err != nil {
		t.Fatalf("número não positivo deveria cair no padrão, veio: %v", err)
	}
}

func TestCancelamentoInterrompeACopia(t *testing.T) {
	origem := novoVolume(t)
	destino := novoVolume(t)
	semear(t, origem, 30)

	ctx, cancelar := context.WithCancel(context.Background())
	cancelar()
	resultado, err := storagecopy.Run(ctx, origem, destino, storagecopy.Options{Workers: 2})
	if err == nil {
		t.Fatal("contexto cancelado deveria interromper a cópia")
	}
	if resultado.Copied > 0 {
		t.Fatalf("nada deveria ter sido copiado com o contexto já cancelado, foram %d", resultado.Copied)
	}
}

func TestListagemDoBucketPercorreTodasAsPaginas(t *testing.T) {
	chaveA := somaDe([]byte("objeto a"))
	chaveB := somaDe([]byte("objeto b"))
	var chamadas int
	servidor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadas++
		token := r.URL.Query().Get("continuation-token")
		w.Header().Set("Content-Type", "application/xml")
		if token == "" {
			fmt.Fprintf(w, `<ListBucketResult><IsTruncated>true</IsTruncated>
				<NextContinuationToken>pagina2</NextContinuationToken>
				<Contents><Key>acervo/sha256/%s/%s/%s</Key><Size>8</Size></Contents>
				<Contents><Key>acervo/sha256/ff/ff/fora-do-padrao</Key><Size>3</Size></Contents>
				</ListBucketResult>`, chaveA[0:2], chaveA[2:4], chaveA)
			return
		}
		fmt.Fprintf(w, `<ListBucketResult><IsTruncated>false</IsTruncated>
			<Contents><Key>acervo/sha256/%s/%s/%s</Key><Size>8</Size></Contents>
			</ListBucketResult>`, chaveB[0:2], chaveB[2:4], chaveB)
	}))
	defer servidor.Close()

	store, err := storage.NewBucket(storage.BucketConfig{
		Endpoint: servidor.URL, Bucket: "files", AccessKeyID: "chave",
		SecretAccessKey: "segredo", Prefix: "acervo", URLStyle: storage.URLStylePath,
	}, maxSize)
	if err != nil {
		t.Fatalf("criação falhou: %v", err)
	}

	chaves := chavesDe(t, store)
	if len(chaves) != 2 {
		t.Fatalf("esperava 2 chaves válidas em duas páginas, veio %d: %v", len(chaves), chaves)
	}
	if chamadas != 2 {
		t.Fatalf("esperava 2 requisições de listagem, houve %d", chamadas)
	}
}

func TestListagemDoBucketNaoGiraComCursorRepetido(t *testing.T) {
	servidor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>true</IsTruncated>
			<NextContinuationToken>sempre-o-mesmo</NextContinuationToken>
			</ListBucketResult>`)
	}))
	defer servidor.Close()

	store, err := storage.NewBucket(storage.BucketConfig{
		Endpoint: servidor.URL, Bucket: "files", AccessKeyID: "chave",
		SecretAccessKey: "segredo", Prefix: "acervo", URLStyle: storage.URLStylePath,
	}, maxSize)
	if err != nil {
		t.Fatalf("criação falhou: %v", err)
	}
	err = store.Keys(context.Background(), func(string, int64) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "mesmo cursor") {
		t.Fatalf("cursor repetido deveria interromper a listagem com motivo, veio: %v", err)
	}
}

func TestListagemDoBucketRecusaRespostaIlegivel(t *testing.T) {
	casos := map[string]http.HandlerFunc{
		"XML cortado": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `<ListBucketResult><Contents><Key>acervo/sha256`)
		},
		"HTML de WAF": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body>bloqueado</body></html>`)
		},
		"403": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		},
		"500": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		},
	}
	for nome, handler := range casos {
		t.Run(nome, func(t *testing.T) {
			servidor := httptest.NewServer(handler)
			defer servidor.Close()
			store, err := storage.NewBucket(storage.BucketConfig{
				Endpoint: servidor.URL, Bucket: "files", AccessKeyID: "chave",
				SecretAccessKey: "segredo", Prefix: "acervo", URLStyle: storage.URLStylePath,
			}, maxSize)
			if err != nil {
				t.Fatalf("criação falhou: %v", err)
			}
			if err := store.Keys(context.Background(), func(string, int64) error { return nil }); err == nil {
				t.Fatal("resposta ilegível deveria produzir erro")
			}
		})
	}
}

func TestCopiaVolumeParaBucketRealEDeVolta(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("HERMES_TEST_BUCKET_ENDPOINT"))
	if endpoint == "" {
		t.Skip("HERMES_TEST_BUCKET_ENDPOINT não definida: teste contra bucket ignorado")
	}
	ctx := context.Background()
	prefixo := "copia" + strings.ReplaceAll(uuid.NewString()[:6], "-", "")

	bucket, err := storage.NewBucket(storage.BucketConfig{
		Endpoint:        endpoint,
		Bucket:          os.Getenv("HERMES_TEST_BUCKET_NAME"),
		AccessKeyID:     os.Getenv("HERMES_TEST_BUCKET_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("HERMES_TEST_BUCKET_SECRET_ACCESS_KEY"),
		Region:          os.Getenv("HERMES_TEST_BUCKET_REGION"),
		URLStyle:        os.Getenv("HERMES_TEST_BUCKET_URL_STYLE"),
		Prefix:          prefixo,
	}, maxSize)
	if err != nil {
		t.Fatalf("criação do bucket falhou: %v", err)
	}

	volume := novoVolume(t)
	semeados := semear(t, volume, 12)
	t.Cleanup(func() {
		for chave := range semeados {
			_ = bucket.Delete(context.Background(), chave)
		}
	})

	ida, err := storagecopy.Run(ctx, volume, bucket, storagecopy.Options{Workers: 4, Verify: true})
	if err != nil {
		t.Fatalf("cópia do volume para o bucket falhou: %v", err)
	}
	if ida.Copied != 12 || ida.Failed != 0 {
		t.Fatalf("esperava 12 objetos copiados sem falha: %+v", ida)
	}
	conferirConteudo(t, bucket, semeados)

	faltando, divergentes, err := storagecopy.Compare(ctx, volume, bucket)
	if err != nil {
		t.Fatalf("comparação falhou: %v", err)
	}
	if len(faltando) != 0 || len(divergentes) != 0 {
		t.Fatalf("o bucket deveria ter tudo: %d ausentes, %d divergentes", len(faltando), len(divergentes))
	}

	repetida, err := storagecopy.Run(ctx, volume, bucket, storagecopy.Options{Workers: 4})
	if err != nil {
		t.Fatalf("segunda cópia falhou: %v", err)
	}
	if repetida.Copied != 0 || repetida.Skipped != 12 {
		t.Fatalf("a segunda cópia deveria pular tudo: %+v", repetida)
	}

	volta := novoVolume(t)
	retorno, err := storagecopy.Run(ctx, bucket, volta, storagecopy.Options{Workers: 4, Verify: true})
	if err != nil {
		t.Fatalf("cópia do bucket para o volume falhou: %v", err)
	}
	if retorno.Copied != 12 || retorno.Failed != 0 {
		t.Fatalf("a volta deveria trazer os 12 objetos: %+v", retorno)
	}
	conferirConteudo(t, volta, semeados)
}
