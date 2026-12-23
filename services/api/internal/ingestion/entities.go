package ingestion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ingestion/entity"
	"github.com/sylux/hermes/services/api/internal/ingestion/model"
	"github.com/sylux/hermes/services/api/internal/ingestion/normalize"
	"github.com/sylux/hermes/services/api/internal/ingestion/parsed"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

func descriptorFor(target model.Target) *entity.Descriptor {
	descriptor, ok := entity.For(target)
	if !ok {
		return nil
	}
	return descriptor
}

func entityKind(stored *string, target model.Target) string {
	if stored != nil && *stored != "" {
		return *stored
	}
	if descriptor := descriptorFor(target); descriptor != nil {
		return descriptor.RecordType()
	}
	return "entity"
}

func entityIdentity(system, naturalKey, contentHash string) model.Identity {
	sum := sha256.Sum256([]byte(system + "\n" + naturalKey))
	return model.Identity{SourceSystem: system, SourceRecordID: naturalKey, ContentHash: contentHash,
		IdempotencyKey: hex.EncodeToString(sum[:])}
}

func (s *Service) entityOptions(ctx context.Context, scope db.Scope, rec *record) (entity.Options, error) {
	opts := entity.Options{ClientID: rec.ClientID, Sealer: s.sealer}
	err := s.repo.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tax_id FROM companies WHERE id = $1`, rec.CompanyID).Scan(&opts.CompanyTaxID)
	})
	if err != nil {
		return opts, fmt.Errorf("leitura do CNPJ da empresa da ingestão falhou: %w", err)
	}
	return opts, nil
}

func buildEntityStaging(rec *record, descriptor *entity.Descriptor, file *parsed.File,
	opts entity.Options) ([]stagingRow, error) {
	if rec.mapping == nil {
		return nil, errors.New("ingestão de cadastro sem mapeamento")
	}
	m := *rec.mapping
	if m.Table < 0 || m.Table >= len(file.Tables) {
		return nil, errors.New("ingestão de cadastro com tabela inexistente no mapeamento")
	}
	table := file.Tables[m.Table]
	var headers []string
	if m.HeaderRow >= 0 && m.HeaderRow < len(table.Rows) {
		headers = table.Rows[m.HeaderRow]
	}
	redactions := map[int]func(string) string{}
	for _, field := range descriptor.Sensitive() {
		if index, ok := m.Columns[field]; ok && index >= 0 {
			sensitive := field
			redactions[index] = func(cell string) string { return descriptor.Redact(sensitive, cell) }
		}
	}
	dataRows := normalize.DataRows(table, m)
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
	system := sourceSystem(rec)
	seen := map[string]int{}
	rows := make([]stagingRow, 0, len(dataRows))
	for _, index := range dataRows {
		number := sourceRow(table, index)
		if byPosition {
			number = index + 1
		}
		value, issues := descriptor.Normalize(table.Rows[index], m, opts)
		rawJSON, err := json.Marshal(tabularRaw(table, m.Table, index, number, headers, redactions))
		if err != nil {
			return nil, err
		}
		normalizedJSON, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		row := stagingRow{tableIndex: m.Table, rowNumber: number, raw: string(rawJSON),
			normalized: string(normalizedJSON), issues: issues}
		for _, issue := range issues {
			if issue.Severity == model.SeverityError {
				row.failed = true
			}
		}
		if !row.failed {
			key := descriptor.NaturalKey(value)
			identity := entityIdentity(system, key, entity.ContentHash(value))
			row.identity = &identity
			row.entity = &value
			if first, repeated := seen[key]; repeated {
				row.duplicate = true
				row.dupRow = &first
				row.issues = append(row.issues, model.Issue{
					Code: model.CodeDuplicateInFile, Severity: model.SeverityError,
					Message: fmt.Sprintf("Esta linha repete um cadastro que já aparece na linha %d deste arquivo. "+
						"Só a primeira ocorrência pode ser promovida.", first),
				})
			} else {
				seen[key] = number
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func resolveEntityRows(ctx context.Context, tx pgx.Tx, descriptor *entity.Descriptor, clientID uuid.UUID,
	rows []stagingRow) error {
	var pending []int
	var records []*entity.Record
	for i := range rows {
		if rows[i].entity == nil || rows[i].duplicate {
			continue
		}
		pending = append(pending, i)
		records = append(records, rows[i].entity)
	}
	if len(pending) == 0 {
		return nil
	}
	resolved, err := descriptor.Resolve(ctx, tx, entity.Lookup{ClientID: clientID}, records)
	if err != nil {
		return err
	}
	var keys []string
	for position, index := range pending {
		row := &rows[index]
		if position < len(resolved) && len(resolved[position]) > 0 {
			row.issues = append(row.issues, resolved[position]...)
			for _, issue := range resolved[position] {
				if issue.Severity == model.SeverityError {
					row.failed = true
				}
			}
		}
		if row.failed {
			continue
		}
		body, err := json.Marshal(*row.entity)
		if err != nil {
			return err
		}
		row.normalized = string(body)
		keys = append(keys, row.identity.SourceRecordID)
	}
	existing, err := descriptor.Existing(ctx, tx, entity.Lookup{ClientID: clientID, Keys: keys})
	if err != nil {
		return err
	}
	for _, index := range pending {
		row := &rows[index]
		if row.failed || row.identity == nil {
			continue
		}
		id, ok := existing[row.identity.SourceRecordID]
		if !ok {
			continue
		}
		found := id
		row.duplicate = true
		row.dupID = &found
		row.issues = append(row.issues, model.Issue{
			Code: model.CodeDuplicateInLedger, Severity: model.SeverityError,
			Message: "Este cadastro já existe na base e não será criado de novo.",
		})
	}
	return nil
}

func entityRejectionReason(descriptor *entity.Descriptor, total, failed, duplicate int) string {
	switch {
	case total == 0:
		return "O arquivo não tem nenhuma linha de dados."
	case failed == 0:
		return fmt.Sprintf("Nenhum cadastro novo: as %d linhas do arquivo já constam na base ou se repetem no arquivo.",
			duplicate)
	}
	return fmt.Sprintf("Nenhuma linha válida para %s: %d com erro e %d já cadastrada(s). Revise o mapeamento ou o arquivo.",
		strings.ToLower(descriptor.Label()), failed, duplicate)
}

func promoteEntities(ctx context.Context, tx pgx.Tx, descriptor *entity.Descriptor,
	in entity.Promotion, items []promoteItem) ([]uuid.UUID, error) {
	in.Items = make([]entity.Item, 0, len(items))
	for _, item := range items {
		var value entity.Record
		if err := json.Unmarshal(item.N, &value); err != nil {
			return nil, fmt.Errorf("linha %d em staging com cadastro normalizado ilegível: %w", item.RowNumber, err)
		}
		in.Items = append(in.Items, entity.Item{
			StagingID: item.StagingID, RawID: item.RawID, RecID: item.RecID, Payload: item.Payload,
			PayloadHash: item.PayloadHash, NaturalKey: item.SourceRecordID, TableIndex: item.TableIndex,
			RowNumber: item.RowNumber, Record: value,
		})
	}
	return descriptor.Promote(ctx, tx, in)
}

func markEntityRaceDuplicates(ctx context.Context, tx pgx.Tx, descriptor *entity.Descriptor, clientID uuid.UUID,
	lost []promoteItem) error {
	if len(lost) == 0 {
		return nil
	}
	keys := make([]string, 0, len(lost))
	for _, item := range lost {
		keys = append(keys, item.SourceRecordID)
	}
	existing, err := descriptor.Existing(ctx, tx, entity.Lookup{ClientID: clientID, Keys: keys})
	if err != nil {
		return err
	}
	duplicate, err := json.Marshal([]model.Issue{{
		Code: model.CodeDuplicateInLedger, Severity: model.SeverityError,
		Message: "Este cadastro passou a existir na base depois da validação e não foi criado de novo.",
	}})
	if err != nil {
		return err
	}
	blocked, err := json.Marshal([]model.Issue{{
		Code: model.CodeNotPromoted, Severity: model.SeverityError,
		Message: "Esta linha não foi promovida: o CNPJ já pertence a um cadastro fora da sua carteira, " +
			"ou a empresa de destino deixou de existir entre a validação e o commit.",
	}})
	if err != nil {
		return err
	}
	for _, item := range lost {
		found, ok := existing[item.SourceRecordID]
		issue := blocked
		var reference *uuid.UUID
		if ok {
			issue = duplicate
			reference = &found
		}
		if _, err := tx.Exec(ctx,
			`UPDATE staging_records SET validation_status = 'duplicate', duplicate_of_entity_id = $2,
				validation_errors = validation_errors || $3::jsonb
			 WHERE id = $1`, item.StagingID, reference, string(issue)); err != nil {
			return err
		}
	}
	return nil
}
