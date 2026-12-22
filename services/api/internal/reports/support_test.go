package reports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xuri/excelize/v2"

	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/dbtest"
)

// dirStorage é o dublê do armazenamento: endereçado por conteúdo num diretório temporário,
// como o armazenamento real, para exercitar o compartilhamento de chave entre arquivos idênticos.
type dirStorage struct {
	mu      sync.Mutex
	dir     string
	puts    int
	deletes int
	failPut error
}

func newDirStorage(t *testing.T) *dirStorage {
	return &dirStorage{dir: t.TempDir()}
}

func (s *dirStorage) Put(_ context.Context, r io.Reader) (string, string, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failPut != nil {
		return "", "", 0, s.failPut
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", "", 0, err
	}
	sum := sha256.Sum256(data)
	checksum := hex.EncodeToString(sum[:])
	key := "sha256/" + checksum
	if err := os.WriteFile(filepath.Join(s.dir, checksum), data, 0o600); err != nil {
		return "", "", 0, err
	}
	s.puts++
	return key, checksum, int64(len(data)), nil
}

func (s *dirStorage) path(key string) string {
	return filepath.Join(s.dir, filepath.Base(key))
}

type readSeekCloser struct{ *bytes.Reader }

func (readSeekCloser) Close() error { return nil }

func (s *dirStorage) Open(_ context.Context, key string) (io.ReadSeekCloser, error) {
	data, err := os.ReadFile(s.path(key))
	if err != nil {
		return nil, errors.New("documento não encontrado no armazenamento")
	}
	return readSeekCloser{bytes.NewReader(data)}, nil
}

func (s *dirStorage) Stat(_ context.Context, key string) (int64, error) {
	info, err := os.Stat(s.path(key))
	if err != nil {
		return 0, errors.New("documento não encontrado no armazenamento")
	}
	return info.Size(), nil
}

func (s *dirStorage) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes++
	return os.Remove(s.path(key))
}

func (s *dirStorage) exists(key string) bool {
	_, err := os.Stat(s.path(key))
	return err == nil
}

func (s *dirStorage) read(t *testing.T, key string) []byte {
	t.Helper()
	data, err := os.ReadFile(s.path(key))
	if err != nil {
		t.Fatalf("arquivo %s ausente no storage: %v", key, err)
	}
	return data
}

// fakeQueue registra o que foi enfileirado. A transação recebida precisa estar viva: o dublê a usa.
type fakeQueue struct {
	mu       sync.Mutex
	enqueued []enqueuedTask
	notified []string
	fail     error
}

type enqueuedTask struct {
	Queue, Type, Key string
	ClientID         *uuid.UUID
	Payload          any
}

func (q *fakeQueue) EnqueueTx(ctx context.Context, tx pgx.Tx, queue, taskType string, clientID *uuid.UUID,
	payload any, idempotencyKey string) (uuid.UUID, error) {
	if q.fail != nil {
		return uuid.Nil, q.fail
	}
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		return uuid.Nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.enqueued = append(q.enqueued, enqueuedTask{Queue: queue, Type: taskType, Key: idempotencyKey,
		ClientID: clientID, Payload: payload})
	return uuid.New(), nil
}

func (q *fakeQueue) Notify(_ context.Context, queue string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.notified = append(q.notified, queue)
}

type env struct {
	t       *testing.T
	app     *db.DB
	admin   *pgxpool.Pool
	storage *dirStorage
	queue   *fakeQueue
	service *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := dbtest.App(t)
	admin := dbtest.Admin(t)
	storage := newDirStorage(t)
	queue := &fakeQueue{}
	return &env{t: t, app: app, admin: admin, storage: storage, queue: queue,
		service: NewService(NewRepository(app), storage, queue)}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

type txSeed struct {
	Direction    string
	Kind         string
	Gross        string
	Net          *string
	Fee          *string
	Tax          *string
	Discount     *string
	Currency     string
	OccurredAt   time.Time
	SettledAt    *time.Time
	Status       string
	Description  string
	Counterparty *string
	AccountID    *uuid.UUID
	SourceKind   string
	IngestionID  *uuid.UUID
	Deleted      bool
}

func str(value string) *string { return &value }

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.admin.Exec(context.Background(), query, args...); err != nil {
		e.t.Fatalf("massa de teste: %v", err)
	}
}

func (e *env) seedRaw(clientID uuid.UUID, ingestionID *uuid.UUID) uuid.UUID {
	e.t.Helper()
	kind := "manual"
	if ingestionID != nil {
		kind = "file"
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO raw_records (client_id, source_kind, ingestion_id, provider_key, record_type, payload, payload_hash)
		VALUES ($1, $2, $3, 'teste', 'transaction', '{"origem":"teste"}'::jsonb, repeat('a', 64)) RETURNING id`,
		clientID, kind, ingestionID).Scan(&id)
	if err != nil {
		e.t.Fatalf("raw_record: %v", err)
	}
	return id
}

func (e *env) seedIngestion(f dbtest.Fixture, status string) uuid.UUID {
	e.t.Helper()
	sum := sha256.Sum256([]byte(uuid.NewString()))
	var imported *time.Time
	if status == "imported" {
		now := time.Now()
		imported = &now
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO ingestions (client_id, company_id, target, uploaded_by, file_name, file_size, storage_key,
		                        checksum_sha256, detected_format, status, imported_at)
		VALUES ($1, $2, 'transactions', $3, 'vendas.csv', 10, $4, $5, 'csv', $6, $7) RETURNING id`,
		f.ClientID, f.CompanyID, f.UserID, "sha256/"+hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:]),
		status, imported).Scan(&id)
	if err != nil {
		e.t.Fatalf("ingestão: %v", err)
	}
	return id
}

