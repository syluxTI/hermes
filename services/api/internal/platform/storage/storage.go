// Package storage guarda documentos em um volume local, endereçados pelo SHA-256 do conteúdo (ADR-008).
//
// O original é imutável (ADR-010): a chave deriva do conteúdo, então gravar o mesmo arquivo duas vezes
// devolve a mesma chave sem reescrever nada, e o arquivo final fica somente leitura. A única remoção
// prevista é o expurgo de retenção e de relatórios expirados, por Delete.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	// ErrNotFound indica que não há documento gravado sob a chave.
	ErrNotFound = errors.New("documento não encontrado no armazenamento")
	// ErrTooLarge indica que o conteúdo ultrapassou o limite configurado durante a leitura.
	ErrTooLarge = errors.New("documento excede o tamanho máximo permitido")
	// ErrInvalidKey indica chave fora do padrão sha256/ab/cd/<hex> (inclui qualquer tentativa de path traversal).
	ErrInvalidKey = errors.New("chave de documento inválida")
	// ErrCorrupted indica que o conteúdo em disco não corresponde ao hash da chave.
	ErrCorrupted = errors.New("documento corrompido: o conteúdo não corresponde ao hash da chave")
)

const (
	keyPrefix    = "sha256"
	tempDirName  = "tmp"
	tempPattern  = "put-*.part"
	dirMode      = 0o750
	fileMode     = 0o440
	copyBufSize  = 128 << 10
	staleTempAge = 24 * time.Hour
)

// Store é o armazenamento em sistema de arquivos. É seguro para uso concorrente,
// inclusive entre processos que compartilham o mesmo volume (API e worker).
type Store struct {
	root    string
	tmp     string
	maxSize int64
}

// New prepara o armazenamento em root (resolvido para caminho absoluto) com limite maxSize por documento.
// Temporários abandonados por processos interrompidos há mais de 24 horas são removidos.
func New(root string, maxSize int64) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("raiz do armazenamento não pode ser vazia")
	}
	if maxSize <= 0 {
		return nil, errors.New("tamanho máximo do armazenamento deve ser positivo")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("raiz do armazenamento inválida: %w", err)
	}
	s := &Store{root: abs, tmp: filepath.Join(abs, tempDirName), maxSize: maxSize}
	if err := os.MkdirAll(s.tmp, dirMode); err != nil {
		return nil, fmt.Errorf("criação do diretório de armazenamento falhou: %w", err)
	}
	s.cleanTemp(staleTempAge)
	return s, nil
}

// Root devolve o caminho absoluto da raiz do armazenamento.
func (s *Store) Root() string {
	return s.root
}

// KeyFor devolve a chave correspondente a um SHA-256 em hexadecimal.
func KeyFor(sha256Hex string) (string, error) {
	sum := strings.ToLower(sha256Hex)
	if !isHexSum(sum) {
		return "", ErrInvalidKey
	}
	return keyPrefix + "/" + sum[0:2] + "/" + sum[2:4] + "/" + sum, nil
}

// Put grava o conteúdo de r e devolve a chave, o SHA-256 e o tamanho.
// O limite é aplicado sobre os bytes efetivamente lidos. Conteúdo já existente não é reescrito.
// O cancelamento do contexto é observado entre leituras; uma leitura bloqueada em r só é
// interrompida se o próprio r respeitar o contexto.
func (s *Store) Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error) {
	if r == nil {
		return "", "", 0, errors.New("leitor de conteúdo ausente")
	}
	if err := ctx.Err(); err != nil {
		return "", "", 0, err
	}
	if err := os.MkdirAll(s.tmp, dirMode); err != nil {
		return "", "", 0, fmt.Errorf("criação do diretório temporário falhou: %w", err)
	}
	tmp, err := os.CreateTemp(s.tmp, tempPattern)
	if err != nil {
		return "", "", 0, fmt.Errorf("criação do arquivo temporário falhou: %w", err)
	}
	tmpPath := tmp.Name()
	keepTemp := false
	defer func() {
		_ = tmp.Close()
		if !keepTemp {
			removeFile(tmpPath)
		}
	}()

	hasher := sha256.New()
	size, err = s.copyLimited(ctx, tmp, hasher, r)
	if err != nil {
		return "", "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return "", "", 0, fmt.Errorf("sincronização do arquivo temporário falhou: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, fmt.Errorf("fechamento do arquivo temporário falhou: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", "", 0, err
	}

	sha256Hex = hex.EncodeToString(hasher.Sum(nil))
	key, _ = KeyFor(sha256Hex)
	final := s.pathOf(sha256Hex)

	if exists, err := s.checkExisting(final, size); err != nil {
		return "", "", 0, err
	} else if exists {
		return key, sha256Hex, size, nil
	}

	if err := os.Chmod(tmpPath, fileMode); err != nil {
		return "", "", 0, fmt.Errorf("proteção do documento falhou: %w", err)
	}
	if err := s.publish(tmpPath, final); err != nil {
		return "", "", 0, err
	}
	// No NTFS o atributo somente leitura é do arquivo, não do link: remover o temporário pode limpá-lo.
	// Por isso o temporário sai primeiro e a proteção é reaplicada no destino.
	removeFile(tmpPath)
	keepTemp = true
	if err := os.Chmod(final, fileMode); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", "", 0, fmt.Errorf("proteção do documento falhou: %w", err)
	}
	syncDir(filepath.Dir(final))
	return key, sha256Hex, size, nil
}

// Open abre o documento para leitura. Devolve ErrNotFound se não existir.
func (s *Store) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	path, _, err := s.resolve(ctx, key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, mapNotFound(err, "abertura do documento falhou")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("inspeção do documento falhou: %w", err)
		}
		return nil, ErrNotFound
	}
	return f, nil
}

