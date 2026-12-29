package ingestion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/notify"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// jobPayload é o corpo das tarefas ingestion.parse e ingestion.validate.
type jobPayload struct {
	IngestionID uuid.UUID `json:"ingestion_id"`
	// Attempt é a tentativa da ingestão a que a tarefa se refere; tarefa de tentativa antiga é ignorada.
	Attempt int `json:"attempt"`
	// Run é o número do pedido de validação (só em ingestion.validate).
	Run int `json:"run,omitempty"`
}

// JobRegistrar é o que o pipeline usa de jobs.Runner.
type JobRegistrar interface {
	Handle(taskType string, h jobs.Handler)
}

// RegisterJobs registra os handlers ingestion.parse e ingestion.validate. O runner precisa
// atender a fila QueueName.
func (s *Service) RegisterJobs(runner JobRegistrar) {
	runner.Handle(TaskParse, s.HandleParse)
	runner.Handle(TaskValidate, s.HandleValidate)
}

func decodeJob(job jobs.Job) (jobPayload, db.Scope, error) {
	var p jobPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.IngestionID == uuid.Nil {
		return p, db.Scope{}, jobs.Permanent(errors.New("payload da tarefa de ingestão ilegível"))
	}
	if job.ClientID == nil {
		return p, db.Scope{}, jobs.Permanent(errors.New("tarefa de ingestão sem cliente"))
	}
	// O worker enxerga apenas o cliente da tarefa: um identificador trocado no payload não alcança outra carteira.
	return p, db.Scope{ClientIDs: []uuid.UUID{*job.ClientID}}, nil
}

// failureReason traduz o erro de leitura para o motivo exibido ao operador e diz se é definitivo.
func failureReason(err error) (reason string, permanent bool) {
	detail := func(prefix string) string {
		text := strings.TrimSpace(err.Error())
		if runes := []rune(text); len(runes) > 300 {
			text = string(runes[:300]) + "…"
		}
		return prefix + " Detalhe: " + text + "."
	}
	switch {
	case errors.Is(err, parsed.ErrEncrypted):
		return "O arquivo está protegido por senha. Remova a senha e envie novamente.", true
	case errors.Is(err, parsed.ErrOCRUnavailable):
		return "O documento é digitalizado e o motor de OCR não está disponível neste ambiente. Nenhum valor foi lido.", true
	case errors.Is(err, pdfocr.ErrOCRLimit):
		return detail("O documento excede os limites do OCR e não foi lido."), true
	case errors.Is(err, pdfocr.ErrLimit), errors.Is(err, parsers.ErrLimitExceeded):
		return detail("O arquivo excede os limites de leitura e não foi lido."), true
	case errors.Is(err, parsed.ErrUnsupportedFormat):
		return detail("Formato de arquivo não suportado. Envie OFX, CSV, XLSX, XLS ou PDF."), true
	case errors.Is(err, parsed.ErrEmpty):
		return "O arquivo não tem conteúdo aproveitável.", true
	case errors.Is(err, parsed.ErrCorrupted):
		return "O arquivo está corrompido ou ilegível e não pôde ser lido.", true
	case errors.Is(err, storage.ErrNotFound):
		return "O arquivo original não foi encontrado no armazenamento.", true
	case errors.Is(err, storage.ErrCorrupted), errors.Is(err, storage.ErrInvalidKey):
		return "O arquivo armazenado não confere com o checksum registrado; a leitura foi recusada.", true
	}
	return "A leitura do arquivo falhou por um erro interno.", false
}

// readFailure decide o destino de um erro de leitura dentro de um job: erro definitivo (ou
// transitório na última tentativa) marca a ingestão como failed; os demais voltam para a fila.
func (s *Service) readFailure(ctx context.Context, scope db.Scope, job jobs.Job, p jobPayload, from string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	reason, permanent := failureReason(err)
	if !permanent && job.Attempt < job.MaxAttempts {
		return err
	}
	if !permanent {
		reason = "A leitura do arquivo falhou repetidas vezes por erro interno. Reprocesse a importação ou acione o suporte."
	}
	applied, failErr := s.finish(ctx, scope, p, from, StatusFailed, reason)
	if failErr != nil {
		return failErr
	}
	if !applied {
		// A ingestão mudou de estado no meio da leitura (descartada ou reprocessada): não há o que registrar.
		return nil
	}
	return jobs.Permanent(err)
}

