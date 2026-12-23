package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/sylux/hermes/services/api/internal/ops"
	"github.com/sylux/hermes/services/api/internal/platform/db"
)

const (
	contextOpen  = "<dados_do_cliente>"
	contextClose = "</dados_do_cliente>"

	failureConsent     = "consent_missing"
	failureUnavailable = "provider_unavailable"
	failureProvider    = "provider_error"
	failureRefusal     = "provider_refusal"
	failureTruncated   = "output_truncated"
	failureStop        = "unexpected_stop"
	failureTaskLost    = "task_lost"
	failureModel       = "model_changed"
)

// userMessage monta o conteúdo enviado como mensagem do usuário. O dado do cliente vai em JSON entre
// delimitadores; a codificação JSON de Go escapa < e >, então nenhum texto do cliente consegue
// fechar o delimitador e se passar por instrução.
func userMessage(purpose *Purpose, payload map[string]any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return "Finalidade: " + purpose.Label + ".\nAnalise os dados abaixo conforme as instruções do sistema.\n" +
		contextOpen + "\n" + string(raw) + "\n" + contextClose, nil
}

type preparedRun struct {
	clientID    uuid.UUID
	requestedBy uuid.UUID
	entityID    uuid.UUID
	purpose     *Purpose
	model       string
	data        *contextData
	user        string
	// done indica que não há o que enviar: a análise já terminou (ou foi encerrada agora).
	done bool
}

// HandleJob executa uma análise da fila. O envio ao provedor acontece fora de transação; antes dele,
// o consentimento é conferido de novo (pode ter sido revogado com a análise na fila) e o contexto
// mínimo é montado com o papel de banco da IA. Erro devolvido pede nova tentativa à fila — só
// acontece em falha transitória do provedor ou do banco.
func (s *Service) HandleJob(ctx context.Context, payload json.RawMessage, attempt, maxAttempts int) error {
	var body struct {
		RunID    string `json:"run_id"`
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil // payload ilegível nunca passará a ser legível: não adianta repetir
	}
	runID, errRun := uuid.Parse(body.RunID)
	clientID, errClient := uuid.Parse(body.ClientID)
	if errRun != nil || errClient != nil {
		return nil
	}
	// O escopo da tarefa é o cliente da análise: a RLS impede que o contexto alcance outro cliente.
	scope := db.Scope{ClientIDs: []uuid.UUID{clientID}}

	prepared, err := s.prepare(ctx, scope, runID)
	if err != nil {
		return err
	}
	if prepared.done {
		s.notifyRequester(ctx, scope, runID)
		return nil
	}

	maxTokens, err := s.settings.Int(ctx, KeyMaxOutputTokens)
	if err != nil {
		return err
	}
	timeout, err := s.settings.Int(ctx, KeyRequestTimeout)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	response, callErr := s.provider.Complete(callCtx, ProviderRequest{Model: prepared.model, MaxTokens: maxTokens,
		System: prepared.purpose.System(), User: prepared.user, Schema: prepared.purpose.Schema()})
	cancel()

	shuttingDown := errors.Is(ctx.Err(), context.Canceled)
	canRetry := attempt < maxAttempts || shuttingDown
	// O resultado é gravado mesmo que a tarefa esteja sendo cancelada: a chamada já foi feita e paga.
	retry, err := s.finish(context.WithoutCancel(ctx), scope, runID, prepared, response, callErr, canRetry)
	if err != nil {
		return err
	}
	if retry != nil {
		return retry
	}
	s.notifyRequester(ctx, scope, runID)
	return nil
}

func (s *Service) aiEntry(clientID uuid.UUID, action string, runID uuid.UUID, before, after any) ops.Entry {
	return ops.Entry{ClientID: &clientID, ActorType: "ai", Action: action, EntityType: "ai_run", EntityID: runID.String(),
		Before: before, After: after}
}

// endRun encerra uma análise sem proposta. tx já está com o papel da IA.
func endRun(ctx context.Context, tx pgx.Tx, runID uuid.UUID, status, code, reason string) error {
	_, err := tx.Exec(ctx, `UPDATE ai_runs SET status = $2, failure_code = $3, failure_reason = $4,
		started_at = COALESCE(started_at, now()), finished_at = now() WHERE id = $1`, runID, status, code, truncate(reason, 1000))
	return err
}

