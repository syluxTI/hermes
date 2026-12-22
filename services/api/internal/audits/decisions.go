package audits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sylux/hermes/services/api/internal/audits/engine"
	"github.com/sylux/hermes/services/api/internal/contracts"
	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
	"github.com/sylux/hermes/services/api/internal/platform/httpx"
)

func staleUses(ctx context.Context, tx pgx.Tx, findingID uuid.UUID) ([]contracts.ClauseUsage, error) {
	return contracts.StaleUsesTx(ctx, tx, ClauseUseEntity, findingID.String())
}

// lockFinding serializa as decisões sobre os achados do cliente e devolve o achado em seu estado atual.
func lockFinding(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Finding, error) {
	visible, err := getFindingTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := clientLock(ctx, tx, visible.ClientID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM audit_findings WHERE id = $1 FOR UPDATE`, id); err != nil {
		return nil, err
	}
	return getFindingTx(ctx, tx, id)
}

func firstReason(l Lock) string {
	if len(l.Reasons) == 0 {
		return ""
	}
	return l.Reasons[0]
}

// syncAuditStatus mantém a auditoria em "validated" enquanto não há achado aguardando revisão, e a
// devolve a "in_review" quando volta a haver.
func syncAuditStatus(ctx context.Context, tx pgx.Tx, auditID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE audits a
		   SET status = CASE WHEN EXISTS (SELECT 1 FROM audit_findings f
		                                   WHERE f.audit_id = a.id AND f.active AND f.status IN ('pending_review', 'rejected'))
		                     THEN 'in_review' ELSE 'validated' END
		 WHERE a.id = $1 AND a.status IN ('in_review', 'validated')`, auditID)
	return err
}

// guardError traduz as recusas do banco (CHECK e gatilho) nas mesmas regras que o serviço aplica:
// é a segunda barreira, e nunca deve virar erro interno.
func guardError(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch pg.ConstraintName {
	case "audit_findings_irregular_evidence":
		return rule("irregular_requires_evidence", "classification",
			"Irregularidade confirmada exige ao menos uma evidência documental anexada (BR-044).")
	case "audit_findings_irregular_check":
		return rule("irregular_requires_review", "classification",
			"Irregularidade confirmada exige revisão humana registrada e aprovação por outra pessoa (BR-044).")
	case "audit_findings_undue_basis":
		return rule("no_documentary_basis", "classification",
			"Ausência de documento não fundamenta \"possivelmente indevida\" (BR-041).")
	case "audit_findings_above_contract_check":
		return rule("not_above_contract", "classification",
			"\"Acima da taxa contratada\" exige cláusula contratual validada e valor cobrado maior que o esperado.")
	case "audit_findings_segregation_check":
		return rule("segregation_of_duties", "", "Quem revisa não aprova: a aprovação cabe a outra pessoa.")
	}
	return err
}

