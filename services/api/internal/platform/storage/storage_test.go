package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newStore(t *testing.T, maxSize int64) *Store {
	t.Helper()
	root := t.TempDir()
	s, err := New(root, maxSize)
	if err != nil {
		t.Fatalf("New falhou: %v", err)
	}
	// Os arquivos finais são somente leitura; no Windows o TempDir só consegue limpar depois de liberá-los.
	t.Cleanup(func() {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				_ = os.Chmod(path, 0o600)
			}
			return nil
		})
	})
	return s
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func tempEntries(t *testing.T, s *Store) []string {
	t.Helper()
	entries, err := os.ReadDir(s.tmp)
	if err != nil {
		t.Fatalf("leitura do diretório temporário falhou: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func storedFiles(t *testing.T, s *Store) []string {
	t.Helper()
	var files []string
	err := filepath.Walk(filepath.Join(s.root, keyPrefix), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !info.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNewValidaParametros(t *testing.T) {
	if _, err := New("", 10); err == nil {
		t.Error("raiz vazia deveria falhar")
	}
	if _, err := New(t.TempDir(), 0); err == nil {
		t.Error("limite zero deveria falhar")
	}
}

func TestNewResolveRaizRelativa(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	s, err := New(filepath.Join("dados", "documentos"), 1024)
	if err != nil {
		t.Fatalf("New falhou: %v", err)
	}
	if !filepath.IsAbs(s.Root()) {
		t.Fatalf("raiz não foi resolvida para absoluto: %q", s.Root())
	}
	// Mudar o diretório de trabalho depois da criação não pode mudar onde os documentos são gravados.
	t.Chdir(t.TempDir())
	key, _, _, err := s.Put(context.Background(), strings.NewReader("conteúdo"))
	if err != nil {
		t.Fatalf("Put falhou: %v", err)
	}
	if _, err := s.Stat(context.Background(), key); err != nil {
		t.Fatalf("Stat falhou: %v", err)
	}
	rel, err := filepath.Rel(base, s.Root())
	if err != nil || strings.HasPrefix(rel, "..") {
		// No macOS/Windows o TempDir pode vir por caminho com link; compara pelo destino real.
		realBase, _ := filepath.EvalSymlinks(base)
		realRoot, _ := filepath.EvalSymlinks(s.Root())
		if rel2, err2 := filepath.Rel(realBase, realRoot); err2 != nil || strings.HasPrefix(rel2, "..") {
			t.Fatalf("raiz %q fora do diretório de criação %q", s.Root(), base)
		}
	}
	for _, f := range storedFiles(t, s) {
		_ = os.Chmod(f, 0o600)
	}
}

func TestPutGravaERecupera(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	content := randomBytes(t, 300_000)
	want := sha256.Sum256(content)
	wantHex := hex.EncodeToString(want[:])

	key, sum, size, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("Put falhou: %v", err)
	}
	if sum != wantHex {
		t.Errorf("sha256 = %s, esperado %s", sum, wantHex)
	}
	if size != int64(len(content)) {
		t.Errorf("tamanho = %d, esperado %d", size, len(content))
	}
	if wantKey := "sha256/" + wantHex[:2] + "/" + wantHex[2:4] + "/" + wantHex; key != wantKey {
		t.Errorf("chave = %s, esperado %s", key, wantKey)
	}
	if k, err := KeyFor(strings.ToUpper(wantHex)); err != nil || k != key {
		t.Errorf("KeyFor = %q, %v", k, err)
	}

	got, err := s.Stat(ctx, key)
	if err != nil || got != size {
		t.Errorf("Stat = %d, %v", got, err)
	}

	f, err := s.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open falhou: %v", err)
	}
	defer f.Close()
	read, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(read, content) {
		t.Fatalf("conteúdo lido difere do gravado (err=%v)", err)
	}
	if _, err := f.Seek(10, io.SeekStart); err != nil {
		t.Fatalf("Seek falhou: %v", err)
	}
	part := make([]byte, 5)
	if _, err := io.ReadFull(f, part); err != nil || !bytes.Equal(part, content[10:15]) {
		t.Fatalf("leitura após Seek incorreta (err=%v)", err)
	}

	if err := s.Verify(ctx, key); err != nil {
		t.Errorf("Verify falhou em arquivo íntegro: %v", err)
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
}

func TestPutConteudoVazio(t *testing.T) {
	s := newStore(t, 10)
	key, sum, size, err := s.Put(context.Background(), strings.NewReader(""))
	if err != nil {
		t.Fatalf("Put falhou: %v", err)
	}
	if size != 0 || sum != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("vazio: size=%d sum=%s", size, sum)
	}
	if err := s.Verify(context.Background(), key); err != nil {
		t.Errorf("Verify falhou: %v", err)
	}
}

func TestPutIdempotenteEImutavel(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	content := []byte("extrato de dezembro")

	key1, sum1, _, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("primeiro Put falhou: %v", err)
	}
	path := s.pathOf(sum1)
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info1.Mode().Perm()&0o222 != 0 {
		t.Errorf("arquivo final deveria ser somente leitura, modo %v", info1.Mode().Perm())
	}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		_ = f.Close()
		// root em Linux ignora o bit de permissão; fora disso a abertura para escrita tem de falhar.
		if os.Geteuid() != 0 {
			t.Error("abertura para escrita do original deveria falhar")
		}
	}

	// Recua o mtime para detectar qualquer reescrita no segundo Put.
	past := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}

	key2, sum2, size2, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatalf("segundo Put falhou: %v", err)
	}
	if key1 != key2 || sum1 != sum2 || size2 != int64(len(content)) {
		t.Errorf("Put não é idempotente: %s/%s", key1, key2)
	}
	info2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info2.ModTime().Equal(past) {
		t.Errorf("arquivo foi reescrito: mtime %v, esperado %v", info2.ModTime(), past)
	}
	if info2.Mode().Perm()&0o222 != 0 {
		t.Errorf("arquivo perdeu a proteção de escrita: %v", info2.Mode().Perm())
	}
	if files := storedFiles(t, s); len(files) != 1 {
		t.Errorf("esperado 1 arquivo, há %d", len(files))
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
}

