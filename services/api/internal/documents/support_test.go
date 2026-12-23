package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// env monta a biblioteca real: PostgreSQL com RLS, armazenamento em diretório temporário e fila durável.
type env struct {
	t       *testing.T
	app     *db.DB
	admin   *pgxpool.Pool
	fx      dbtest.Fixture
	store   *storage.Store
	svc     *Service
	clients []uuid.UUID
}

var testPolicy = RetentionPolicy{FiscalYears: 5, ContractYears: 10, PurgeEnabled: true}

// newEnv cria o ambiente. ocr pode ser nil: nesse caso PDF digitalizado falha por falta de OCR.
func newEnv(t *testing.T, ocr parsed.OCREngine) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	store, err := storage.New(t.TempDir(), 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, app: app, admin: admin, store: store}
	e.fx = e.fixture()
	parser := parsers.New(pdfocr.NewPDF(ocr, pdfocr.Options{}))
	e.svc = NewService(NewRepository(app, testPolicy), store, jobs.NewQueue(app, nil, nil), parser)
	return e
}

func (e *env) fixture() dbtest.Fixture {
	fx := dbtest.NewFixture(e.t, e.admin)
	e.clients = append(e.clients, fx.ClientID)
	return fx
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func audit(fx dbtest.Fixture) ops.Entry {
	user := fx.UserID
	return ops.Entry{ActorUserID: &user, ActorType: "user", RequestID: "teste-" + uuid.NewString()[:8]}
}

func sum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func upload(name string, data []byte) Upload {
	return Upload{Name: name, MimeType: "application/octet-stream", Content: bytes.NewReader(data)}
}

// create envia um documento do tipo informado para a empresa da fixture.
func (e *env) create(fx dbtest.Fixture, docType, name string, data []byte, mutate ...func(*Metadata)) *Document {
	e.t.Helper()
	m := Metadata{CompanyID: &fx.CompanyID, DocType: docType}
	for _, fn := range mutate {
		fn(&m)
	}
	doc, err := e.svc.Create(ctxT(e.t), fx.Scope(), audit(fx), m, upload(name, data))
	if err != nil {
		e.t.Fatalf("envio de %s: %v", name, err)
	}
	return doc
}

// drain executa, chamando o handler diretamente, as tarefas de documentos enfileiradas para os
// clientes do teste, até a fila esvaziar. Devolve os erros que o handler retornou.
func (e *env) drain() []error {
	e.t.Helper()
	ctx := ctxT(e.t)
	var failures []error
	for round := 0; round < 10; round++ {
		rows, err := e.admin.Query(ctx,
			`SELECT id, task_type, client_id, payload::text, max_attempts FROM tasks
			 WHERE client_id = ANY($1) AND queue = $2 AND status = 'queued' ORDER BY created_at, id`, e.clients, QueueName)
		if err != nil {
			e.t.Fatal(err)
		}
		var pending []jobs.Job
		for rows.Next() {
			job := jobs.Job{Queue: QueueName, Attempt: 1}
			var payload string
			if err := rows.Scan(&job.ID, &job.Type, &job.ClientID, &payload, &job.MaxAttempts); err != nil {
				e.t.Fatal(err)
			}
			job.Payload = json.RawMessage(payload)
			pending = append(pending, job)
		}
		rows.Close()
		if len(pending) == 0 {
			return failures
		}
		for _, job := range pending {
			if err := e.svc.HandleExtract(ctx, job); err != nil {
				failures = append(failures, err)
			}
			if _, err := e.admin.Exec(ctx,
				`UPDATE tasks SET status = 'succeeded', finished_at = now() WHERE id = $1`, job.ID); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	e.t.Fatal("a fila de documentos não esvaziou")
	return nil
}

func (e *env) get(fx dbtest.Fixture, id uuid.UUID) *Document {
	e.t.Helper()
	doc, err := e.svc.Get(ctxT(e.t), fx.Scope(), id)
	if err != nil {
		e.t.Fatalf("leitura do documento: %v", err)
	}
	return doc
}

func (e *env) extractions(fx dbtest.Fixture, id uuid.UUID) []Extraction {
	e.t.Helper()
	out, err := e.svc.Extractions(ctxT(e.t), fx.Scope(), id, ExtractionFilter{})
	if err != nil {
		e.t.Fatalf("leitura das extrações: %v", err)
	}
	return out
}

func (e *env) download(fx dbtest.Fixture, id uuid.UUID, version int) []byte {
	e.t.Helper()
	file, err := e.svc.Open(ctxT(e.t), fx.Scope(), audit(fx), id, version)
	if err != nil {
		e.t.Fatalf("download da versão %d: %v", version, err)
	}
	defer file.Content.Close()
	data, err := io.ReadAll(file.Content)
	if err != nil {
		e.t.Fatal(err)
	}
	return data
}

// storedKey lê, pela conexão administrativa, a chave do armazenamento de uma versão.
func (e *env) storedKey(documentID uuid.UUID, version int) string {
	e.t.Helper()
	var key string
	if err := e.admin.QueryRow(ctxT(e.t),
		`SELECT storage_key FROM document_versions WHERE document_id = $1 AND version = $2`, documentID, version).
		Scan(&key); err != nil {
		e.t.Fatal(err)
	}
	return key
}

func (e *env) logCount(clientID uuid.UUID, action string) int {
	e.t.Helper()
	var n int
	if err := e.admin.QueryRow(ctxT(e.t),
		`SELECT count(*) FROM activity_logs WHERE client_id = $1 AND action = $2`, clientID, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// Texto de contrato usado nos testes: massa de teste, não legislação nem contrato real.
var contractLines = []string{
	"CONTRATO DE CREDENCIAMENTO",
	"Cláusula 5. A CONTRATANTE pagará a taxa de 2,49% sobre o valor bruto de cada transação.",
	"Cláusula 6. A tarifa fixa por transação aprovada é de R$ 0,39.",
	"Cláusula 8. O atraso sujeita a parte a multa de 2% sobre o débito e juros de 1% ao mês.",
	"Cláusula 9. Os valores serão reajustados anualmente pela variação do IPCA.",
	"Cláusula 10. Qualquer das partes poderá rescindir o contrato mediante aviso prévio de 30 dias.",
}

// textPDF gera um PDF com camada de texto, uma linha por elemento, e uma página por grupo.
func textPDF(t *testing.T, pages ...[]string) []byte {
	t.Helper()
	f := fpdf.New("P", "mm", "A4", "")
	f.SetFont("Helvetica", "", 10)
	tr := f.UnicodeTranslatorFromDescriptor("")
	for _, lines := range pages {
		f.AddPage()
		for _, line := range lines {
			f.CellFormat(0, 6, tr(line), "", 1, "L", false, 0, "")
		}
	}
	var buf bytes.Buffer
	if err := f.Output(&buf); err != nil {
		t.Fatalf("gerar PDF de teste: %v", err)
	}
	return buf.Bytes()
}

// scannedPDF gera um PDF de uma página ocupada por uma imagem, sem camada de texto.
func scannedPDF(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 210, 297))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	for y := 20; y < 260; y += 14 {
		draw.Draw(img, image.Rect(15, y, 190, y+5), image.NewUniform(color.Gray{Y: shade}), image.Point{}, draw.Src)
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	f := fpdf.New("P", "mm", "A4", "")
	f.AddPage()
	opt := fpdf.ImageOptions{ImageType: "PNG"}
	f.RegisterImageOptionsReader("pagina", opt, bytes.NewReader(pngData.Bytes()))
	f.ImageOptions("pagina", 0, 0, 210, 297, false, opt, 0, "")
	var buf bytes.Buffer
	if err := f.Output(&buf); err != nil {
		t.Fatalf("gerar PDF digitalizado de teste: %v", err)
	}
	return buf.Bytes()
}

// fakeOCR é um dublê de parsed.OCREngine: devolve o texto e a confiança configurados.
type fakeOCR struct {
	text       string
	confidence float64
}

func (f *fakeOCR) Name() string     { return "ocr-de-teste" }
func (f *fakeOCR) Language() string { return "por" }
func (f *fakeOCR) Available() bool  { return true }

func (f *fakeOCR) RecognizePDF(_ context.Context, _ []byte) ([]parsed.OCRPage, error) {
	return []parsed.OCRPage{{Number: 1, Text: f.text, Lines: []string{f.text}, Confidence: f.confidence}}, nil
}

// jobOf monta a tarefa como o runner a entregaria, para o cliente informado.
func jobOf(id, clientID uuid.UUID, payload string) jobs.Job {
	return jobs.Job{ID: id, Queue: QueueName, Type: TaskExtract, ClientID: &clientID,
		Payload: json.RawMessage(payload), Attempt: 1, MaxAttempts: 5}
}