func (s *Service) prepare(ctx context.Context, scope db.Scope, runID uuid.UUID) (*preparedRun, error) {
	out := &preparedRun{}
	err := s.asAI(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		var (
			purposeKey, status, promptVersion, params string
		)
		err := tx.QueryRow(ctx, `SELECT client_id, requested_by, purpose, entity_id, status, model, prompt_version, params::text
			FROM ai_runs WHERE id = $1 FOR UPDATE`, runID).
			Scan(&out.clientID, &out.requestedBy, &purposeKey, &out.entityID, &status, &out.model, &promptVersion, &params)
		if errors.Is(err, pgx.ErrNoRows) {
			out.done = true
			return nil
		}
		if err != nil {
			return err
		}
		if status != StatusQueued && status != StatusRunning {
			out.done = true
			return nil
		}
		end := func(status, code, reason, action string) error {
			out.done = true
			if err := endRun(ctx, tx, runID, status, code, reason); err != nil {
				return err
			}
			return ops.LogTx(ctx, tx, s.aiEntry(out.clientID, action, runID, nil, map[string]any{
				"purpose": purposeKey, "status": status, "failure_code": code, "reason": reason, "provider_requests": 0}))
		}
		if !s.Available(ctx) {
			return end(StatusFailed, failureUnavailable, unavailableDetail, "ai.analysis_failed")
		}
		purpose, ok := purposeOf(purposeKey)
		if !ok || purpose.PromptVersion != promptVersion || s.model != out.model {
			return end(StatusFailed, failureModel,
				"O modelo ou a versão do prompt mudou depois do pedido. Solicite a análise novamente.", "ai.analysis_failed")
		}
		out.purpose = purpose
		// BR-106: sem consentimento vigente no momento do envio, nada sai da plataforma.
		consentID, err := activeConsent(ctx, tx, out.clientID, purposeKey)
		if err != nil {
			return err
		}
		if consentID == uuid.Nil {
			return end(StatusBlocked, failureConsent,
				"O consentimento do cliente para esta finalidade não está vigente. Nenhum dado foi enviado ao provedor.",
				"ai.analysis_blocked")
		}
		var runParams analysisParams
		if err := json.Unmarshal([]byte(params), &runParams); err != nil {
			return end(StatusFailed, "invalid_params", "Os parâmetros gravados da análise são ilegíveis.", "ai.analysis_failed")
		}
		data, err := purpose.build(ctx, tx, runInfo{ClientID: out.clientID, EntityID: out.entityID, Params: runParams})
		var noCtx *contextError
		if errors.As(err, &noCtx) {
			return end(StatusFailed, noCtx.Code, noCtx.Detail, "ai.analysis_failed")
		}
		if err != nil {
			return fmt.Errorf("montagem do contexto da análise falhou: %w", err)
		}
		if out.user, err = userMessage(purpose, data.Payload); err != nil {
			return err
		}
		out.data = data
		_, err = tx.Exec(ctx, `UPDATE ai_runs SET status = 'running', started_at = COALESCE(started_at, now()) WHERE id = $1`, runID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) cost(ctx context.Context, input, output int64) (*decimal.Decimal, error) {
	priceIn, err := s.settings.Decimal(ctx, KeyPriceInputMTok)
	if err != nil {
		return nil, err
	}
	priceOut, err := s.settings.Decimal(ctx, KeyPriceOutputMTok)
	if err != nil {
		return nil, err
	}
	million := decimal.NewFromInt(1_000_000)
	total := decimal.NewFromInt(input).Mul(priceIn).Add(decimal.NewFromInt(output).Mul(priceOut)).Div(million).Round(6)
	return &total, nil
}

func jsonOrNull(raw json.RawMessage) *string {
	if len(raw) == 0 || !json.Valid(raw) {
		return nil
	}
	text := string(raw)
	return &text
}

// finish grava o resultado da chamada. Devolve retry não nulo quando a falha é transitória e ainda
// há tentativas: a análise volta para a fila e a tarefa é repetida.
func (s *Service) finish(ctx context.Context, scope db.Scope, runID uuid.UUID, prepared *preparedRun,
	response *ProviderResponse, callErr error, canRetry bool) (retry error, err error) {
	purpose := prepared.purpose
	input := map[string]any{"system": purpose.System(), "user": prepared.user}
	base := map[string]any{"purpose": purpose.Key, "provider": s.provider.Name(), "model": prepared.model,
		"prompt_version": purpose.PromptVersion}

	var providerErr *ProviderError
	if callErr != nil && !errors.As(callErr, &providerErr) {
		providerErr = &ProviderError{Message: callErr.Error(),
			Transient: errors.Is(callErr, context.DeadlineExceeded) || errors.Is(callErr, context.Canceled), Calls: 1}
	}
	if providerErr != nil {
		err = s.asAI(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
			status := StatusFailed
			if providerErr.Transient && canRetry {
				status = StatusQueued
				retry = fmt.Errorf("falha transitória do provedor de IA: %s", providerErr.Error())
			}
			reason := providerErr.Error()
			if _, err := tx.Exec(ctx, `UPDATE ai_runs SET status = $2, provider_calls = provider_calls + $3,
				request_payload = COALESCE($4::jsonb, request_payload), provider_request_id = COALESCE($5, provider_request_id),
				failure_code = CASE WHEN $2 = 'failed' THEN $6 END, failure_reason = CASE WHEN $2 = 'failed' THEN $7 END,
				finished_at = CASE WHEN $2 = 'failed' THEN now() END WHERE id = $1`,
				runID, status, providerErr.Calls, jsonOrNull(providerErr.SentBody), optional(providerErr.RequestID),
				failureProvider, truncate(reason, 1000)); err != nil {
				return err
			}
			base["outcome"], base["http_status"], base["error_type"], base["error"] = status, providerErr.Status, providerErr.Type, reason
			base["provider_requests"], base["will_retry"] = providerErr.Calls, retry != nil
			return ops.LogTx(ctx, tx, s.aiEntry(prepared.clientID, "ai.provider_called", runID, input, base))
		})
		return retry, err
	}

	cost, err := s.cost(ctx, response.InputTokens, response.OutputTokens)
	if err != nil {
		return nil, err
	}
	// Conferência da resposta (BR-102): o que não tem os cinco blocos, ou não aponta dado enviado,
	// é rejeitado e não vira proposta.
	var (
		stored      *StoredOutput
		failureCode string
		failure     string
	)
	switch response.StopReason {
	case "end_turn":
		output, discarded, parseErr := parseOutput(response.Text, prepared.data.Refs)
		var items []any
		if parseErr == nil {
			var more []Discarded
			items, more, parseErr = purpose.validate(output.Items, prepared.data)
			discarded = append(discarded, more...)
		}
		var rejected *outputError
		switch {
		case errors.As(parseErr, &rejected):
			failureCode, failure = rejected.Code, "A resposta do provedor foi rejeitada: "+rejected.Detail+"."
		case parseErr != nil:
			return nil, parseErr
		default:
			if items == nil {
				items = []any{}
			}
			if discarded == nil {
				discarded = []Discarded{}
			}
			output.Origin.Provider, output.Origin.Model = s.provider.Name(), prepared.model
			output.Origin.PromptVersion, output.Origin.DataCategories = purpose.PromptVersion, purpose.DataSent
			stored = &StoredOutput{Summary: output.Summary, Origin: output.Origin, Evidence: output.Evidence,
				Criteria: output.Criteria, Confidence: output.Confidence, Limitations: output.Limitations,
				Items: items, Discarded: discarded}
		}
	case "refusal":
		failureCode, failure = failureRefusal, "O provedor recusou a solicitação. Nenhuma proposta foi gerada."
	case "max_tokens":
		failureCode, failure = failureTruncated,
			"A resposta do provedor foi cortada pelo limite de tokens de saída e não pode ser usada. Nenhuma proposta foi gerada."
	default:
		failureCode, failure = failureStop, fmt.Sprintf(
			"O provedor encerrou a resposta de forma inesperada (%s). Nenhuma proposta foi gerada.", truncate(response.StopReason, 60))
	}

	err = s.asAI(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		status := StatusSucceeded
		var code, reason *string
		if stored == nil {
			status, code, reason = StatusRejected, &failureCode, &failure
		}
		if _, err := tx.Exec(ctx, `UPDATE ai_runs SET status = $2, provider_calls = provider_calls + $3,
			request_payload = $4::jsonb, response_payload = $5::jsonb, provider_request_id = $6, stop_reason = $7,
			input_tokens = $8, output_tokens = $9, estimated_cost_usd = $10::numeric, failure_code = $11,
			failure_reason = $12, finished_at = now() WHERE id = $1`,
			runID, status, response.Calls, jsonOrNull(response.SentBody), jsonOrNull(response.Raw),
			optional(response.RequestID), optional(response.StopReason), response.InputTokens, response.OutputTokens,
			cost.String(), code, reason); err != nil {
			return fmt.Errorf("gravação do resultado da análise falhou: %w", err)
		}
		base["outcome"], base["stop_reason"], base["provider_requests"] = status, response.StopReason, response.Calls
		base["usage_input"], base["usage_output"], base["estimated_cost_usd"] = response.InputTokens, response.OutputTokens, cost.String()
		base["output"], base["provider_message_id"] = response.Text, response.MessageID
		if stored == nil {
			base["failure_code"], base["failure_reason"] = failureCode, failure
		} else {
			rawOutput, err := json.Marshal(stored)
			if err != nil {
				return err
			}
			var proposalID uuid.UUID
			if err := tx.QueryRow(ctx, `
				INSERT INTO ai_proposals (client_id, run_id, purpose, entity_type, entity_id, output, model, prompt_version,
				                          input_tokens, output_tokens, estimated_cost_usd, requested_by)
				VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11::numeric, $12) RETURNING id`,
				prepared.clientID, runID, purpose.Key, purpose.EntityType, prepared.entityID, string(rawOutput), prepared.model,
				purpose.PromptVersion, response.InputTokens, response.OutputTokens, cost.String(), prepared.requestedBy).
				Scan(&proposalID); err != nil {
				return fmt.Errorf("gravação da proposta falhou: %w", err)
			}
			base["proposal_id"], base["discarded"] = proposalID, len(stored.Discarded)
		}
		return ops.LogTx(ctx, tx, s.aiEntry(prepared.clientID, "ai.provider_called", runID, input, base))
	})
	return nil, err
}