func (e *env) seedTx(f dbtest.Fixture, s txSeed) uuid.UUID {
	e.t.Helper()
	if s.Direction == "" {
		s.Direction = "inflow"
	}
	if s.Kind == "" {
		s.Kind = "sale"
	}
	if s.Currency == "" {
		s.Currency = "BRL"
	}
	if s.Status == "" {
		s.Status = "settled"
	}
	if s.SourceKind == "" {
		s.SourceKind = "manual"
		if s.IngestionID != nil {
			s.SourceKind = "file"
		}
	}
	if s.OccurredAt.IsZero() {
		s.OccurredAt = time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	}
	raw := e.seedRaw(f.ClientID, s.IngestionID)
	var deleted *time.Time
	if s.Deleted {
		now := time.Now()
		deleted = &now
	}
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO transactions (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, raw_record_id, ingestion_id, direction, kind, gross_amount, net_amount,
		        fee_amount, tax_amount, discount_amount, currency, occurred_at, settled_at, competence_date,
		        counterparty_name, description, status, idempotency_key, justification, deleted_at)
		VALUES ($1, $2, $3, $4, 'teste', $5, $6, $7, $8, $9, $10::numeric, $11::numeric, $12::numeric,
		        $13::numeric, $14::numeric, $15, $16, $17, ($16::timestamptz AT TIME ZONE 'America/Sao_Paulo')::date,
		        $18, $19, $20, $21, 'massa de teste', $22)
		RETURNING id`,
		f.ClientID, f.CompanyID, s.AccountID, s.SourceKind, "reg-"+uuid.NewString(), raw, s.IngestionID,
		s.Direction, s.Kind, s.Gross, s.Net, s.Fee, s.Tax, s.Discount, s.Currency, s.OccurredAt, s.SettledAt,
		s.Counterparty, s.Description, s.Status, uuid.NewString(), deleted).Scan(&id)
	if err != nil {
		e.t.Fatalf("transação: %v", err)
	}
	return id
}

func (e *env) seedMovement(f dbtest.Fixture, direction, amount string, balance *string, at time.Time, description string) uuid.UUID {
	e.t.Helper()
	raw := e.seedRaw(f.ClientID, nil)
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO financial_movements (client_id, company_id, financial_account_id, source_kind, source_system,
		        source_record_id, direction, amount, balance_after, occurred_at, description, raw_record_id,
		        idempotency_key)
		VALUES ($1, $2, $3, 'manual', 'teste', $4, $5, $6::numeric, $7::numeric, $8, $9, $10, $11) RETURNING id`,
		f.ClientID, f.CompanyID, f.AccountID, "mov-"+uuid.NewString(), direction, amount, balance, at,
		description, raw, uuid.NewString()).Scan(&id)
	if err != nil {
		e.t.Fatalf("movimentação: %v", err)
	}
	return id
}

func (e *env) newUser(name string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := e.admin.QueryRow(context.Background(), `
		INSERT INTO users (email, full_name, password_hash, status) VALUES ($1, $2, 'x', 'active') RETURNING id`,
		"teste-"+uuid.NewString()[:8]+"@hermes.test", name).Scan(&id)
	if err != nil {
		e.t.Fatalf("usuário: %v", err)
	}
	e.t.Cleanup(func() { dbtest.PurgeUser(e.t, e.admin, id) })
	return id
}

// export cria e gera um relatório, devolvendo o registro final.
func (e *env) export(scope db.Scope, reportType, format string, filters map[string]any) *Report {
	e.t.Helper()
	ctx := ctxT(e.t)
	report, fields, err := e.service.Create(ctx, scope, CreateRequest{Type: reportType, Format: format, Filters: filters}, RequestInfo{})
	if err != nil {
		e.t.Fatalf("criação do relatório falhou: %v", err)
	}
	if len(fields) > 0 {
		e.t.Fatalf("criação do relatório recusada: %+v", fields)
	}
	if err := e.service.Generate(ctx, report.ID); err != nil {
		e.t.Fatalf("geração falhou: %v", err)
	}
	return e.reload(report.ID)
}

func (e *env) reload(id uuid.UUID) *Report {
	e.t.Helper()
	report, err := e.service.Get(ctxT(e.t), db.UnrestrictedScope(nil), id)
	if err != nil {
		e.t.Fatalf("releitura do relatório falhou: %v", err)
	}
	return report
}

func (e *env) content(report *Report) []byte {
	e.t.Helper()
	if report.Status != StatusReady || report.storageKey == nil {
		e.t.Fatalf("relatório não está pronto: status=%s motivo=%v", report.Status, deref(report.FailureReason))
	}
	return e.storage.read(e.t, *report.storageKey)
}

func parseCSV(t *testing.T, data []byte) (header []string, rows [][]string) {
	t.Helper()
	if !bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("CSV sem BOM UTF-8")
	}
	reader := csv.NewReader(bytes.NewReader(data[3:]))
	all, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("CSV ilegível: %v", err)
	}
	if len(all) == 0 {
		t.Fatalf("CSV sem cabeçalho")
	}
	return all[0], all[1:]
}

func openXLSX(t *testing.T, data []byte) *excelize.File {
	t.Helper()
	file, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("XLSX ilegível: %v", err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func columnIndex(t *testing.T, header []string, name string) int {
	t.Helper()
	for i, item := range header {
		if item == name {
			return i
		}
	}
	t.Fatalf("coluna %q ausente em %v", name, header)
	return -1
}

func columnValues(rows [][]string, index int) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		value := ""
		if index < len(row) {
			value = row[index]
		}
		out = append(out, value)
	}
	return out
}