// finish encerra uma etapa em failed ou rejected, se a ingestão ainda estiver no estado esperado.
// applied diz se a transição foi gravada.
func (s *Service) finish(ctx context.Context, scope db.Scope, p jobPayload, from, status, reason string) (applied bool, err error) {
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := getRecord(ctx, tx, p.IngestionID, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if rec.Status != from || rec.Attempt != p.Attempt {
			return nil
		}
		if err := deleteUnpromotedStaging(ctx, tx, rec.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET status = $2, failure_reason = $3 WHERE id = $1`, rec.ID, status, reason); err != nil {
			return err
		}
		applied = true
		return s.record(ctx, tx, rec, "ingestion."+status, rec.Status,
			map[string]any{"status": status, "failure_reason": reason, "attempt": rec.Attempt},
			"warning", "Importação não concluída: "+rec.FileName, reason)
	})
	return applied && err == nil, err
}

// record grava a trilha da etapa do worker e avisa o autor do upload.
func (s *Service) record(ctx context.Context, tx pgx.Tx, rec *record, action, before string, after map[string]any,
	severity, title, body string) error {
	if err := ops.LogTx(ctx, tx, ops.Entry{
		ClientID: &rec.ClientID, ActorType: "worker", Action: action, EntityType: "ingestion",
		EntityID: rec.ID.String(), Before: map[string]any{"status": before}, After: after,
	}); err != nil {
		return err
	}
	if rec.UploadedBy == nil || title == "" {
		return nil
	}
	if err := ops.NotifyTx(ctx, tx, ops.Notification{
		ClientID: &rec.ClientID, UserID: &rec.UploadedBy.ID, Kind: action, Severity: severity,
		Title: title, Body: body, EntityType: "ingestion", EntityID: rec.ID.String(),
	}); err != nil {
		return err
	}
	return s.mailOutcome(ctx, tx, rec, action, body)
}

// mailOutcome avisa por e-mail quem enviou o arquivo, e só nos dois desfechos definitivos: o que
// entrou na base e o que não entrou. Estado intermediário não vira e-mail.
func (s *Service) mailOutcome(ctx context.Context, tx pgx.Tx, rec *record, action, reason string) error {
	if s.mailer == nil || rec.UploadedBy == nil {
		return nil
	}
	var template string
	switch action {
	case "ingestion.imported":
		template = "ingestion.completed"
	case "ingestion.failed", "ingestion.rejected":
		template = "ingestion.failed"
	default:
		return nil
	}
	facts := []notify.Fact{{Label: "Arquivo", Value: rec.FileName, Mono: true}}
	if reason != "" {
		facts = append(facts, notify.Fact{Label: "Motivo", Value: reason})
	}
	return s.mailer.EnqueueToUserTx(ctx, tx, rec.UploadedBy.ID, notify.Request{
		Template:   template,
		ClientID:   &rec.ClientID,
		EntityType: "ingestion",
		EntityID:   rec.ID.String(),
		Vars:       map[string]string{"file_name": rec.FileName},
		Facts:      facts,
		ActionPath: "/importacao/" + rec.ID.String(),
	})
}

// HandleParse executa ingestion.parse: lê o original e decide o próximo estado.
// É idempotente: reexecutado depois de concluído, não faz nada.
func (s *Service) HandleParse(ctx context.Context, job jobs.Job) error {
	return s.settle(ctx, job, s.handleParse(ctx, job))
}

func (s *Service) handleParse(ctx context.Context, job jobs.Job) error {
	p, scope, err := decodeJob(job)
	if err != nil {
		return err
	}
	var rec *record
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRecord(ctx, tx, p.IngestionID, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Attempt != p.Attempt || (current.Status != StatusUploaded && current.Status != StatusParsing) {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE ingestions SET status = 'parsing' WHERE id = $1`, current.ID); err != nil {
			return err
		}
		rec = current
		return nil
	})
	if err != nil || rec == nil {
		return err
	}

	data, err := s.readFile(ctx, rec.storageKey)
	var file *parsed.File
	if err == nil {
		file, err = s.parser.Parse(ctx, parsed.Input{Name: rec.FileName, Data: data})
		if err == nil && file == nil {
			err = parsed.ErrCorrupted
		}
	}
	if err != nil {
		return s.readFailure(ctx, scope, job, p, StatusParsing, err)
	}
	data = nil

	notify := false
	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRecord(ctx, tx, p.IngestionID, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Attempt != p.Attempt || current.Status != StatusParsing {
			return nil
		}
		next, reason, patch := s.afterParse(current, file)

		var confidence *string
		if file.OCR != nil {
			value := file.OCR.Confidence
			if math.IsNaN(value) || value < 0 {
				value = 0
			}
			if value > 1 {
				value = 1
			}
			text := strconv.FormatFloat(value, 'f', 4, 64)
			confidence = &text
		}
		var failure *string
		if reason != "" {
			failure = &reason
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET status = $2, detected_format = $3, ocr_applied = $4, ocr_confidence = $5::numeric,
				ocr_confirmed_by = NULL, ocr_confirmed_at = NULL, failure_reason = $6
			 WHERE id = $1`, current.ID, next, string(file.Format), file.OCR != nil, confidence, failure); err != nil {
			return err
		}
		if err := mergeMeta(ctx, tx, current.ID, patch); err != nil {
			return err
		}
		after := map[string]any{
			"status": next, "detected_format": string(file.Format), "ocr_applied": file.OCR != nil,
			"ocr_confidence": confidence, "tables": len(file.Tables), "statements": len(file.Statements),
			"attempt": current.Attempt,
		}
		if reason != "" {
			after["failure_reason"] = reason
		}
		switch next {
		case StatusValidating:
			if err := s.startValidation(ctx, tx, current); err != nil {
				return err
			}
			notify = true
			return s.record(ctx, tx, current, "ingestion.parsed", StatusParsing, after, "", "", "")
		case StatusAwaitingMapping:
			return s.record(ctx, tx, current, "ingestion.parsed", StatusParsing, after, "info",
				"Arquivo lido: confirme o mapeamento de colunas", current.FileName)
		}
		return s.record(ctx, tx, current, "ingestion."+next, StatusParsing, after, "warning",
			"Importação não concluída: "+current.FileName, reason)
	})
	if err != nil {
		return err
	}
	if notify {
		s.queue.Notify(ctx, QueueName)
	}
	return nil
}

// afterParse decide o estado seguinte à leitura e monta o que vai para parse_meta.
func (s *Service) afterParse(rec *record, file *parsed.File) (next, reason string, patch map[string]any) {
	warnings := file.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	patch = map[string]any{
		"warnings": warnings, "meta": file.Meta, "ocr": file.OCR,
		"suggestion": nil, "statements": nil, "parsed": nil,
	}
	if file.Format == parsed.FormatOFX {
		infos := make([]StatementInfo, 0, len(file.Statements))
		accounts := map[string]bool{}
		for _, st := range file.Statements {
			infos = append(infos, statementInfo(st))
			accounts[st.BankID+"\x00"+st.BranchID+"\x00"+st.AccountID] = true
		}
		patch["statements"] = infos
		switch {
		case rec.Target != model.TargetBankStatement:
			return StatusFailed, "Arquivo OFX é um extrato bancário e só pode ser importado com o destino \"extrato bancário\".", patch
		case len(accounts) > 1:
			return StatusRejected, fmt.Sprintf("O arquivo OFX traz extratos de %d contas diferentes. "+
				"Importe um arquivo por conta, para que nenhum lançamento caia na conta errada.", len(accounts)), patch
		}
		return StatusValidating, "", patch
	}
	if len(file.Tables) == 0 {
		return StatusFailed, "Nenhuma tabela foi encontrada no arquivo.", patch
	}
	if file.Format == parsed.FormatPDF {
		// As páginas de texto ficam de fora: só as tabelas alimentam a prévia e a validação.
		patch["parsed"] = parsed.File{Format: file.Format, Tables: file.Tables, OCR: file.OCR, Meta: file.Meta, Warnings: file.Warnings}
	}
	patch["suggestion"] = bestSuggestion(file, rec.Target)
	// Só a ingestão nascida do reprocessamento de uma já importada segue sozinha: o mapeamento dela
	// já foi confirmado por alguém para este mesmo arquivo.
	if rec.mapping != nil && rec.ReprocessedFromID != nil {
		if _, issues := prepareMapping(*rec.mapping, file, rec.Target); len(issues) == 0 {
			return StatusValidating, "", patch
		}
	}
	return StatusAwaitingMapping, "", patch
}

// bestSuggestion sugere o mapeamento da tabela mais provável: a completa de maior confiança.
func bestSuggestion(file *parsed.File, target model.Target) *model.Suggestion {
	descriptor := descriptorFor(target)
	var best *model.Suggestion
	for index, table := range file.Tables {
		suggestion := normalize.Suggest(table, target)
		if descriptor != nil {
			suggestion = descriptor.Suggest(table)
		}
		suggestion.Mapping.Table = index
		if suggestion.Mapping.DecimalStyle == "" && (file.Format == parsed.FormatXLSX || file.Format == parsed.FormatXLS) {
			suggestion.Mapping.DecimalStyle = "us"
		}
		if best == nil || (suggestion.Complete && !best.Complete) ||
			(suggestion.Complete == best.Complete && suggestion.Confidence > best.Confidence) {
			current := suggestion
			best = &current
		}
	}
	return best
}

func maskAccount(account string) string {
	account = strings.TrimSpace(account)
	if account == "" {
		return ""
	}
	runes := []rune(account)
	if len(runes) <= 4 {
		return "****"
	}
	return "****" + string(runes[len(runes)-4:])
}

func statementInfo(st parsed.Statement) StatementInfo {
	info := StatementInfo{
		BankID: st.BankID, BranchID: st.BranchID, AccountID: maskAccount(st.AccountID),
		AccountType: st.AccountType, Currency: st.Currency, EntryCount: len(st.Entries),
	}
	if st.PeriodStart != nil {
		text := st.PeriodStart.Format("2006-01-02")
		info.PeriodStart = &text
	}
	if st.PeriodEnd != nil {
		text := st.PeriodEnd.Format("2006-01-02")
		info.PeriodEnd = &text
	}
	if balance := strings.TrimSpace(st.LedgerBalance); balance != "" {
		info.LedgerBalance = &balance
	}
	if st.BalanceAt != nil {
		text := st.BalanceAt.UTC().Format(time.RFC3339)
		info.BalanceAt = &text
	}
	return info
}

// stagingRow é uma linha a gravar em staging_records.
type stagingRow struct {
	tableIndex int
	rowNumber  int
	raw        string
	normalized string
	issues     []model.Issue
	identity   *model.Identity
	entity     *entity.Record
	failed     bool
	duplicate  bool
	dupRow     *int
	dupID      *uuid.UUID
}

func (r *stagingRow) status() string {
	switch {
	case r.failed:
		return RowInvalid
	case r.duplicate:
		return RowDuplicate
	case len(r.issues) > 0:
		return RowWarning
	}
	return RowValid
}

type stagingBuilder struct {
	rows       []stagingRow
	identifier *normalize.Identifier
	seen       map[string]int
}

func (b *stagingBuilder) add(tableIndex, rowNumber int, raw map[string]any, n model.Normalized, issues []model.Issue) error {
	rawJSON, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	normalizedJSON, err := json.Marshal(n)
	if err != nil {
		return err
	}
	row := stagingRow{tableIndex: tableIndex, rowNumber: rowNumber, raw: string(rawJSON), normalized: string(normalizedJSON), issues: issues}
	for _, issue := range issues {
		if issue.Severity == model.SeverityError {
			row.failed = true
		}
	}
	// Linha inválida não consome ordinal: a identidade das válidas não pode depender das inválidas.
	if !row.failed {
		identity := b.identifier.Next(n)
		row.identity = &identity
		if first, repeated := b.seen[identity.SourceRecordID]; repeated {
			row.duplicate = true
			row.dupRow = &first
			id := strings.TrimPrefix(identity.SourceRecordID, "id:")
			row.issues = append(row.issues, model.Issue{
				Field: model.FieldExternalID, Code: model.CodeDuplicateInFile, Severity: model.SeverityError,
				Message: fmt.Sprintf("O identificador %q já aparece na linha %d deste arquivo. Só a primeira ocorrência "+
					"pode ser promovida; se forem lançamentos distintos, o identificador da origem não é único.", id, first),
			})
		} else {
			b.seen[identity.SourceRecordID] = rowNumber
		}
	}
	b.rows = append(b.rows, row)
	return nil
}

// cleanCell remove o caractere nulo, que o JSONB do PostgreSQL não aceita.
func cleanCell(value string) string {
	if strings.IndexByte(value, 0) < 0 {
		return value
	}
	return strings.ReplaceAll(value, "\x00", "")
}

func tabularRaw(table parsed.Table, tableIndex, index, rowNumber int, headers []string,
	redactions map[int]func(string) string) map[string]any {
	cells := make([]string, len(table.Rows[index]))
	for i, cell := range table.Rows[index] {
		cells[i] = cleanCell(cell)
		if redact := redactions[i]; redact != nil {
			cells[i] = redact(cells[i])
		}
	}
	source := map[string]any{"table_index": tableIndex, "table_name": cleanCell(table.Name), "row_number": rowNumber, "row_index": index}
	if table.Page > 0 {
		source["page"] = table.Page
	}
	raw := map[string]any{"cells": cells, "source": source}
	if headers != nil {
		columns := make(map[string]string, len(cells))
		for i, cell := range cells {
			name := ""
			if i < len(headers) {
				name = strings.TrimSpace(cleanCell(headers[i]))
			}
			if name == "" {
				name = fmt.Sprintf("coluna %d", i+1)
			}
			if _, taken := columns[name]; taken {
				name = fmt.Sprintf("%s (coluna %d)", name, i+1)
			}
			columns[name] = cell
		}
		raw["columns"] = columns
	}
	return raw
}

// sourceSystem é a origem lógica das identidades: a conta, em extrato; a empresa, em transações.
//
// Transações continuam em "file:<empresa>" mesmo quando a ingestão informa conta. Trocar para
// "file:<conta>" quebraria a idempotência: o que já foi promovido sob a empresa deixaria de ser
// reconhecido num reprocessamento, e o mesmo relatório importado uma vez com conta e outra sem
// (o campo é opcional) seria promovido em dobro, em silêncio. Origens distintas que reutilizam a
// mesma numeração são tratadas na validação, como conflito de identificador explícito.
func sourceSystem(rec *record) string {
	if rec.Target == model.TargetBankStatement && rec.FinancialAccountID != nil {
		return "file:" + rec.FinancialAccountID.String()
	}
	return "file:" + rec.CompanyID.String()
}

// buildStaging normaliza todas as linhas de dados do arquivo, na ordem do arquivo.
func buildStaging(rec *record, file *parsed.File, opts normalize.Options) ([]stagingRow, error) {
	b := &stagingBuilder{identifier: normalize.NewIdentifier(sourceSystem(rec)), seen: map[string]int{}}
	if file.Format == parsed.FormatOFX {
		for si, st := range file.Statements {
			for ei, entry := range st.Entries {
				n, issues := normalize.Entry(st, entry, opts)
				tags := make(map[string]string, len(entry.Raw))
				for key, value := range entry.Raw {
					tags[cleanCell(key)] = cleanCell(value)
				}
				raw := map[string]any{"ofx": tags, "source": map[string]any{"statement_index": si, "entry_number": ei + 1}}
				if err := b.add(si, ei+1, raw, n, issues); err != nil {
					return nil, err
				}
			}
		}
		return b.rows, nil
	}
	if rec.mapping == nil {
		return nil, errors.New("ingestão tabular sem mapeamento")
	}
	m := *rec.mapping
	table := file.Tables[m.Table]
	var headers []string
	if m.HeaderRow >= 0 && m.HeaderRow < len(table.Rows) {
		headers = table.Rows[m.HeaderRow]
	}
	dataRows := normalize.DataRows(table, m)
	// O número da linha no arquivo identifica a linha em staging; se o leitor não o garantir único,
	// vale a posição na tabela.
	byPosition := false
	numbers := make(map[int]bool, len(dataRows))
	for _, index := range dataRows {
		number := sourceRow(table, index)
		if number <= 0 || numbers[number] {
			byPosition = true
			break
		}
		numbers[number] = true
	}
	for _, index := range dataRows {
		number := sourceRow(table, index)
		if byPosition {
			number = index + 1
		}
		n, issues := normalize.Row(table.Rows[index], m, opts)
		if err := b.add(m.Table, number, tabularRaw(table, m.Table, index, number, headers, nil), n, issues); err != nil {
			return nil, err
		}
	}
	return b.rows, nil
}

func coreTable(target model.Target) string {
	if target == model.TargetBankStatement {
		return "financial_movements"
	}
	return "transactions"
}

const lookupChunk = 5000

// coreRecord é o que a validação precisa saber de um registro já promovido com a mesma identidade.
type coreRecord struct {
	id uuid.UUID
	// contentHash é o hash de conteúdo gravado no raw_record na promoção; nulo em registro
	// promovido antes de o hash existir ou cuja identidade não é um id externo.
	contentHash *string
	occurredAt  time.Time
	amount      string
	direction   string
	currency    string
}

// sameContent diz se a linha é o mesmo lançamento que o registro já promovido com o mesmo id
// externo. O hash de conteúdo igual resolve de imediato. Hash diferente ainda pode ser o mesmo
// lançamento reexportado com texto alterado (descrição, contraparte): por isso o conflito só é
// declarado quando data, valor, sentido ou moeda divergem.
func (r coreRecord) sameContent(row *stagingRow) bool {
	if r.contentHash != nil && *r.contentHash == row.identity.ContentHash {
		return true
	}
	var n model.Normalized
	if err := json.Unmarshal([]byte(row.normalized), &n); err != nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, n.OccurredAt)
	if err != nil {
		return false
	}
	amount, err := decimal.NewFromString(n.Amount)
	if err != nil {
		return false
	}
	existing, err := decimal.NewFromString(r.amount)
	if err != nil {
		return false
	}
	return at.Equal(r.occurredAt) && amount.Equal(existing) && n.Direction == r.direction && n.Currency == r.currency
}

// conflictIssue descreve o conflito de identificador para o operador.
func conflictIssue(target model.Target, tabular bool, sourceRecordID string) model.Issue {
	id := strings.TrimPrefix(sourceRecordID, "id:")
	message := fmt.Sprintf("O identificador %q já existe na base com outro conteúdo (data, valor, sentido ou moeda "+
		"diferentes) — provavelmente vem de outro sistema de origem que usa a mesma numeração. A linha não foi "+
		"tratada como duplicata e não será promovida.", id)
	switch {
	case tabular:
		message += " Para importar este arquivo, remova a coluna de identificador do mapeamento: a identidade de " +
			"cada linha passa a ser o próprio conteúdo."
	case target == model.TargetBankStatement:
		message += " Confira no banco se o extrato reutilizou o identificador do lançamento (FITID)."
	}
	return model.Issue{Field: model.FieldExternalID, Code: model.CodeExternalIDConflict, Severity: model.SeverityError, Message: message}
}

// existingInCore devolve, por source_record_id, o registro do núcleo que já tem aquela identidade.
func existingInCore(ctx context.Context, tx pgx.Tx, rec *record, system string, ids []string) (map[string]coreRecord, error) {
	found := map[string]coreRecord{}
	amount := "c.gross_amount"
	if rec.Target == model.TargetBankStatement {
		amount = "c.amount"
	}
	for start := 0; start < len(ids); start += lookupChunk {
		end := min(start+lookupChunk, len(ids))
		rows, err := tx.Query(ctx,
			`SELECT c.source_record_id, c.id, c.occurred_at, `+amount+`::text, c.direction, c.currency::text,
				CASE WHEN c.source_record_id LIKE 'id:%' THEN
					(SELECT r.payload->>'content_hash' FROM raw_records r WHERE r.id = c.raw_record_id) END
			 FROM `+coreTable(rec.Target)+` c
			 WHERE c.client_id = $1 AND c.source_system = $2 AND c.source_record_id = ANY($3)`,
			rec.ClientID, system, ids[start:end])
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key string
			var item coreRecord
			if err := rows.Scan(&key, &item.id, &item.occurredAt, &item.amount, &item.direction, &item.currency,
				&item.contentHash); err != nil {
				rows.Close()
				return nil, err
			}
			found[key] = item
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return found, nil
}

func (s *Service) normalizeOptions(ctx context.Context, scope db.Scope, rec *record) (normalize.Options, error) {
	opts := normalize.Options{Target: rec.Target}
	if s.settings != nil {
		tolerance, err := s.settings.Decimal(ctx, ops.KeyIngestionIdentityTol)
		if err != nil {
			return opts, fmt.Errorf("leitura da tolerância de identidade falhou: %w", err)
		}
		opts.IdentityTolerance = tolerance
	}
	if rec.FinancialAccountID != nil {
		err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT currency::text FROM financial_accounts WHERE id = $1`, *rec.FinancialAccountID).
				Scan(&opts.AccountCurrency)
		})
		if err != nil {
			return opts, fmt.Errorf("leitura da moeda da conta falhou: %w", err)
		}
	}
	return opts, nil
}

