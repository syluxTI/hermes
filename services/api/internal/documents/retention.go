package documents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/storage"
)

// RetentionPolicy são os prazos de guarda vindos da configuração (HERMES_RETENTION_*), cuja base
// legal está em legal_references (migração 0008):
//
//   - fiscal: FiscalYears anos contados do primeiro dia do exercício seguinte ao da operação
//     (CTN, art. 173, I). A operação é a data de competência do documento ou, na falta, a de emissão.
//   - contratual: ContractYears anos contados do fim da vigência do contrato (Código Civil, art. 205).
//
// Prazo que não pode ser calculado (sem data de competência, sem contrato ou com contrato em vigor)
// é desconhecido, e desconhecido não é vencido: o documento não é expurgado.
type RetentionPolicy struct {
	FiscalYears   int
	ContractYears int
	// PurgeEnabled liga o expurgo real (HERMES_RETENTION_PURGE_ENABLED). Desligado, PurgeExpired não faz nada.
	PurgeEnabled bool
}

func (p RetentionPolicy) withDefaults() RetentionPolicy {
	if p.FiscalYears <= 0 {
		p.FiscalYears = 5
	}
	if p.ContractYears <= 0 {
		p.ContractYears = 10
	}
	return p
}

type retentionInput struct {
	basis         string
	anchor        *time.Time // competência ou emissão (fiscal)
	contractCount int
	contractOpen  bool       // há contrato vinculado ainda em vigor ou sem fim definido
	contractEnd   *time.Time // maior fim de vigência entre os contratos vinculados
	activeLink    bool
	purged        bool
}

