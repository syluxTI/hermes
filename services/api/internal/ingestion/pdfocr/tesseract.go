package pdfocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ledongthuc/pdf"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
)

// TesseractOptions configura o motor de OCR por linha de comando.
type TesseractOptions struct {
	// TesseractPath é o executável do Tesseract. Padrão: "tesseract", procurado no PATH.
	TesseractPath string
	// PdftoppmPath é o executável do pdftoppm (poppler-utils). Padrão: "pdftoppm", procurado no PATH.
	PdftoppmPath string
	// Language é o idioma do reconhecimento; aceita combinação ("por+eng"). Padrão: "por".
	Language string
	// DPI é a resolução da renderização. Padrão: 300 (ADR-010).
	DPI int
	// PageSegMode é o modo de segmentação de página (--psm). Padrão: 6, bloco uniforme de texto,
	// que mantém em uma só linha as colunas de um extrato.
	PageSegMode int
	// PageTimeout limita renderização mais reconhecimento de cada página. Padrão: 2 minutos.
	PageTimeout time.Duration
	// Concurrency é o número de páginas processadas ao mesmo tempo. Padrão: 2.
	Concurrency int
	// MaxPages é o teto de páginas por documento. Padrão: 200.
	MaxPages int
	// TempDir é onde o diretório de trabalho é criado. Padrão: diretório temporário do sistema.
	TempDir string
}

// Tesseract implementa parsed.OCREngine e WordRecognizer executando pdftoppm e tesseract.
type Tesseract struct {
	opts TesseractOptions

	mu      sync.Mutex
	probed  time.Time
	status  probeResult
	hasProb bool
}

type probeResult struct {
	ok        bool
	reason    string
	tesseract string
	pdftoppm  string
	version   string
}

// ErrOCRLimit indica documento acima dos tetos do motor de OCR.
var ErrOCRLimit = errors.New("documento acima do limite do OCR")

const (
	probeTimeout = 15 * time.Second
	// negativeProbeTTL é por quanto tempo uma verificação negativa é reaproveitada. A positiva
	// vale pela vida do processo: binário não some com o worker no ar.
	negativeProbeTTL = time.Minute
	maxTSVBytes      = 32 << 20
	maxStderrBytes   = 8 << 10
	// maxImageBytes recusa página cuja renderização saiu desproporcional (folha de dimensões absurdas).
	maxImageBytes = 128 << 20
)

// NewTesseract cria o motor. Nenhum processo é executado até a primeira chamada.
func NewTesseract(opts TesseractOptions) *Tesseract {
	if opts.TesseractPath == "" {
		opts.TesseractPath = "tesseract"
	}
	if opts.PdftoppmPath == "" {
		opts.PdftoppmPath = "pdftoppm"
	}
	if opts.Language == "" {
		opts.Language = "por"
	}
	if opts.DPI <= 0 {
		opts.DPI = 300
	}
	if opts.PageSegMode <= 0 {
		opts.PageSegMode = 6
	}
	if opts.PageTimeout <= 0 {
		opts.PageTimeout = 2 * time.Minute
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 2
	}
	if opts.MaxPages <= 0 {
		opts.MaxPages = 200
	}
	return &Tesseract{opts: opts}
}

// Name identifica o motor e, quando já verificada, a versão instalada.
func (t *Tesseract) Name() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hasProb && t.status.version != "" {
		return "tesseract " + t.status.version
	}
	return "tesseract"
}

// Language devolve o idioma configurado.
func (t *Tesseract) Language() string { return t.opts.Language }

// Available verifica de fato a presença dos dois binários e do idioma, com cache.
func (t *Tesseract) Available() bool {
	ok, _ := t.Status()
	return ok
}

// Status devolve a disponibilidade e, quando indisponível, o motivo, para diagnóstico.
func (t *Tesseract) Status() (bool, string) {
	p := t.probe()
	return p.ok, p.reason
}

func (t *Tesseract) probe() probeResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hasProb && (t.status.ok || time.Since(t.probed) < negativeProbeTTL) {
		return t.status
	}
	t.status = t.runProbe()
	t.probed = time.Now()
	t.hasProb = true
	return t.status
}

var versionPattern = regexp.MustCompile(`(?i)tesseract\s+v?([0-9][0-9A-Za-z.\-]*)`)