func TestPutLimite(t *testing.T) {
	s := newStore(t, 1000)
	ctx := context.Background()

	if _, _, size, err := s.Put(ctx, bytes.NewReader(randomBytes(t, 1000))); err != nil || size != 1000 {
		t.Fatalf("conteúdo exatamente no limite deveria passar: size=%d err=%v", size, err)
	}
	_, _, _, err := s.Put(ctx, bytes.NewReader(randomBytes(t, 1001)))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("esperado ErrTooLarge, veio %v", err)
	}
	// Leitor sem tamanho conhecido e sem fim: o limite tem de cortar durante a leitura.
	_, _, _, err = s.Put(ctx, infiniteReader{})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("esperado ErrTooLarge com leitor infinito, veio %v", err)
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes após estouro de limite: %v", left)
	}
	if files := storedFiles(t, s); len(files) != 1 {
		t.Errorf("esperado apenas o arquivo válido, há %d", len(files))
	}
}

type infiniteReader struct{}

func (infiniteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestChaveInvalidaEPathTraversal(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()

	// Um arquivo real fora da área sha256, que nenhuma chave pode alcançar.
	secret := filepath.Join(s.root, "segredo.txt")
	if err := os.WriteFile(secret, []byte("não pode vazar"), 0o600); err != nil {
		t.Fatal(err)
	}
	key, sum, _, err := s.Put(ctx, strings.NewReader("válido"))
	if err != nil {
		t.Fatal(err)
	}

	abs, _ := filepath.Abs(secret)
	invalid := []string{
		"",
		"segredo.txt",
		"../segredo.txt",
		"..",
		"sha256/../segredo.txt",
		"sha256/../../segredo.txt",
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/../" + sum,
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + sum + "/..",
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + sum + "/",
		"/" + key,
		key + "\x00",
		" " + key,
		abs,
		"/etc/passwd",
		`C:\Windows\win.ini`,
		`\\servidor\compartilhamento\arquivo`,
		strings.ReplaceAll(key, "/", `\`),
		"sha256//" + sum[2:4] + "/" + sum,
		"sha256/" + sum[2:4] + "/" + sum[:2] + "/" + sum,
		"sha256/zz/zz/" + sum,
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + strings.ToUpper(sum),
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + sum[:63],
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + sum + "0",
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + strings.Repeat("g", 64),
		"sha256/../" + strings.Repeat("a", 71),
		"sha256/ab/cd/" + strings.Repeat(".", 64),
		"SHA256/" + sum[:2] + "/" + sum[2:4] + "/" + sum,
		"md5/" + sum[:2] + "/" + sum[2:4] + "/" + sum,
		"sha256/" + sum[:2] + "/" + sum[2:4] + "/" + sum + "/../../../../segredo.txt",
		"sha256/%2e%2e/%2e%2e/segredo.txt",
		"tmp/put-1.part",
	}
	for _, k := range invalid {
		if _, err := s.Open(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Open(%q): esperado ErrInvalidKey, veio %v", k, err)
		}
		if _, err := s.Stat(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Stat(%q): esperado ErrInvalidKey, veio %v", k, err)
		}
		if err := s.Delete(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Delete(%q): esperado ErrInvalidKey, veio %v", k, err)
		}
		if err := s.Verify(ctx, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Verify(%q): esperado ErrInvalidKey, veio %v", k, err)
		}
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("arquivo fora da área de documentos foi afetado: %v", err)
	}
	if _, err := s.Stat(ctx, key); err != nil {
		t.Fatalf("documento válido foi afetado: %v", err)
	}
}

func TestAusenteDevolveErrNotFound(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	key, _ := KeyFor(strings.Repeat("ab", 32))

	if _, err := s.Open(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open: esperado ErrNotFound, veio %v", err)
	}
	if _, err := s.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat: esperado ErrNotFound, veio %v", err)
	}
	if err := s.Delete(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete: esperado ErrNotFound, veio %v", err)
	}
	if err := s.Verify(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Verify: esperado ErrNotFound, veio %v", err)
	}
}

func TestDelete(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	key, sum, _, err := s.Put(ctx, strings.NewReader("relatório expirado"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("Delete falhou em arquivo somente leitura: %v", err)
	}
	if _, err := s.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("após Delete, Stat deveria devolver ErrNotFound, veio %v", err)
	}
	if _, err := os.Stat(filepath.Dir(s.pathOf(sum))); !os.IsNotExist(err) {
		t.Errorf("diretório de fatiamento vazio deveria ter sido recolhido (err=%v)", err)
	}
	if err := s.Delete(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("segundo Delete: esperado ErrNotFound, veio %v", err)
	}
	// Depois do expurgo o mesmo conteúdo pode ser gravado de novo.
	key2, _, _, err := s.Put(ctx, strings.NewReader("relatório expirado"))
	if err != nil || key2 != key {
		t.Fatalf("regravação após Delete falhou: %v", err)
	}
}

func TestPutConcorrenteMesmoConteudo(t *testing.T) {
	s := newStore(t, 4<<20)
	ctx := context.Background()
	content := randomBytes(t, 1<<20)
	want := sha256.Sum256(content)
	wantHex := hex.EncodeToString(want[:])

	const n = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	keys := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			keys[i], _, _, errs[i] = s.Put(ctx, bytes.NewReader(content))
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("Put concorrente %d falhou: %v", i, errs[i])
		}
		if keys[i] != keys[0] {
			t.Fatalf("chaves divergentes: %s e %s", keys[i], keys[0])
		}
	}
	if files := storedFiles(t, s); len(files) != 1 {
		t.Fatalf("esperado 1 arquivo, há %d", len(files))
	}
	if err := s.Verify(ctx, keys[0]); err != nil {
		t.Fatalf("conteúdo final não confere: %v", err)
	}
	info, err := os.Stat(s.pathOf(wantHex))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o222 != 0 {
		t.Errorf("arquivo final deveria ser somente leitura, modo %v", info.Mode().Perm())
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
}

func TestPutConcorrenteConteudosDistintos(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	const n = 32
	var wg sync.WaitGroup
	errs := make([]error, n)
	keys := make([]string, n)
	for i := 0; i < n; i++ {
		content := randomBytes(t, 50_000+i)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			keys[i], _, _, errs[i] = s.Put(ctx, bytes.NewReader(content))
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("Put %d falhou: %v", i, errs[i])
		}
		if err := s.Verify(ctx, keys[i]); err != nil {
			t.Fatalf("Verify %d falhou: %v", i, err)
		}
	}
	if files := storedFiles(t, s); len(files) != n {
		t.Fatalf("esperado %d arquivos, há %d", n, len(files))
	}
}

// cancelingReader entrega alguns blocos e então cancela o contexto, simulando cliente que desiste no meio do upload.
type cancelingReader struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelingReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads == 3 {
		r.cancel()
	}
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestPutCancelamentoNaoDeixaLixo(t *testing.T) {
	s := newStore(t, 1<<30)

	ctx, cancel := context.WithCancel(context.Background())
	_, _, _, err := s.Put(ctx, &cancelingReader{cancel: cancel})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("esperado context.Canceled, veio %v", err)
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes após cancelamento: %v", left)
	}
	if files := storedFiles(t, s); len(files) != 0 {
		t.Errorf("cancelamento não pode publicar arquivo, há %d", len(files))
	}

	done, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	if _, _, _, err := s.Put(done, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("contexto já cancelado: esperado context.Canceled, veio %v", err)
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
}

type failingReader struct{ sent bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "parcial"), nil
	}
	return 0, errors.New("conexão interrompida")
}

func TestPutFalhaDeLeituraNaoDeixaLixo(t *testing.T) {
	s := newStore(t, 1<<20)
	if _, _, _, err := s.Put(context.Background(), &failingReader{}); err == nil {
		t.Fatal("falha de leitura deveria ser propagada")
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
	if files := storedFiles(t, s); len(files) != 0 {
		t.Errorf("conteúdo parcial não pode ser publicado, há %d arquivo(s)", len(files))
	}
}

func TestVerifyDetectaCorrupcao(t *testing.T) {
	s := newStore(t, 1<<20)
	ctx := context.Background()
	content := []byte("comprovante original")
	key, sum, _, err := s.Put(ctx, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	path := s.pathOf(sum)

	// Corrupção com o mesmo tamanho (bit trocado em disco).
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Clone(content)
	tampered[0] ^= 0xFF
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, key); !errors.Is(err, ErrCorrupted) {
		t.Fatalf("esperado ErrCorrupted, veio %v", err)
	}
	// Mesmo tamanho: o Put não reescreve o original; quem detecta é o Verify.
	if _, _, _, err := s.Put(ctx, bytes.NewReader(content)); err != nil {
		t.Fatalf("Put sobre arquivo de mesmo tamanho não deveria falhar: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, tampered) {
		t.Fatal("Put reescreveu um arquivo existente")
	}

	// Corrupção com truncamento: o Put percebe a divergência de tamanho e não finge sucesso.
	if err := os.WriteFile(path, content[:5], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, key); !errors.Is(err, ErrCorrupted) {
		t.Fatalf("truncado: esperado ErrCorrupted, veio %v", err)
	}
	if _, _, _, err := s.Put(ctx, bytes.NewReader(content)); !errors.Is(err, ErrCorrupted) {
		t.Fatalf("Put sobre arquivo truncado: esperado ErrCorrupted, veio %v", err)
	}
	if left := tempEntries(t, s); len(left) != 0 {
		t.Errorf("temporários remanescentes: %v", left)
	}
}

func TestLimpezaDeTemporariosAbandonados(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(s.tmp, "put-antigo.part")
	recent := filepath.Join(s.tmp, "put-recente.part")
	for _, p := range []string{old, recent} {
		if err := os.WriteFile(p, []byte("resto"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	// Reabrir o armazenamento (nova partida do processo) recolhe só o que é claramente abandonado.
	if _, err := New(root, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("temporário antigo deveria ter sido removido (err=%v)", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("temporário recente pode ser de upload em curso e não deveria ser removido: %v", err)
	}
}