// Classify registra a revisão humana de um achado: classificação e fundamentação (BR-048).
//
// Para irregular_confirmed, canApprove precisa ser verdadeiro (permissão audits.approve), o achado já
// precisa ter sido revisado por outra pessoa, e precisa haver evidência documental (BR-044).
func (s *Service) Classify(ctx context.Context, scope db.Scope, id uuid.UUID, req ClassifyRequest, canApprove bool, info RequestInfo) (*FindingDetail, error) {
	if scope.UserID == nil {
		return nil, errors.New("classificação sem usuário identificado")
	}
	target := strings.TrimSpace(req.Classification)
	rationale := strings.TrimSpace(req.Rationale)
	basis := strings.TrimSpace(req.Basis)
	if !oneOf(target, engine.Classifications) {
		return nil, rule("invalid_value", "classification", "Classificação desconhecida.")
	}
	if len([]rune(rationale)) < minRationaleSize {
		return nil, rule("rationale_required", "rationale",
			"Toda classificação exige fundamentação (ao menos 10 caracteres): quem, quando, de qual valor para qual e por quê ficam no histórico (BR-048).")
	}
	if basis != "" && !oneOf(basis, ClassificationBases) {
		return nil, rule("invalid_value", "basis", "Fundamento desconhecido.")
	}
	// BR-043: taxa acima da média de mercado não é indevida. Comparação com o mercado é contexto.
	if basis == "market_comparison" && target != engine.ClassRegular && target != engine.ClassNoBasis &&
		target != engine.ClassSpecialistReview && target != engine.ClassDivergence {
		return nil, rule("market_is_not_basis", "basis",
			"Comparação com a média de mercado é contexto e não fundamenta esta classificação (BR-043). Indique o documento, a cláusula ou a norma.")
	}

	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		f, err := lockFinding(ctx, tx, id)
		if err != nil {
			return err
		}
		locks := locksOf(f)
		confirm := target == engine.ClassIrregularConfirmed
		if confirm {
			if !canApprove {
				return rule("approval_permission_required", "classification",
					"Confirmar irregularidade exige a permissão de aprovação de auditoria, além da revisão feita por outra pessoa (BR-044).")
			}
			switch {
			case !f.Active || !openAudit(f.AuditStatus) || f.DisputeID != nil:
				return conflict("finding_locked", firstReason(locks.ConfirmIrregular))
			case f.Status != FindingReviewed || f.ReviewedBy == nil:
				return rule("irregular_requires_review", "classification",
					"Irregularidade confirmada exige revisão humana registrada: classifique o achado antes, por um revisor (BR-044).")
			case !oneOf(f.Classification, adverse):
				return rule("irregular_requires_review", "classification", firstReason(locks.ConfirmIrregular))
			case f.DocumentaryEvidences == 0:
				return rule("irregular_requires_evidence", "classification",
					"Irregularidade confirmada exige ao menos uma evidência documental anexada: documento, cláusula contratual ou norma (BR-044).")
			case f.ReviewedBy.ID == *scope.UserID:
				return rule("segregation_of_duties", "classification",
					"Você revisou este achado. Quem revisa não confirma a irregularidade: a confirmação cabe a outra pessoa.")
			}
		} else if !locks.Classify.Allowed {
			return conflict("finding_locked", firstReason(locks.Classify))
		}
		switch target {
		case engine.ClassPossiblyUndue:
			// BR-041: jamais "possivelmente indevida" por ausência de documento.
			if f.ExpectedSource == engine.SourceNone && f.DocumentaryEvidences == 0 {
				return rule("no_documentary_basis", "classification",
					"Este achado não tem base documental localizada nem evidência documental anexada. Ausência de documento não fundamenta \"possivelmente indevida\" (BR-041): anexe o documento que sustenta a conclusão.")
			}
		case engine.ClassAboveContract:
			contractual := f.ExpectedSource == engine.SourceContractClause || f.ExpectedSource == engine.SourceAmendment ||
				f.ExpectedSource == engine.SourceFeeTable
			if !contractual || !f.ExpectedSourceValidated || f.DifferenceValue == nil || !positive(*f.DifferenceValue) {
				return rule("not_above_contract", "classification",
					"\"Acima da taxa contratada\" exige valor esperado vindo de cláusula contratual validada por humano e valor cobrado maior que o esperado (BR-046).")
			}
		}

		before := map[string]any{"classification": f.Classification, "status": f.Status}
		fromClass, fromStatus := f.Classification, f.Status
		toStatus := FindingReviewed
		event := "classified"
		if confirm {
			toStatus = FindingApproved
			_, err = tx.Exec(ctx, `
				UPDATE audit_findings
				   SET classification = $2, classification_origin = 'human', status = 'approved',
				       approved_by = $3, approved_at = now(), approval_note = $4,
				       needs_reevaluation = false, reevaluation_reason = NULL
				 WHERE id = $1`, id, target, *scope.UserID, rationale)
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE audit_findings
				   SET classification = $2, classification_origin = 'human', status = 'reviewed',
				       reviewed_by = $3, reviewed_at = now(), review_rationale = $4,
				       approved_by = NULL, approved_at = NULL, approval_note = NULL
				 WHERE id = $1`, id, target, *scope.UserID, rationale)
		}
		if err != nil {
			return guardError(err)
		}
		if err := history(ctx, tx, f.ClientID, id, event, &fromClass, &target, &fromStatus, &toStatus, rationale,
			map[string]any{"basis": basis, "confirmed_irregularity": confirm}, scope.UserID, "user"); err != nil {
			return err
		}
		if err := syncAuditStatus(ctx, tx, f.AuditID); err != nil {
			return err
		}
		action := "audits.finding_classified"
		if confirm {
			action = "audits.finding_irregularity_confirmed"
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, action, "audit_finding", id, before,
			map[string]any{"classification": target, "status": toStatus, "rationale": rationale, "basis": basis})); err != nil {
			return err
		}
		detail, err = findingDetailTx(ctx, tx, id)
		return err
	})
	return detail, err
}

func positive(value string) bool {
	return !strings.HasPrefix(value, "-") && strings.Trim(value, "0.") != ""
}

// ApproveFinding aprova a classificação revisada. Quem revisou não aprova.
func (s *Service) ApproveFinding(ctx context.Context, scope db.Scope, id uuid.UUID, note string, info RequestInfo) (*FindingDetail, error) {
	return s.decide(ctx, scope, id, info, "approved", strings.TrimSpace(note), func(f *Finding, locks Locks) error {
		if !locks.Approve.Allowed {
			return conflict("finding_locked", firstReason(locks.Approve))
		}
		if f.ReviewedBy != nil && f.ReviewedBy.ID == *scope.UserID {
			return rule("segregation_of_duties", "", "Você revisou este achado. Quem revisa não aprova: a aprovação cabe a outra pessoa.")
		}
		return nil
	})
}

// RejectFinding devolve o achado ao revisor, com o motivo.
func (s *Service) RejectFinding(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*FindingDetail, error) {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minRationaleSize {
		return nil, rule("reason_required", "reason", "Informe o motivo da devolução (ao menos 10 caracteres).")
	}
	return s.decide(ctx, scope, id, info, "rejected", reason, func(f *Finding, locks Locks) error {
		if !locks.Reject.Allowed {
			return conflict("finding_locked", firstReason(locks.Reject))
		}
		return nil
	})
}

// ReopenFinding desfaz a decisão humana: o achado volta à classificação do motor e à fila de revisão.
// Nada se perde — a decisão anterior fica no histórico.
func (s *Service) ReopenFinding(ctx context.Context, scope db.Scope, id uuid.UUID, reason string, info RequestInfo) (*FindingDetail, error) {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minRationaleSize {
		return nil, rule("reason_required", "reason", "Informe o motivo da reabertura (ao menos 10 caracteres).")
	}
	return s.decide(ctx, scope, id, info, "reopened", reason, func(f *Finding, locks Locks) error {
		if !locks.Reopen.Allowed {
			return conflict("finding_locked", firstReason(locks.Reopen))
		}
		return nil
	})
}

func (s *Service) decide(ctx context.Context, scope db.Scope, id uuid.UUID, info RequestInfo, event, why string,
	check func(*Finding, Locks) error) (*FindingDetail, error) {
	if scope.UserID == nil {
		return nil, errors.New("decisão sem usuário identificado")
	}
	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		f, err := lockFinding(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := check(f, locksOf(f)); err != nil {
			return err
		}
		fromClass, fromStatus := f.Classification, f.Status
		toClass, toStatus := f.Classification, f.Status
		rationale := why
		switch event {
		case "approved":
			toStatus = FindingApproved
			if rationale == "" {
				rationale = "Classificação aprovada."
			}
			_, err = tx.Exec(ctx, `UPDATE audit_findings SET status = 'approved', approved_by = $2, approved_at = now(),
				approval_note = $3 WHERE id = $1`, id, *scope.UserID, nullIfEmpty(why))
		case "rejected":
			toStatus = FindingRejected
			_, err = tx.Exec(ctx, `UPDATE audit_findings SET status = 'rejected', approved_by = NULL, approved_at = NULL,
				approval_note = NULL WHERE id = $1`, id)
		case "reopened":
			toClass, toStatus = f.EngineClassification, FindingPending
			_, err = tx.Exec(ctx, `
				UPDATE audit_findings
				   SET classification = engine_classification, classification_origin = 'engine', status = 'pending_review',
				       reviewed_by = NULL, reviewed_at = NULL, review_rationale = NULL,
				       approved_by = NULL, approved_at = NULL, approval_note = NULL
				 WHERE id = $1`, id)
		}
		if err != nil {
			return guardError(err)
		}
		if err := history(ctx, tx, f.ClientID, id, event, &fromClass, &toClass, &fromStatus, &toStatus, rationale, nil,
			scope.UserID, "user"); err != nil {
			return err
		}
		if err := syncAuditStatus(ctx, tx, f.AuditID); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, "audits.finding_"+event, "audit_finding", id,
			map[string]any{"classification": fromClass, "status": fromStatus},
			map[string]any{"classification": toClass, "status": toStatus, "reason": rationale})); err != nil {
			return err
		}
		detail, err = findingDetailTx(ctx, tx, id)
		return err
	})
	return detail, err
}

// ResolveReevaluation registra que o achado foi reavaliado por um humano depois de uma cláusula
// alterada ou de uma reexecução divergente, e foi mantido. Os usos de cláusula desatualizados são
// dados como resolvidos, com quem resolveu e a nota (BR-075).
func (s *Service) ResolveReevaluation(ctx context.Context, scope db.Scope, id uuid.UUID, note string, info RequestInfo) (*FindingDetail, error) {
	if scope.UserID == nil {
		return nil, errors.New("reavaliação sem usuário identificado")
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) < minRationaleSize {
		return nil, rule("reason_required", "note", "Descreva a reavaliação feita (ao menos 10 caracteres).")
	}
	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		f, err := lockFinding(ctx, tx, id)
		if err != nil {
			return err
		}
		stale, err := staleUses(ctx, tx, id)
		if err != nil {
			return err
		}
		if !f.NeedsReevaluation && len(stale) == 0 {
			return conflict("nothing_to_reevaluate", "Este achado não tem pendência de reavaliação.")
		}
		if err := resolveStaleUses(ctx, tx, id, scope.UserID, note); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE audit_findings SET needs_reevaluation = false, reevaluation_reason = NULL WHERE id = $1`, id); err != nil {
			return err
		}
		if err := history(ctx, tx, f.ClientID, id, "reevaluation_resolved", nil, nil, nil, nil, note,
			map[string]any{"stale_clause_uses": len(stale), "previous_reason": f.ReevaluationReason}, scope.UserID, "user"); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, "audits.finding_reevaluated", "audit_finding", id,
			map[string]any{"needs_reevaluation": f.NeedsReevaluation, "stale_clause_uses": len(stale)},
			map[string]any{"note": note})); err != nil {
			return err
		}
		detail, err = findingDetailTx(ctx, tx, id)
		return err
	})
	return detail, err
}