func (t *Tesseract) runProbe() probeResult {
	var p probeResult
	var err error
	if p.tesseract, err = exec.LookPath(t.opts.TesseractPath); err != nil {
		p.reason = "executável do Tesseract não encontrado"
		return p
	}
	if p.pdftoppm, err = exec.LookPath(t.opts.PdftoppmPath); err != nil {
		p.reason = "executável pdftoppm (poppler-utils) não encontrado"
		return p
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()

	// pdftoppm -v escreve a versão e, conforme a versão do poppler, sai com código diferente
	// de zero; basta o processo ter sido executado.
	if _, _, err := t.exec(ctx, "", p.pdftoppm, 4<<10, "-v"); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			p.reason = "pdftoppm não pôde ser executado"
			return p
		}
	}

	stdout, stderr, err := t.exec(ctx, "", p.tesseract, 64<<10, "--list-langs")
	if err != nil {
		p.reason = "o Tesseract não listou os idiomas instalados"
		return p
	}
	installed := map[string]bool{}
	for _, line := range strings.Split(string(stdout)+"\n"+string(stderr), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.ContainsAny(line, " :") {
			installed[line] = true
		}
	}
	for _, lang := range strings.Split(t.opts.Language, "+") {
		if lang = strings.TrimSpace(lang); lang != "" && !installed[lang] {
			p.reason = fmt.Sprintf("idioma %q do Tesseract não instalado", lang)
			return p
		}
	}

	if stdout, stderr, err = t.exec(ctx, "", p.tesseract, 16<<10, "--version"); err == nil {
		if m := versionPattern.FindSubmatch(append(stdout, stderr...)); m != nil {
			p.version = string(m[1])
		}
	}
	p.ok = true
	return p
}

// RecognizePDF renderiza e reconhece todas as páginas do PDF.
func (t *Tesseract) RecognizePDF(ctx context.Context, data []byte) ([]parsed.OCRPage, error) {
	pages, err := t.RecognizePages(ctx, data, nil)
	if err != nil {
		return nil, err
	}
	out := make([]parsed.OCRPage, len(pages))
	for i := range pages {
		out[i] = pages[i].OCRPage
	}
	return out, nil
}

// RecognizePages renderiza e reconhece as páginas indicadas (a partir de 1); nil significa todas.
func (t *Tesseract) RecognizePages(ctx context.Context, data []byte, pages []int) ([]RecognizedPage, error) {
	p := t.probe()
	if !p.ok {
		return nil, fmt.Errorf("%w: %s", parsed.ErrOCRUnavailable, p.reason)
	}
	if len(data) == 0 {
		return nil, parsed.ErrEmpty
	}
	if pages == nil {
		n, err := countPages(data)
		if err != nil {
			return nil, err
		}
		for i := 1; i <= n && i <= t.opts.MaxPages+1; i++ {
			pages = append(pages, i)
		}
	} else {
		pages = append([]int(nil), pages...)
		sort.Ints(pages)
	}
	if len(pages) == 0 {
		return nil, parsed.ErrEmpty
	}
	if len(pages) > t.opts.MaxPages {
		return nil, fmt.Errorf("%w: mais de %d páginas para reconhecer", ErrOCRLimit, t.opts.MaxPages)
	}
	for _, n := range pages {
		if n < 1 {
			return nil, fmt.Errorf("número de página inválido: %d", n)
		}
	}

	dir, err := os.MkdirTemp(t.opts.TempDir, "hermes-ocr-")
	if err != nil {
		return nil, errors.New("não foi possível criar o diretório de trabalho do OCR")
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, inputName), data, 0o600); err != nil {
		return nil, errors.New("não foi possível gravar o documento no diretório de trabalho do OCR")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]RecognizedPage, len(pages))
	jobs := make(chan int)
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	workers := t.opts.Concurrency
	if workers > len(pages) {
		workers = len(pages)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				page, err := t.recognizePage(ctx, p, dir, pages[i])
				if err != nil {
					once.Do(func() {
						firstErr = err
						cancel()
					})
					continue
				}
				results[i] = page
			}
		}()
	}