// notifyRequester avisa quem pediu a análise. É acessório: roda com o papel da aplicação (a IA não
// escreve notificações) e sua falha não desfaz nem repete a análise.
func (s *Service) notifyRequester(ctx context.Context, scope db.Scope, runID uuid.UUID) {
	_ = s.database.InScope(context.WithoutCancel(ctx), scope, func(ctx context.Context, tx pgx.Tx) error {
		var (
			clientID, requester uuid.UUID
			purposeKey, status  string
			reason              *string
		)
		err := tx.QueryRow(ctx, `SELECT client_id, requested_by, purpose, status, failure_reason FROM ai_runs WHERE id = $1`, runID).
			Scan(&clientID, &requester, &purposeKey, &status, &reason)
		if err != nil {
			return err
		}
		n := ops.Notification{ClientID: &clientID, UserID: &requester, Kind: "ai.analysis_finished", Severity: "info",
			Link: "/assistente", EntityType: "ai_run", EntityID: runID.String()}
		switch status {
		case StatusSucceeded:
			n.Title = "Proposta de IA pronta para revisão"
			n.Body = purposeLabel(purposeKey) + ": a proposta aguarda sua revisão."
		case StatusRejected, StatusBlocked, StatusFailed:
			n.Severity, n.Title = "warning", "Análise de IA encerrada sem proposta"
			n.Body = purposeLabel(purposeKey)
			if reason != nil {
				n.Body += ": " + *reason
			}
		default:
			return nil
		}
		return ops.NotifyTx(ctx, tx, n)
	})
}

