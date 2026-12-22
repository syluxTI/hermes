package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"golang.org/x/text/encoding/charmap"

	"github.com/sylux/hermes/services/api/internal/documents/extract"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsers"
	"github.com/sylux/hermes/services/api/internal/ingestion/pdfocr"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/jobs"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

const (
	maxTextBytes = 16 << 20
	maxPages     = 2000
	// tableSeparator separa as células quando uma planilha é convertida em texto.
	tableSeparator = " | "
)

// JobRegistrar é o que a biblioteca usa de jobs.Runner.
type JobRegistrar interface {
	Handle(taskType string, h jobs.Handler)
}

// RegisterJobs registra o handler documents.extract_text. O runner precisa atender a fila QueueName.
func (s *Service) RegisterJobs(runner JobRegistrar) {
	runner.Handle(TaskExtract, s.HandleExtract)
}

type pageText struct {
	number     int
	text       string
	fromOCR    bool
	confidence *float64 // confiança do OCR na página; nil quando desconhecida ou quando não houve OCR
}

type textResult struct {
	format        string
	pages         []pageText
	ocrApplied    bool
	ocrEngine     string
	ocrConfidence *float64
	warnings      []string
}

// readFailure é uma leitura que não produziu texto: status é o estado final da versão.
type readFailure struct {
	status    string
	reason    string
	permanent bool
	err       error
}

func cleanText(text string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// decodeText devolve o conteúdo como texto quando ele é texto: UTF-8 válido, ou Windows-1252 sem
// bytes de controle. Conteúdo binário devolve false.
func decodeText(data []byte) (text string, warning string, ok bool) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if bytes.IndexByte(data, 0) >= 0 {
		return "", "", false
	}
	control := 0
	for _, b := range data {
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' && b != '\f' {
			control++
		}
	}
	if control*200 > len(data) {
		return "", "", false
	}
	if utf8.Valid(data) {
		return string(data), "", true
	}
	decoded, err := charmap.Windows1252.NewDecoder().Bytes(data)
	if err != nil {
		return "", "", false
	}
	return string(decoded), "O arquivo não está em UTF-8; o texto foi lido como Windows-1252.", true
}