// Stat devolve o tamanho do documento. Devolve ErrNotFound se não existir.
func (s *Store) Stat(ctx context.Context, key string) (size int64, err error) {
	path, _, err := s.resolve(ctx, key)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return 0, mapNotFound(err, "inspeção do documento falhou")
	}
	if !info.Mode().IsRegular() {
		return 0, ErrNotFound
	}
	return info.Size(), nil
}

// Delete remove o documento. Devolve ErrNotFound se já não existir.
// Uso restrito ao expurgo de retenção e de relatórios expirados.
func (s *Store) Delete(ctx context.Context, key string) error {
	path, _, err := s.resolve(ctx, key)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return mapNotFound(err, "inspeção do documento falhou")
	}
	if !info.Mode().IsRegular() {
		return ErrNotFound
	}
	// No Windows um arquivo somente leitura não pode ser apagado sem antes liberar o atributo.
	_ = os.Chmod(path, 0o600)
	if err := os.Remove(path); err != nil {
		return mapNotFound(err, "remoção do documento falhou")
	}
	// Diretórios de fatiamento vazios são recolhidos; a remoção falha sem efeito se ainda houver arquivos.
	level2 := filepath.Dir(path)
	_ = os.Remove(level2)
	_ = os.Remove(filepath.Dir(level2))
	return nil
}

// Verify recalcula o SHA-256 do conteúdo em disco e compara com a chave.
// Devolve ErrCorrupted se divergir e ErrNotFound se o documento não existir.
func (s *Store) Verify(ctx context.Context, key string) error {
	_, sum, err := s.resolve(ctx, key)
	if err != nil {
		return err
	}
	f, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, copyBufSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			hasher.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("leitura do documento falhou: %w", rerr)
		}
	}
	if hex.EncodeToString(hasher.Sum(nil)) != sum {
		return ErrCorrupted
	}
	return nil
}

func (s *Store) copyLimited(ctx context.Context, dst io.Writer, hasher hash.Hash, r io.Reader) (int64, error) {
	buf := make([]byte, copyBufSize)
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			size += int64(n)
			if size > s.maxSize {
				return 0, ErrTooLarge
			}
			hasher.Write(buf[:n])
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return 0, fmt.Errorf("gravação do documento falhou: %w", werr)
			}
		}
		if rerr == io.EOF {
			return size, nil
		}
		if rerr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return 0, ctxErr
			}
			return 0, fmt.Errorf("leitura do conteúdo falhou: %w", rerr)
		}
	}
}

// checkExisting informa se o destino já existe. Um arquivo existente nunca é reescrito:
// se o tamanho divergir do conteúdo recebido, o problema é exposto como ErrCorrupted.
func (s *Store) checkExisting(final string, size int64) (bool, error) {
	info, err := os.Lstat(final)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspeção do documento falhou: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return false, ErrCorrupted
	}
	return true, nil
}

// publish coloca o temporário no caminho final sem nunca substituir um arquivo existente.
// O hard link falha se o destino já existe, o que resolve a corrida entre gravações simultâneas
// do mesmo conteúdo: quem perde apenas descarta o próprio temporário.
func (s *Store) publish(tmpPath, final string) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = os.MkdirAll(filepath.Dir(final), dirMode); err != nil {
			return fmt.Errorf("criação do diretório do documento falhou: %w", err)
		}
		err = os.Link(tmpPath, final)
		if err == nil || errors.Is(err, fs.ErrExist) {
			return nil
		}
		// Um Delete concorrente pode ter recolhido o diretório recém-criado: tenta de novo.
		if !errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	if _, statErr := os.Lstat(final); statErr == nil {
		return nil
	}
	// Sistema de arquivos sem hard link: o rename no mesmo volume continua atômico.
	if renameErr := os.Rename(tmpPath, final); renameErr != nil {
		return fmt.Errorf("publicação do documento falhou: %w", errors.Join(err, renameErr))
	}
	return nil
}

func (s *Store) resolve(ctx context.Context, key string) (path string, sum string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	sum, err = parseKey(key)
	if err != nil {
		return "", "", err
	}
	return s.pathOf(sum), sum, nil
}

func (s *Store) pathOf(sum string) string {
	return filepath.Join(s.root, keyPrefix, sum[0:2], sum[2:4], sum)
}

// cleanTemp remove temporários mais antigos que age. É melhor esforço: outro processo
// pode estar gravando no mesmo volume, por isso só o que é claramente abandonado sai.
func (s *Store) cleanTemp(age time.Duration) {
	entries, err := os.ReadDir(s.tmp)
	if err != nil {
		return
	}
	limit := time.Now().Add(-age)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(limit) {
			continue
		}
		removeFile(filepath.Join(s.tmp, entry.Name()))
	}
}

// parseKey aceita exclusivamente sha256/ab/cd/<64 hex minúsculos>, com ab e cd iguais ao início do hash.
// Como nada além desse formato passa, não há como a chave apontar para fora da raiz.
func parseKey(key string) (string, error) {
	const sumLen = sha256.Size * 2
	if len(key) != len(keyPrefix)+1+2+1+2+1+sumLen {
		return "", ErrInvalidKey
	}
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != keyPrefix {
		return "", ErrInvalidKey
	}
	sum := parts[3]
	if !isHexSum(sum) || parts[1] != sum[0:2] || parts[2] != sum[2:4] {
		return "", ErrInvalidKey
	}
	return sum, nil
}

func isHexSum(sum string) bool {
	if len(sum) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(sum); i++ {
		c := sum[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func removeFile(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.Chmod(path, 0o600)
		_ = os.Remove(path)
	}
}

// syncDir persiste a entrada de diretório. No Windows não é possível sincronizar diretório; o erro é ignorado.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func mapNotFound(err error, action string) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", action, err)
}