// stuckGrace dá tempo de a tarefa recém-enfileirada aparecer para o worker.
const stuckGrace = 2 * time.Minute

// ReconcileStuck encerra como falha as análises abertas cuja tarefa não existe mais na fila (worker
// morto depois de esgotar as tentativas, por exemplo). Nada é reenviado ao provedor.
func (s *Service) ReconcileStuck(ctx context.Context) (int, error) {
	return s.reconcileStuck(ctx, nil, stuckGrace)
}

func (s *Service) reconcileStuck(ctx context.Context, only []uuid.UUID, grace time.Duration) (int, error) {
	type stuck struct{ id, clientID uuid.UUID }
	var found []stuck
	// A busca usa o papel da aplicação (a IA não lê a fila de tarefas); o encerramento, o da IA.
	err := s.database.InScope(ctx, db.UnrestrictedScope(nil), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id, r.client_id FROM ai_runs r
			 WHERE r.status IN ('queued', 'running')
			   AND r.requested_at <= now() - make_interval(secs => $3)
			   AND ($4::uuid[] IS NULL OR r.id = ANY($4))
			   AND NOT EXISTS (
			       SELECT 1 FROM tasks t
			        WHERE t.queue = $1 AND t.idempotency_key = $2 || r.id::text AND t.status IN ('queued', 'running'))`,
			QueueName, TaskType+":", grace.Seconds(), only)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item stuck
			if err := rows.Scan(&item.id, &item.clientID); err != nil {
				return err
			}
			found = append(found, item)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, fmt.Errorf("busca de análises de IA presas falhou: %w", err)
	}
	count := 0
	for _, item := range found {
		err := s.asAI(ctx, db.Scope{ClientIDs: []uuid.UUID{item.clientID}}, func(ctx context.Context, tx pgx.Tx) error {
			var status string
			err := tx.QueryRow(ctx, `SELECT status FROM ai_runs WHERE id = $1 FOR UPDATE`, item.id).Scan(&status)
			if err != nil || (status != StatusQueued && status != StatusRunning) {
				return err
			}
			const reason = "A tarefa da análise deixou a fila sem registrar resultado. Solicite a análise novamente."
			if err := endRun(ctx, tx, item.id, StatusFailed, failureTaskLost, reason); err != nil {
				return err
			}
			count++
			return ops.LogTx(ctx, tx, s.aiEntry(item.clientID, "ai.analysis_failed", item.id, nil,
				map[string]any{"status": StatusFailed, "failure_code": failureTaskLost, "reason": reason}))
		})
		if err != nil {
			return count, fmt.Errorf("encerramento de análise de IA presa falhou: %w", err)
		}
	}
	return count, nil
}