func parseIntList(value string) []int {
	var out []int
	for _, part := range strings.Split(value, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// read lê o texto por página do original, reutilizando os leitores da ingestão (PDF com OCR,
// planilhas) e lendo texto puro diretamente. O que não tem leitor é declarado como não suportado.
func (s *Service) read(ctx context.Context, name string, data []byte) (*textResult, *readFailure) {
	format := parsers.Detect(name, data)
	ext := strings.ToLower(path.Ext(name))
	tabular := format == parsed.FormatXLSX || format == parsed.FormatXLS ||
		(format == parsed.FormatCSV && (ext == ".csv" || ext == ".tsv" || ext == ".tab"))

	if format != parsed.FormatPDF && !tabular {
		text, warning, ok := decodeText(data)
		if !ok {
			return nil, &readFailure{status: TextUnsupported, permanent: true,
				reason: "Este formato não tem leitor de texto nesta versão (são lidos PDF, inclusive digitalizado, " +
					"planilhas XLSX/XLS/CSV e texto puro). O original está preservado e pode ser baixado; " +
					"as extrações podem ser registradas manualmente."}
		}
		out := &textResult{format: "text"}
		if warning != "" {
			out.warnings = append(out.warnings, warning)
		}
		for i, part := range strings.Split(cleanText(text), "\f") {
			out.pages = append(out.pages, pageText{number: i + 1, text: strings.TrimRight(part, " \t\n")})
		}
		return s.bounded(out)
	}

	file, err := s.parser.Parse(ctx, parsed.Input{Name: name, Data: data})
	if err != nil {
		return nil, classifyReadError(ctx, err)
	}
	out := &textResult{format: string(file.Format), warnings: append([]string{}, file.Warnings...)}
	if tabular {
		for i, table := range file.Tables {
			lines := make([]string, 0, len(table.Rows)+1)
			if table.Name != "" {
				lines = append(lines, table.Name)
			}
			for _, row := range table.Rows {
				lines = append(lines, strings.Join(row, tableSeparator))
			}
			out.pages = append(out.pages, pageText{number: i + 1, text: cleanText(strings.Join(lines, "\n"))})
		}
		out.warnings = append(out.warnings,
			"Planilha convertida em texto: cada planilha virou uma página e as células de uma linha estão separadas por \" | \".")
		return s.bounded(out)
	}

	ocrPages := map[int]*float64{}
	if file.OCR != nil {
		out.ocrApplied = true
		out.ocrEngine = file.OCR.Engine
		recognized := parseIntList(file.Meta["pdf.ocr_pages"])
		for i, n := range recognized {
			var confidence *float64
			if i < len(file.OCR.PageConfidence) {
				c := clamp01(file.OCR.PageConfidence[i])
				confidence = &c
			}
			ocrPages[n] = confidence
		}
		// Camada de OCR embutida por terceiros: houve OCR, mas a confiança é desconhecida.
		for _, n := range parseIntList(file.Meta["pdf.embedded_ocr_pages"]) {
			if _, ok := ocrPages[n]; !ok {
				ocrPages[n] = nil
			}
		}
		if len(recognized) > 0 {
			c := clamp01(file.OCR.Confidence)
			out.ocrConfidence = &c
		}
	}
	for _, page := range file.Pages {
		p := pageText{number: page.Number, text: cleanText(page.Text)}
		if confidence, ok := ocrPages[page.Number]; ok {
			p.fromOCR, p.confidence = true, confidence
		}
		out.pages = append(out.pages, p)
	}
	return s.bounded(out)
}

func clamp01(value float64) float64 {
	if math.IsNaN(value) || value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func (s *Service) bounded(out *textResult) (*textResult, *readFailure) {
	total := 0
	for _, p := range out.pages {
		total += len(p.text)
	}
	if len(out.pages) > maxPages || total > maxTextBytes {
		return nil, &readFailure{status: TextFailed, permanent: true,
			reason: "O documento excede os limites de leitura de texto e não foi lido."}
	}
	if len(out.pages) == 0 {
		return nil, &readFailure{status: TextFailed, permanent: true, reason: "O documento não tem texto legível."}
	}
	return out, nil
}

func classifyReadError(ctx context.Context, err error) *readFailure {
	fail := func(reason string, permanent bool) *readFailure {
		return &readFailure{status: TextFailed, reason: reason, permanent: permanent, err: err}
	}
	switch {
	case ctx.Err() != nil:
		return fail("A leitura foi interrompida.", false)
	case errors.Is(err, parsed.ErrEncrypted):
		return fail("O arquivo está protegido por senha. Envie uma versão sem senha.", true)
	case errors.Is(err, parsed.ErrOCRUnavailable):
		return fail("O documento é digitalizado e o motor de OCR não está disponível neste ambiente. Nenhum texto foi lido; "+
			"reprocesse quando o OCR estiver disponível.", true)
	case errors.Is(err, pdfocr.ErrOCRLimit), errors.Is(err, pdfocr.ErrLimit), errors.Is(err, parsers.ErrLimitExceeded):
		return fail("O documento excede os limites de leitura e não foi lido.", true)
	case errors.Is(err, parsed.ErrUnsupportedFormat):
		return &readFailure{status: TextUnsupported, permanent: true, err: err,
			reason: "Este formato não tem leitor de texto nesta versão. O original está preservado e pode ser baixado."}
	case errors.Is(err, parsed.ErrEmpty):
		return fail("O documento não tem texto legível.", true)
	case errors.Is(err, parsed.ErrCorrupted):
		return fail("O arquivo está corrompido ou ilegível e o texto não pôde ser lido. O original segue preservado.", true)
	}
	return fail("A leitura do texto falhou por um erro interno.", false)
}

func confidenceText(value *float64) *string {
	if value == nil {
		return nil
	}
	text := decimal.NewFromFloat(*value).Round(4).StringFixed(4)
	return &text
}

// insertFindings aplica o extrator ao texto de uma página e grava as sugestões que ainda não existem.
// Devolve quantas foram criadas. Em página de OCR a confiança da regra é ponderada pela confiança do
// reconhecimento; OCR de confiança desconhecida rende confiança zero.
func insertFindings(ctx context.Context, tx pgx.Tx, clientID, documentID, versionID uuid.UUID, pageNumber int,
	text string, fromOCR bool, ocrConfidence *string) (int, error) {
	factor := decimal.NewFromInt(1)
	if fromOCR {
		factor = decimal.Zero
		if ocrConfidence != nil {
			if parsedValue, err := decimal.NewFromString(*ocrConfidence); err == nil {
				factor = parsedValue
			}
		}
	}
	created := 0
	for _, f := range extract.Page(text) {
		var currency *string
		if f.Amount != nil {
			currency = &f.Currency
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO document_extractions (client_id, document_id, document_version_id, page_number, char_start,
			        char_end, excerpt, matched_text, kind, value_amount, value_currency, value_rate, value_quantity,
			        value_date, unit, extraction_method, extractor_version, confidence, from_ocr)
			 SELECT $1, $2, $3, $4::int, $5::int, $6::int, $7, $8, $9, $10::numeric, $11, $12::numeric, $13::int,
			        $14::date, $15, 'parser', $16, $17::numeric, $18
			 WHERE NOT EXISTS (SELECT 1 FROM document_extractions x
			                    WHERE x.document_version_id = $3 AND x.extraction_method = 'parser' AND x.kind = $9
			                      AND x.page_number = $4 AND x.char_start = $5 AND x.char_end = $6)
			 ON CONFLICT DO NOTHING`,
			clientID, documentID, versionID, pageNumber, f.Start, f.End, f.Excerpt, f.Matched, f.Kind,
			decimalText(f.Amount), currency, decimalText(f.Rate), f.Quantity, f.Date, f.Unit, extract.Version,
			f.Confidence.Mul(factor).Round(4).String(), fromOCR)
		if err != nil {
			return created, fmt.Errorf("gravação de extração sugerida falhou: %w", err)
		}
		created += int(tag.RowsAffected())
	}
	return created, nil
}

// HandleExtract executa documents.extract_text: confere o original contra o checksum, lê o texto por
// página e grava as sugestões de extração. É idempotente: reexecutado depois de concluído, não faz nada.
func (s *Service) HandleExtract(ctx context.Context, job jobs.Job) error {
	var p extractPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.VersionID == uuid.Nil {
		return jobs.Permanent(errors.New("payload da tarefa de documento ilegível"))
	}
	if job.ClientID == nil {
		return jobs.Permanent(errors.New("tarefa de documento sem cliente"))
	}
	// O worker enxerga apenas o cliente da tarefa: um identificador trocado no payload não alcança outra carteira.
	scope := db.Scope{ClientIDs: []uuid.UUID{*job.ClientID}}

	var v *Version
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		current, err := getVersionByID(ctx, tx, p.VersionID, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.textAttempt != p.Attempt || (current.TextStatus != TextPending && current.TextStatus != TextProcessing) {
			return nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE document_versions SET text_status = 'processing' WHERE id = $1`, current.ID); err != nil {
			return err
		}
		v = current
		return nil
	})
	if err != nil || v == nil {
		return err
	}

	result, failure := s.load(ctx, v)
	if failure != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !failure.permanent && job.Attempt < job.MaxAttempts {
			return failure.err
		}
		if !failure.permanent {
			failure.reason = "A leitura do texto falhou repetidas vezes por erro interno. Reprocesse o documento ou acione o suporte."
		}
		if err := s.finishFailure(ctx, scope, v, p, failure); err != nil {
			return err
		}
		if failure.status == TextUnsupported {
			return nil
		}
		if failure.err == nil {
			failure.err = errors.New(failure.reason)
		}
		return jobs.Permanent(failure.err)
	}
	return s.finishSuccess(ctx, scope, v, p, result)
}

// load abre o original, confere o checksum e lê o texto.
func (s *Service) load(ctx context.Context, v *Version) (*textResult, *readFailure) {
	if err := s.storage.Verify(ctx, v.storageKey); err != nil {
		switch {
		case errors.Is(err, storage.ErrNotFound):
			return nil, &readFailure{status: TextFailed, permanent: true, err: err,
				reason: "O original não foi encontrado no armazenamento."}
		case errors.Is(err, storage.ErrCorrupted), errors.Is(err, storage.ErrInvalidKey):
			return nil, &readFailure{status: TextFailed, permanent: true, err: err,
				reason: "O arquivo armazenado não confere com o checksum registrado; a leitura foi recusada."}
		}
		return nil, &readFailure{status: TextFailed, err: err, reason: "A leitura do original falhou."}
	}
	content, err := s.storage.Open(ctx, v.storageKey)
	if err != nil {
		return nil, &readFailure{status: TextFailed, err: err, reason: "A leitura do original falhou."}
	}
	defer content.Close()
	data, err := io.ReadAll(content)
	if err != nil {
		return nil, &readFailure{status: TextFailed, err: err, reason: "A leitura do original falhou."}
	}
	return s.read(ctx, v.FileName, data)
}

// stillOwned trava a versão e diz se esta tarefa ainda é a dona do processamento.
func stillOwned(ctx context.Context, tx pgx.Tx, p extractPayload) (bool, error) {
	current, err := getVersionByID(ctx, tx, p.VersionID, true)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return current.textAttempt == p.Attempt && current.TextStatus == TextProcessing, nil
}

func (s *Service) finishFailure(ctx context.Context, scope db.Scope, v *Version, p extractPayload, f *readFailure) error {
	return s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if owned, err := stillOwned(ctx, tx, p); err != nil || !owned {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE document_versions SET text_status = $2, text_failure = $3, processed_at = now() WHERE id = $1`,
			v.ID, f.status, f.reason); err != nil {
			return err
		}
		action, title := "documents.text_failed", "Texto do documento não foi lido: "+v.FileName
		if f.status == TextUnsupported {
			action, title = "documents.text_unsupported", "Documento guardado sem leitura de texto: "+v.FileName
		}
		return s.record(ctx, tx, v, action, map[string]any{"version": v.Version, "text_status": f.status,
			"text_failure": f.reason}, "warning", title, f.reason)
	})
}

func (s *Service) finishSuccess(ctx context.Context, scope db.Scope, v *Version, p extractPayload, r *textResult) error {
	return s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		if owned, err := stillOwned(ctx, tx, p); err != nil || !owned {
			return err
		}
		suggestions := 0
		for _, page := range r.pages {
			confidence := confidenceText(page.confidence)
			if _, err := tx.Exec(ctx,
				`INSERT INTO document_pages (client_id, document_version_id, page_number, text, from_ocr, ocr_confidence)
				 VALUES ($1, $2, $3, $4, $5, $6::numeric)
				 ON CONFLICT (document_version_id, page_number) DO NOTHING`,
				v.clientID, v.ID, page.number, page.text, page.fromOCR, confidence); err != nil {
				return fmt.Errorf("gravação do texto da página %d falhou: %w", page.number, err)
			}
			n, err := insertFindings(ctx, tx, v.clientID, v.DocumentID, v.ID, page.number, page.text, page.fromOCR, confidence)
			if err != nil {
				return err
			}
			suggestions += n
		}
		warnings, err := json.Marshal(append([]string{}, r.warnings...))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE document_versions SET text_status = 'ready', text_failure = NULL, detected_format = $2,
			        page_count = $3, ocr_applied = $4, ocr_engine = $5, ocr_confidence = $6::numeric,
			        extractor_version = $7, processed_at = now(), reader_warnings = $8::jsonb
			 WHERE id = $1`,
			v.ID, r.format, len(r.pages), r.ocrApplied, nullable(r.ocrEngine), confidenceText(r.ocrConfidence),
			extract.Version, string(warnings)); err != nil {
			return err
		}
		title := "Documento lido: " + v.FileName
		body := fmt.Sprintf("%d página(s) lida(s) e %d sugestão(ões) de extração aguardando validação humana.", len(r.pages), suggestions)
		severity := "info"
		if r.ocrApplied {
			severity = "warning"
			body += " O texto veio de OCR: todo valor precisa de conferência contra o original antes de ser confirmado."
		}
		return s.record(ctx, tx, v, "documents.text_extracted", map[string]any{"version": v.Version,
			"text_status": TextReady, "page_count": len(r.pages), "suggestions": suggestions,
			"ocr_applied": r.ocrApplied, "ocr_confidence": confidenceText(r.ocrConfidence),
			"extractor_version": extract.Version}, severity, title, body)
	})
}