// ---------------------------------------------------------------------------------------------
// Evidências

// evidenceTarget diz o que cada tipo de evidência precisa apontar.
var evidenceRequires = map[string][]string{
	"contract_clause":       {"contract_clause_id"},
	"fee_table":             {"document_id"},
	"invoice":               {"document_id"},
	"receipt":               {"document_id"},
	"provider_doc":          {"document_id"},
	"external_file":         {"document_id"},
	"legal_rule":            {"tax_rule_id", "document_id"},
	"statement_line":        {"movement_id", "transaction_id", "document_id"},
	"raw_record":            {"raw_record_id"},
	"reconciliation_result": {"reconciliation_item_id"},
	"calculation":           {"note"},
	"market_reference":      {"note"},
}

// AddEvidence anexa uma evidência ao achado. A evidência é imutável: o que foi anexado não muda mais.
func (s *Service) AddEvidence(ctx context.Context, scope db.Scope, findingID uuid.UUID, req EvidenceRequest, info RequestInfo) (*FindingDetail, []httpx.FieldError, error) {
	if scope.UserID == nil {
		return nil, nil, errors.New("evidência sem usuário identificado")
	}
	var fields []httpx.FieldError
	evType := strings.TrimSpace(req.EvidenceType)
	if !oneOf(evType, EvidenceTypes) {
		fields = append(fields, httpx.FieldError{Field: "evidence_type", Code: "invalid_value"})
	}
	documentID := parseOptionalID("document_id", req.DocumentID, false, &fields)
	clauseID := parseOptionalID("contract_clause_id", req.ContractClauseID, false, &fields)
	taxRuleID := parseOptionalID("tax_rule_id", req.TaxRuleID, false, &fields)
	transactionID := parseOptionalID("transaction_id", req.TransactionID, false, &fields)
	movementID := parseOptionalID("movement_id", req.MovementID, false, &fields)
	rawRecordID := parseOptionalID("raw_record_id", req.RawRecordID, false, &fields)
	itemID := parseOptionalID("reconciliation_item_id", req.ReconciliationItemID, false, &fields)
	note := strings.TrimSpace(req.Note)
	excerpt := strings.TrimSpace(req.Excerpt)
	if len(note) > 4000 {
		fields = append(fields, httpx.FieldError{Field: "note", Code: "too_long"})
	}
	if len(excerpt) > 8000 {
		fields = append(fields, httpx.FieldError{Field: "excerpt", Code: "too_long"})
	}
	if req.PageNumber != nil && *req.PageNumber < 1 {
		fields = append(fields, httpx.FieldError{Field: "page_number", Code: "invalid_value"})
	}
	if req.DocumentVersion != nil && *req.DocumentVersion < 1 {
		fields = append(fields, httpx.FieldError{Field: "document_version", Code: "invalid_value"})
	}
	if documentID == nil && (req.PageNumber != nil || req.DocumentVersion != nil) {
		fields = append(fields, httpx.FieldError{Field: "document_id", Code: "required"})
	}
	if required, ok := evidenceRequires[evType]; ok {
		present := map[string]bool{"document_id": documentID != nil, "contract_clause_id": clauseID != nil,
			"tax_rule_id": taxRuleID != nil, "transaction_id": transactionID != nil, "movement_id": movementID != nil,
			"raw_record_id": rawRecordID != nil, "reconciliation_item_id": itemID != nil, "note": note != ""}
		satisfied := false
		for _, name := range required {
			satisfied = satisfied || present[name]
		}
		if !satisfied {
			fields = append(fields, httpx.FieldError{Field: required[0], Code: "required"})
		}
	}
	location := "null"
	if len(req.Location) > 0 {
		if !json.Valid(req.Location) || len(req.Location) > 4000 {
			fields = append(fields, httpx.FieldError{Field: "location", Code: "invalid_value"})
		} else {
			location = string(req.Location)
		}
	}
	if len(fields) > 0 {
		return nil, fields, nil
	}

	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		f, err := lockFinding(ctx, tx, findingID)
		if err != nil {
			return err
		}
		if locks := locksOf(f); !locks.AddEvidence.Allowed {
			return conflict("finding_locked", firstReason(locks.AddEvidence))
		}
		exists := func(field, query string, id *uuid.UUID) error {
			if id == nil {
				return nil
			}
			var found bool
			if err := tx.QueryRow(ctx, query, *id, f.ClientID).Scan(&found); err != nil {
				return err
			}
			if !found {
				return invalid(field, "not_found")
			}
			return nil
		}
		checks := []struct {
			field, query string
			id           *uuid.UUID
		}{
			{"document_id", `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1 AND client_id = $2 AND purged_at IS NULL)`, documentID},
			{"contract_clause_id", `SELECT EXISTS (SELECT 1 FROM contract_clauses WHERE id = $1 AND client_id = $2)`, clauseID},
			{"tax_rule_id", `SELECT EXISTS (SELECT 1 FROM tax_rules WHERE id = $1 AND $2::uuid IS NOT NULL)`, taxRuleID},
			{"transaction_id", `SELECT EXISTS (SELECT 1 FROM transactions WHERE id = $1 AND client_id = $2)`, transactionID},
			{"movement_id", `SELECT EXISTS (SELECT 1 FROM financial_movements WHERE id = $1 AND client_id = $2)`, movementID},
			{"raw_record_id", `SELECT EXISTS (SELECT 1 FROM raw_records WHERE id = $1 AND client_id = $2)`, rawRecordID},
			{"reconciliation_item_id", `SELECT EXISTS (SELECT 1 FROM reconciliation_items WHERE id = $1 AND client_id = $2)`, itemID},
		}
		for _, c := range checks {
			if err := exists(c.field, c.query, c.id); err != nil {
				return err
			}
		}
		version := req.DocumentVersion
		if documentID != nil {
			var current int
			if err := tx.QueryRow(ctx, `SELECT current_version FROM documents WHERE id = $1`, *documentID).Scan(&current); err != nil {
				return err
			}
			if version == nil {
				version = &current
			} else if *version > current {
				return invalid("document_version", "not_found")
			}
			if req.PageNumber != nil {
				var pages *int
				if err := tx.QueryRow(ctx, `SELECT page_count FROM document_versions WHERE document_id = $1 AND version = $2`,
					*documentID, *version).Scan(&pages); err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if pages != nil && *req.PageNumber > *pages {
					return invalid("page_number", "out_of_range")
				}
			}
		}
		hash := evidenceHash(evType, documentID, version, req.PageNumber, excerpt, clauseID, taxRuleID, transactionID,
			movementID, rawRecordID, itemID, note)
		evidenceID := uuid.New()
		_, err = tx.Exec(ctx, `
			INSERT INTO audit_evidences (id, client_id, audit_finding_id, evidence_type, origin, document_id, document_version,
			        page_number, excerpt, location, contract_clause_id, tax_rule_id, transaction_id, movement_id,
			        raw_record_id, reconciliation_item_id, note, hash, added_by)
			VALUES ($1, $2, $3, $4, 'user', $5, $6, $7, $8, NULLIF($9, 'null')::jsonb, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
			evidenceID, f.ClientID, findingID, evType, documentID, version, req.PageNumber, nullIfEmpty(excerpt), location,
			clauseID, taxRuleID, transactionID, movementID, rawRecordID, itemID, nullIfEmpty(note), hash, *scope.UserID)
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.ConstraintName == "audit_evidences_active_unique" {
				return conflict("evidence_already_attached", "Esta mesma evidência já está anexada ao achado.")
			}
			return fmt.Errorf("gravação da evidência falhou: %w", err)
		}
		after := map[string]any{"evidence_id": evidenceID, "evidence_type": evType, "document_id": documentID,
			"document_version": version, "page_number": req.PageNumber, "contract_clause_id": clauseID,
			"tax_rule_id": taxRuleID, "hash": hash}
		if err := history(ctx, tx, f.ClientID, findingID, "evidence_added", nil, nil, nil, nil, note, after, scope.UserID, "user"); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, "audits.evidence_added", "audit_finding", findingID, nil, after)); err != nil {
			return err
		}
		detail, err = findingDetailTx(ctx, tx, findingID)
		return err
	})
	if fields, err := fieldsOf(err); len(fields) > 0 || err != nil {
		return nil, fields, err
	}
	return detail, nil, nil
}

// RevokeEvidence revoga uma evidência, com motivo. A linha permanece, com quem revogou e por quê.
func (s *Service) RevokeEvidence(ctx context.Context, scope db.Scope, findingID, evidenceID uuid.UUID, reason string, info RequestInfo) (*FindingDetail, error) {
	if scope.UserID == nil {
		return nil, errors.New("revogação sem usuário identificado")
	}
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < minRationaleSize {
		return nil, rule("reason_required", "reason", "Informe o motivo da revogação (ao menos 10 caracteres).")
	}
	var detail *FindingDetail
	err := s.database.InScope(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		f, err := lockFinding(ctx, tx, findingID)
		if err != nil {
			return err
		}
		if f.AuditStatus == StatusClosed {
			return conflict("finding_locked", "A auditoria está encerrada.")
		}
		if f.DisputeID != nil {
			return conflict("finding_locked", "O achado integra uma contestação: as evidências do dossiê não podem ser revogadas.")
		}
		var evType string
		var revoked bool
		err = tx.QueryRow(ctx, `SELECT evidence_type, revoked_at IS NOT NULL FROM audit_evidences
			WHERE id = $1 AND audit_finding_id = $2`, evidenceID, findingID).Scan(&evType, &revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if revoked {
			return conflict("evidence_already_revoked", "Esta evidência já foi revogada.")
		}
		if _, err := tx.Exec(ctx, `UPDATE audit_evidences SET revoked_at = now(), revoked_by = $2, revoke_reason = $3
			WHERE id = $1`, evidenceID, *scope.UserID, reason); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.ConstraintName == "audit_findings_irregular_evidence" {
				return rule("irregular_requires_evidence", "",
					"Esta é a última evidência documental de uma irregularidade confirmada e não pode ser revogada (BR-044). Reabra o achado antes.")
			}
			return err
		}
		if err := history(ctx, tx, f.ClientID, findingID, "evidence_revoked", nil, nil, nil, nil, reason,
			map[string]any{"evidence_id": evidenceID, "evidence_type": evType}, scope.UserID, "user"); err != nil {
			return err
		}
		if err := ops.LogTx(ctx, tx, s.entry(scope, info, f.ClientID, "audits.evidence_revoked", "audit_finding", findingID,
			map[string]any{"evidence_id": evidenceID, "evidence_type": evType}, map[string]any{"reason": reason})); err != nil {
			return err
		}
		detail, err = findingDetailTx(ctx, tx, findingID)
		return err
	})
	return detail, err
}