feed:
	for i := range pages {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

const inputName = "entrada.pdf"

func (t *Tesseract) recognizePage(ctx context.Context, p probeResult, dir string, number int) (RecognizedPage, error) {
	pageCtx, cancel := context.WithTimeout(ctx, t.opts.PageTimeout)
	defer cancel()

	// Os arquivos têm nomes fixos dentro do diretório de trabalho: nada do nome original do
	// documento chega à linha de comando nem às mensagens dos programas.
	base := fmt.Sprintf("pagina-%05d", number)
	image := base + ".png"
	defer os.Remove(filepath.Join(dir, image))

	n := strconv.Itoa(number)
	dpi := strconv.Itoa(t.opts.DPI)
	if _, stderr, err := t.exec(pageCtx, dir, p.pdftoppm, 64<<10,
		"-r", dpi, "-f", n, "-l", n, "-gray", "-png", "-singlefile", inputName, base); err != nil {
		return RecognizedPage{}, t.commandError(ctx, pageCtx, "renderização", number, dir, stderr, err)
	}
	info, err := os.Stat(filepath.Join(dir, image))
	if err != nil {
		return RecognizedPage{}, fmt.Errorf("renderização da página %d não produziu imagem", number)
	}
	if info.Size() > maxImageBytes {
		return RecognizedPage{}, fmt.Errorf("%w: a imagem da página %d é grande demais", ErrOCRLimit, number)
	}

	stdout, stderr, err := t.exec(pageCtx, dir, p.tesseract, maxTSVBytes,
		image, "stdout", "-l", t.opts.Language, "--psm", strconv.Itoa(t.opts.PageSegMode),
		"--dpi", dpi, "-c", "tessedit_create_tsv=1")
	if err != nil {
		return RecognizedPage{}, t.commandError(ctx, pageCtx, "reconhecimento", number, dir, stderr, err)
	}
	words, width, height, err := parseTSV(stdout)
	if err != nil {
		return RecognizedPage{}, fmt.Errorf("reconhecimento da página %d: %w", number, err)
	}
	return assemblePage(number, words, width, height, t.opts.DPI), nil
}

var errOutputTooLarge = errors.New("saída do programa acima do limite")

// exec roda um programa com argumentos em lista, sem shell, e devolve as saídas limitadas.
func (t *Tesseract) exec(ctx context.Context, dir, bin string, maxStdout int, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	// Com várias páginas em paralelo, um Tesseract por núcleo rende mais que vários disputando threads.
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	out := &limitedBuffer{max: maxStdout}
	errOut := &limitedBuffer{max: maxStderrBytes}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	if err == nil && out.overflow {
		err = errOutputTooLarge
	}
	return out.buf.Bytes(), errOut.buf.Bytes(), err
}

func (t *Tesseract) commandError(parent, pageCtx context.Context, step string, number int, dir string, stderr []byte, err error) error {
	if parentErr := parent.Err(); parentErr != nil {
		return parentErr
	}
	if errors.Is(pageCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s da página %d excedeu o tempo limite de %s", step, number, t.opts.PageTimeout)
	}
	if errors.Is(err, errOutputTooLarge) {
		return fmt.Errorf("%s da página %d: %w", step, number, ErrOCRLimit)
	}
	if detail := summarizeStderr(stderr, dir); detail != "" {
		return fmt.Errorf("%s da página %d falhou: %s", step, number, detail)
	}
	return fmt.Errorf("%s da página %d falhou", step, number)
}

var whitespace = regexp.MustCompile(`\s+`)

// pathLike reconhece caminhos absolutos (POSIX e Windows) em mensagens de programas externos.
var pathLike = regexp.MustCompile(`(?:[A-Za-z]:)?[\\/][^\s:"']*[\\/][^\s:"']*`)

// summarizeStderr reduz a saída de erro a uma linha curta, sem caminhos do sistema de arquivos.
func summarizeStderr(stderr []byte, dir string) string {
	s := string(bytes.ToValidUTF8(stderr, []byte("?")))
	if dir != "" {
		s = strings.ReplaceAll(s, dir, "")
		s = strings.ReplaceAll(s, filepath.ToSlash(dir), "")
	}
	s = pathLike.ReplaceAllString(s, "<caminho>")
	s = strings.TrimSpace(whitespace.ReplaceAllString(s, " "))
	const max = 240
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

// limitedBuffer guarda até max bytes e registra se houve excedente, que é descartado.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.max - b.buf.Len()
	if room >= len(p) {
		return b.buf.Write(p)
	}
	if room > 0 {
		b.buf.Write(p[:room])
	}
	b.overflow = true
	return len(p), nil
}

// countPages conta as páginas do PDF sem executar nada externo.
func countPages(data []byte) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			n, err = 0, fmt.Errorf("%w: estrutura do PDF inválida", parsed.ErrCorrupted)
		}
	}()
	r, openErr := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if openErr != nil {
		return 0, classifyOpenError(openErr)
	}
	n = r.NumPage()
	if n <= 0 {
		return 0, parsed.ErrEmpty
	}
	return n, nil
}