// record grava a trilha da etapa do worker e avisa quem enviou a versão.
func (s *Service) record(ctx context.Context, tx pgx.Tx, v *Version, action string, after map[string]any,
	severity, title, body string) error {
	if err := ops.LogTx(ctx, tx, ops.Entry{
		ClientID: &v.clientID, ActorType: "worker", Action: action, EntityType: "document",
		EntityID: v.DocumentID.String(), After: after,
	}); err != nil {
		return err
	}
	if v.UploadedBy == nil {
		return nil
	}
	return ops.NotifyTx(ctx, tx, ops.Notification{
		ClientID: &v.clientID, UserID: &v.UploadedBy.ID, Kind: action, Severity: severity, Title: title, Body: body,
		Link: "/documentos/" + v.DocumentID.String(), EntityType: "document", EntityID: v.DocumentID.String(),
	})
}

const reasonTaskGone = "A tarefa de leitura do texto não está mais na fila. Reprocesse o documento."

// ReconcileStuck encerra como falha as versões paradas em pending ou processing sem tarefa viva na
// fila (a tarefa morreu, foi cancelada ou esgotou as tentativas). Tem a assinatura de
// housekeeping.Routine.Run.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil)
}

// reconcileStuck é a reconciliação restrita aos clientes informados (nil = instância inteira); a
// restrição existe para os testes, que só podem tocar nas próprias fixtures.
func (s *Service) reconcileStuck(ctx context.Context, onlyClients []uuid.UUID) (int, error) {
	changed := 0
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT v.id, v.client_id, v.document_id, v.version, v.text_status FROM document_versions v
			WHERE v.text_status IN ('pending', 'processing') AND v.updated_at < now() - interval '2 minutes'
			  AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.queue = $1 AND t.status IN ('queued', 'running')
			                  AND t.payload->>'version_id' = v.id::text)
			  AND ($2::uuid[] IS NULL OR v.client_id = ANY($2))
			ORDER BY v.updated_at LIMIT 200 FOR UPDATE OF v SKIP LOCKED`, QueueName, onlyClients)
		if err != nil {
			return err
		}
		type stuck struct {
			id, clientID, documentID uuid.UUID
			version                  int
			status                   string
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stuck, error) {
			var item stuck
			err := row.Scan(&item.id, &item.clientID, &item.documentID, &item.version, &item.status)
			return item, err
		})
		if err != nil {
			return err
		}
		for _, item := range items {
			if _, err := tx.Exec(ctx,
				`UPDATE document_versions SET text_status = 'failed', text_failure = $2 WHERE id = $1`,
				item.id, reasonTaskGone); err != nil {
				return err
			}
			if err := ops.LogTx(ctx, tx, ops.Entry{ClientID: &item.clientID, ActorType: "system",
				Action: "documents.text_failed", EntityType: "document", EntityID: item.documentID.String(),
				Before: map[string]any{"version": item.version, "text_status": item.status},
				After:  map[string]any{"version": item.version, "text_status": TextFailed, "text_failure": reasonTaskGone},
			}); err != nil {
				return err
			}
			changed++
		}
		return nil
	})
	return changed, err
}