// until devolve o último dia de guarda obrigatória, ou nil quando o prazo não é calculável.
func (p RetentionPolicy) until(in retentionInput) *time.Time {
	switch in.basis {
	case retentionFiscal:
		if in.anchor == nil {
			return nil
		}
		start := time.Date(in.anchor.Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(p.FiscalYears, 0, -1)
		return &end
	case retentionContractual:
		if in.contractCount == 0 || in.contractOpen || in.contractEnd == nil {
			return nil
		}
		end := in.contractEnd.AddDate(p.ContractYears, 0, 0)
		return &end
	}
	return nil
}

func (p RetentionPolicy) evaluate(in retentionInput, today time.Time) Retention {
	out := Retention{Basis: in.basis, ActiveLink: in.activeLink}
	until := p.until(in)
	out.Until = formatDate(until)
	out.Expired = until != nil && today.After(*until)
	switch in.basis {
	case retentionFiscal:
		out.LegalBasis = "CTN-173"
		if in.anchor == nil {
			out.Explanation = "Prazo não calculável: informe a data de competência ou de emissão. " +
				"Sem prazo calculado o documento não é expurgado."
		} else {
			out.Explanation = fmt.Sprintf("Guarda fiscal de %d anos contados do primeiro dia do exercício seguinte "+
				"a %s (CTN, art. 173, I).", p.FiscalYears, in.anchor.Format("02/01/2006"))
		}
	case retentionContractual:
		out.LegalBasis = "CC-205"
		switch {
		case in.contractCount == 0:
			out.Explanation = "Prazo não calculável: o documento ainda não está vinculado a um contrato. " +
				"A guarda contratual conta do fim da vigência; sem prazo calculado o documento não é expurgado."
		case in.contractOpen || in.contractEnd == nil:
			out.Explanation = "Contrato em vigor ou sem data de término: a guarda contratual só começa a contar " +
				"no fim da vigência."
		default:
			out.Explanation = fmt.Sprintf("Guarda contratual de %d anos contados do fim da vigência do contrato, "+
				"em %s (Código Civil, art. 205).", p.ContractYears, in.contractEnd.Format("02/01/2006"))
		}
	}
	if in.purged {
		out.Explanation += " O conteúdo já foi expurgado; restam os metadados e a trilha."
	} else if out.Expired && in.activeLink {
		out.Explanation += " O prazo venceu, mas o documento sustenta contrato, cláusula ou perfil tributário em vigor e por isso não é expurgado."
	}
	return out
}

// expiredSQL é o pré-filtro SQL de "prazo vencido" sobre documents d, equivalente a until().
// A decisão final de expurgo reavalia cada candidato em Go, com a mesma função.
func (p RetentionPolicy) expiredSQL(arg func(any) string) string {
	fiscal := arg(p.FiscalYears)
	contract := arg(p.ContractYears)
	return `(
		(d.retention_basis = 'fiscal' AND coalesce(d.reference_date, d.issued_at) IS NOT NULL
		 AND (make_date(extract(year FROM coalesce(d.reference_date, d.issued_at))::int + 1, 1, 1)
		      + make_interval(years => ` + fiscal + `::int) - interval '1 day')::date < ` + today + `)
		OR (d.retention_basis = 'contractual'
		    AND (SELECT count(*) > 0
		            AND NOT coalesce(bool_or(r.status IN ('active', 'suspended') OR coalesce(r.terminated_at, r.effective_to) IS NULL), false)
		            AND (max(coalesce(r.terminated_at, r.effective_to)) + make_interval(years => ` + contract + `::int))::date < ` + today + `
		           FROM ` + contractRefs + ` r))
	)`
}

const purgeBatch = 200

// PurgeExpired faz o expurgo de retenção: para cada documento com prazo VENCIDO e SEM vínculo ativo,
// apaga o original do armazenamento e o texto extraído, mantendo metadados, checksums, extrações e a
// trilha. Nada é expurgado com prazo desconhecido. Devolve quantos documentos foram expurgados.
// Tem a assinatura de housekeeping.Routine.Run.
func (s *Service) PurgeExpired(ctx context.Context) (int, error) {
	return s.purgeExpired(ctx, nil)
}

// purgeExpired é o expurgo restrito aos clientes informados (nil = instância inteira). A restrição
// existe para os testes, que rodam em banco compartilhado e só podem tocar nas próprias fixtures.
func (s *Service) purgeExpired(ctx context.Context, onlyClients []uuid.UUID) (int, error) {
	if !s.repo.policy.PurgeEnabled {
		return 0, nil
	}
	var candidates []uuid.UUID
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		var args []any
		arg := func(value any) string {
			args = append(args, value)
			return fmt.Sprintf("$%d", len(args))
		}
		query := `SELECT d.id FROM documents d WHERE d.purged_at IS NULL AND ` + s.repo.policy.expiredSQL(arg) +
			` AND NOT ` + activeLink
		if onlyClients != nil {
			query += ` AND d.client_id = ANY(` + arg(onlyClients) + `)`
		}
		query += ` ORDER BY d.created_at LIMIT ` + arg(purgeBatch)
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		candidates, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("consulta de documentos com retenção vencida falhou: %w", err)
	}
	purged := 0
	var firstErr error
	for _, id := range candidates {
		done, err := s.purgeOne(ctx, id)
		if err != nil {
			s.logger.Error("expurgo de documento falhou", slog.String("documento", id.String()), slog.String("erro", err.Error()))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if done {
			purged++
		}
	}
	return purged, firstErr
}

// purgeOne expurga um documento, reavaliando prazo e vínculo sob a trava da linha. O arquivo é
// removido dentro da transação, depois das escritas: se a remoção falhar, nada é marcado como expurgado.
func (s *Service) purgeOne(ctx context.Context, id uuid.UUID) (bool, error) {
	done := false
	err := s.repo.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		if _, _, purged, err := lockDocument(ctx, tx, id); err != nil || purged {
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		}
		doc, err := s.repo.getDocument(ctx, tx, id)
		if err != nil {
			return err
		}
		if !doc.Retention.Expired || doc.Retention.ActiveLink || doc.Retention.Until == nil {
			return nil
		}
		versions, err := listVersions(ctx, tx, id)
		if err != nil {
			return err
		}
		reason := fmt.Sprintf("Prazo de retenção %s vencido em %s (%s).",
			map[string]string{retentionFiscal: "fiscal", retentionContractual: "contratual"}[doc.Retention.Basis],
			*doc.Retention.Until, doc.Retention.LegalBasis)
		checksums := make([]map[string]any, 0, len(versions))
		for _, v := range versions {
			checksums = append(checksums, map[string]any{"version": v.Version, "checksum_sha256": v.ChecksumSHA256,
				"file_name": v.FileName, "file_size": v.FileSize})
			if _, err := tx.Exec(ctx,
				`UPDATE document_versions SET content_purged_at = now(), text_status = 'purged' WHERE id = $1`, v.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`UPDATE document_pages SET text = NULL WHERE document_version_id = $1`, v.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			`UPDATE documents SET purged_at = now(), purge_reason = $2 WHERE id = $1`, id, reason); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, ops.Entry{
			ClientID: &doc.ClientID, ActorType: "system", Action: "documents.purged", EntityType: "document",
			EntityID: id.String(),
			Before:   map[string]any{"retention": doc.Retention, "versions": checksums},
			After:    map[string]any{"purge_reason": reason},
		}); err != nil {
			return err
		}
		for _, v := range versions {
			if v.ContentPurgedAt != nil {
				continue
			}
			if err := releaseObjectTx(ctx, tx, s.storage, v.storageKey); err != nil {
				return err
			}
		}
		done = true
		return nil
	})
	return done, err
}

// objectInUse diz se algum registro ainda aponta para o objeto do armazenamento. O armazenamento é
// endereçado por conteúdo e compartilhado: uma versão de documento, o original de uma ingestão e um
// relatório com os mesmos bytes dividem a chave. Chame com a trava da chave e escopo irrestrito.
func objectInUse(ctx context.Context, tx pgx.Tx, key string) (bool, error) {
	var inUse bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM document_versions WHERE storage_key = $1 AND content_purged_at IS NULL)
		    OR EXISTS (SELECT 1 FROM ingestions WHERE storage_key = $1 AND status <> 'discarded')
		    OR EXISTS (SELECT 1 FROM reports WHERE storage_key = $1)`, key).Scan(&inUse)
	return inUse, err
}

// releaseObjectTx remove o objeto se mais nada aponta para ele, sob a trava da chave.
func releaseObjectTx(ctx context.Context, tx pgx.Tx, store Storage, key string) error {
	if _, err := tx.Exec(ctx, keyLock, key); err != nil {
		return err
	}
	inUse, err := objectInUse(ctx, tx, key)
	if err != nil || inUse {
		return err
	}
	if err := store.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("remoção do original do armazenamento falhou: %w", err)
	}
	return nil
}