// stagingItem é uma linha de staging como viaja para o INSERT em lote.
type stagingItem struct {
	RowNumber      int             `json:"row_number"`
	TableIndex     int             `json:"table_index"`
	Raw            json.RawMessage `json:"raw_payload"`
	Normalized     json.RawMessage `json:"normalized"`
	Status         string          `json:"validation_status"`
	Issues         []model.Issue   `json:"validation_errors"`
	SourceRecordID *string         `json:"source_record_id"`
	IdempotencyKey *string         `json:"idempotency_key"`
	DupTx          *uuid.UUID      `json:"dup_tx"`
	DupMov         *uuid.UUID      `json:"dup_mov"`
	DupEntity      *uuid.UUID      `json:"dup_entity"`
	DupRow         *int            `json:"dup_row"`
}

const stagingChunk = 2000

// insertStaging grava as linhas em lotes de um comando cada. COPY seria o caminho natural para
// dezenas de milhares de linhas, mas o PostgreSQL recusa COPY FROM em tabela com RLS.
func insertStaging(ctx context.Context, tx pgx.Tx, rec *record, rows []stagingRow) error {
	isStatement := rec.Target == model.TargetBankStatement
	for start := 0; start < len(rows); start += stagingChunk {
		end := min(start+stagingChunk, len(rows))
		items := make([]stagingItem, 0, end-start)
		for i := start; i < end; i++ {
			row := &rows[i]
			item := stagingItem{
				RowNumber: row.rowNumber, TableIndex: row.tableIndex, Raw: json.RawMessage(row.raw),
				Normalized: json.RawMessage(row.normalized), Status: row.status(), Issues: row.issues, DupRow: row.dupRow,
			}
			if item.Issues == nil {
				item.Issues = []model.Issue{}
			}
			if row.identity != nil {
				item.SourceRecordID, item.IdempotencyKey = &row.identity.SourceRecordID, &row.identity.IdempotencyKey
			}
			switch {
			case entity.Known(rec.Target):
				item.DupEntity = row.dupID
			case isStatement:
				item.DupMov = row.dupID
			default:
				item.DupTx = row.dupID
			}
			items = append(items, item)
		}
		body, err := json.Marshal(items)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO staging_records (client_id, ingestion_id, attempt, row_number, table_index, raw_payload,
				normalized, validation_status, validation_errors, source_record_id, idempotency_key,
				duplicate_of_transaction_id, duplicate_of_movement_id, duplicate_of_entity_id,
				duplicate_of_row_number)
			 SELECT $2, $3, $4, x.row_number, x.table_index, x.raw_payload, x.normalized, x.validation_status,
				x.validation_errors, x.source_record_id, x.idempotency_key, x.dup_tx, x.dup_mov, x.dup_entity,
				x.dup_row
			 FROM jsonb_to_recordset($1::jsonb) AS x(row_number int, table_index int, raw_payload jsonb,
				normalized jsonb, validation_status text, validation_errors jsonb, source_record_id text,
				idempotency_key text, dup_tx uuid, dup_mov uuid, dup_entity uuid, dup_row int)`,
			string(body), rec.ClientID, rec.ID, rec.Attempt); err != nil {
			return err
		}
	}
	return nil
}

// HandleValidate executa ingestion.validate: refaz o staging da tentativa atual.
// É idempotente: só grava se a ingestão ainda estiver em validating para o mesmo pedido.
func (s *Service) HandleValidate(ctx context.Context, job jobs.Job) error {
	return s.settle(ctx, job, s.handleValidate(ctx, job))
}

func (s *Service) handleValidate(ctx context.Context, job jobs.Job) error {
	p, scope, err := decodeJob(job)
	if err != nil {
		return err
	}
	rec, err := s.repo.get(ctx, scope, p.IngestionID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	stale := func(r *record) bool {
		return r.Status != StatusValidating || r.Attempt != p.Attempt || r.meta.ValidationRun != p.Run
	}
	if stale(rec) {
		return nil
	}
	started := time.Now()
	file, err := s.loadParsed(ctx, scope, rec)
	if err == nil && file == nil {
		err = parsed.ErrCorrupted
	}
	if err != nil {
		return s.readFailure(ctx, scope, job, p, StatusValidating, err)
	}
	if isTabular(string(file.Format)) {
		if rec.mapping == nil {
			_, err := s.finish(ctx, scope, p, StatusValidating, StatusRejected, "A importação não tem mapeamento de colunas salvo.")
			return err
		}
		if _, issues := prepareMapping(*rec.mapping, file, rec.Target); len(issues) > 0 {
			_, err := s.finish(ctx, scope, p, StatusValidating, StatusRejected,
				"O mapeamento de colunas não corresponde ao arquivo: "+issues[0].Message)
			return err
		}
	}
	descriptor := descriptorFor(rec.Target)
	var rows []stagingRow
	if descriptor != nil {
		entityOpts, err := s.entityOptions(ctx, scope, rec)
		if err != nil {
			return err
		}
		rows, err = buildEntityStaging(rec, descriptor, file, entityOpts)
		if err != nil {
			return jobs.Permanent(err)
		}
	} else {
		opts, err := s.normalizeOptions(ctx, scope, rec)
		if err != nil {
			return err
		}
		rows, err = buildStaging(rec, file, opts)
		if err != nil {
			return jobs.Permanent(err)
		}
	}
	tabular := isTabular(string(file.Format))
	file = nil
	system := sourceSystem(rec)

	err = s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getRecord(ctx, tx, p.IngestionID, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if stale(current) {
			return nil
		}

		var valid, warning, failed, duplicate, conflicting int
		if descriptor != nil {
			if err := resolveEntityRows(ctx, tx, descriptor, current.ClientID, rows); err != nil {
				return err
			}
		} else {
			// Segundo nível de duplicidade: o que já está promovido no núcleo com a mesma identidade.
			ids := make([]string, 0, len(rows))
			for i := range rows {
				if rows[i].identity != nil && !rows[i].duplicate {
					ids = append(ids, rows[i].identity.SourceRecordID)
				}
			}
			existing, err := existingInCore(ctx, tx, current, system, ids)
			if err != nil {
				return err
			}
			for i := range rows {
				row := &rows[i]
				if row.identity == nil || row.duplicate {
					continue
				}
				found, ok := existing[row.identity.SourceRecordID]
				if !ok {
					continue
				}
				id := found.id
				row.dupID = &id
				if strings.HasPrefix(row.identity.SourceRecordID, "id:") && !found.sameContent(row) {
					// Mesmo id externo, outro lançamento: nem duplicata silenciosa, nem promoção.
					row.failed = true
					conflicting++
					row.issues = append(row.issues, conflictIssue(current.Target, tabular, row.identity.SourceRecordID))
				} else {
					row.duplicate = true
					row.issues = append(row.issues, model.Issue{
						Code: model.CodeDuplicateInLedger, Severity: model.SeverityError,
						Message: "Este lançamento já foi importado antes para o mesmo destino e não será promovido de novo.",
					})
				}
			}
		}
		for i := range rows {
			switch rows[i].status() {
			case RowValid:
				valid++
			case RowWarning:
				warning++
			case RowInvalid:
				failed++
			case RowDuplicate:
				duplicate++
			}
		}

		if err := deleteUnpromotedStaging(ctx, tx, current.ID); err != nil {
			return err
		}
		if err := insertStaging(ctx, tx, current, rows); err != nil {
			return fmt.Errorf("gravação do staging falhou: %w", err)
		}

		status, reason := StatusStaged, ""
		if valid+warning == 0 {
			status = StatusRejected
			if descriptor != nil {
				reason = entityRejectionReason(descriptor, len(rows), failed, duplicate)
			}
			switch {
			case descriptor != nil:
			case len(rows) == 0:
				reason = "O arquivo não tem nenhuma linha de dados."
			case failed == 0:
				reason = fmt.Sprintf("Nenhuma linha nova: as %d linhas do arquivo já constam na base ou se repetem no arquivo.", duplicate)
			case conflicting > 0:
				reason = fmt.Sprintf("Nenhuma linha válida: %d linha(s) trazem um identificador que já existe na base com outro "+
					"conteúdo (provavelmente outro sistema de origem com a mesma numeração), %d com outros erros e %d duplicada(s). "+
					"Veja o motivo em cada linha.", conflicting, failed-conflicting, duplicate)
			default:
				reason = fmt.Sprintf("Nenhuma linha válida: %d com erro e %d duplicada(s). Revise o mapeamento ou o arquivo.", failed, duplicate)
			}
		}
		var failure *string
		if reason != "" {
			failure = &reason
		}
		if _, err := tx.Exec(ctx,
			`UPDATE ingestions SET status = $2, failure_reason = $3, row_count = $4, valid_count = $5,
				warning_count = $6, error_count = $7, duplicate_count = $8
			 WHERE id = $1`, current.ID, status, failure, len(rows), valid, warning, failed, duplicate); err != nil {
			return err
		}
		after := map[string]any{
			"status": status, "attempt": current.Attempt, "row_count": len(rows), "valid_count": valid,
			"warning_count": warning, "error_count": failed, "duplicate_count": duplicate,
		}
		if status == StatusRejected {
			after["failure_reason"] = reason
			return s.record(ctx, tx, current, "ingestion.rejected", StatusValidating, after, "warning",
				"Importação rejeitada: "+current.FileName, reason)
		}
		return s.record(ctx, tx, current, "ingestion.staged", StatusValidating, after, "info",
			"Validação concluída: "+current.FileName,
			fmt.Sprintf("%d linha(s) pronta(s) para promoção, %d com aviso, %d com erro e %d duplicada(s).", valid, warning, failed, duplicate))
	})
	if err != nil {
		return err
	}
	s.logger.Info("validação de ingestão concluída", slog.String("ingestao", p.IngestionID.String()),
		slog.Int("linhas", len(rows)), slog.Duration("duracao", time.Since(started)))
	return nil
}
