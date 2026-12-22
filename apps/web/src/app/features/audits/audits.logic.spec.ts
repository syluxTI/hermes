import { HttpErrorResponse } from '@angular/common/http';
import { describe, expect, it } from 'vitest';

import {
  CLASSIFICATION_LABELS,
  CLASSIFICATION_OPTIONS,
  DISPUTE_EVENT_LABELS,
  DISPUTE_STATUS_LABELS,
  auditActions,
  buildAuditBody,
  buildEvidenceBody,
  buildRecoveryBody,
  buildSubmissionBody,
  classificationLabel,
  classificationTone,
  disputeBlock,
  disputesQuery,
  evidenceTargets,
  failureOf,
  findingsQuery,
  formatConfidence,
  formatPercent,
  historyTimeline,
  isAuditPending,
  lockReasons,
  requiredText,
  runLabel,
  validateAuditForm,
  validateClassify,
  validateEvidence,
  validateRecovery,
  validateSubmission,
} from './audits.logic';
import { CLASSIFICATIONS } from './audits.model';

const UUID = '11111111-2222-3333-4444-555555555555';

function httpError(status: number, body: unknown): HttpErrorResponse {
  return new HttpErrorResponse({ status, statusText: 'x', error: body });
}

describe('auditoria · classificações', () => {
  it('as nove classificações têm os rótulos fiéis, na ordem do motor', () => {
    expect(CLASSIFICATIONS).toHaveLength(9);
    expect(CLASSIFICATION_OPTIONS.map((option) => option.label)).toEqual([
      'Regular',
      'Divergência identificada',
      'Possivelmente indevida',
      'Duplicada',
      'Acima da taxa contratada',
      'Sem base documental',
      'Inconsistência tributária',
      'Requer revisão especializada',
      'Irregularidade confirmada',
    ]);
    expect(CLASSIFICATION_OPTIONS.map((option) => option.value)).toEqual([...CLASSIFICATIONS]);
  });

  it('"sem base documental" nunca é apresentada como indevida ou irregular', () => {
    const label = classificationLabel('no_documentary_basis_found').toLowerCase();
    expect(label).toBe('sem base documental');
    expect(label).not.toContain('indevid');
    expect(label).not.toContain('irregular');
    // Ausência de informação não usa tom de alerta nem de acusação.
    expect(classificationTone('no_documentary_basis_found')).toBe('neutral');
  });

  it('"divergência identificada" não é irregularidade; só irregular_confirmed usa a palavra e o tom "hot"', () => {
    expect(classificationLabel('divergence_identified').toLowerCase()).not.toContain('irregular');
    const withWord = Object.entries(CLASSIFICATION_LABELS).filter(([, label]) => label.toLowerCase().includes('irregular'));
    expect(withWord.map(([key]) => key)).toEqual(['irregular_confirmed']);
    const hot = CLASSIFICATIONS.filter((key) => classificationTone(key) === 'hot');
    expect(hot).toEqual(['irregular_confirmed']);
  });

  it('classificação desconhecida é exibida como veio; ausente vira travessão', () => {
    expect(classificationLabel('algo_novo')).toBe('algo_novo');
    expect(classificationLabel(null)).toBe('—');
  });
});

describe('auditoria · formatação sem Number', () => {
  it('null e inválido viram travessão, nunca zero', () => {
    expect(formatPercent(null)).toBe('—');
    expect(formatPercent(undefined)).toBe('—');
    expect(formatPercent('abc')).toBe('—');
    expect(formatConfidence(null)).toBe('—');
    expect(formatConfidence('')).toBe('—');
  });

  it('percentual e confiança são formatados por texto, sem perder casas', () => {
    expect(formatPercent('2.500000')).toBe('2,5%');
    expect(formatPercent('3')).toBe('3%');
    expect(formatPercent('0.000000')).toBe('0%');
    expect(formatPercent('1.990000000000000001')).toBe('1,990000000000000001%');
    expect(formatConfidence('0.8125')).toBe('81,25%');
    expect(formatConfidence('1.0000')).toBe('100%');
    expect(formatConfidence('0.0000')).toBe('0%');
  });
});

describe('auditoria · o que o estado permite', () => {
  it('na fila ou em execução: não reexecuta, não aprova, não encerra', () => {
    const actions = auditActions({ status: 'running', pending_review_count: 0 });
    expect(isAuditPending('queued')).toBe(true);
    expect(isAuditPending('in_review')).toBe(false);
    expect(actions.run.allowed).toBe(false);
    expect(lockReasons(actions.run)[0]).toContain('já está na fila ou em execução');
    expect(actions.approve.allowed).toBe(false);
    expect(actions.close.allowed).toBe(false);
  });

  it('em revisão com achados pendentes: aprovar bloqueado com a contagem no motivo', () => {
    const actions = auditActions({ status: 'in_review', pending_review_count: 3 });
    expect(actions.run.allowed).toBe(true);
    expect(actions.approve.allowed).toBe(false);
    expect(lockReasons(actions.approve).join(' ')).toContain('3 achado(s) pendente(s)');
    expect(actions.reject.allowed).toBe(true);
    expect(auditActions({ status: 'in_review', pending_review_count: 0 }).approve.allowed).toBe(true);
  });

  it('aprovada: não reexecuta, pode encerrar', () => {
    const actions = auditActions({ status: 'approved', pending_review_count: 0 });
    expect(actions.run.allowed).toBe(false);
    expect(actions.close.allowed).toBe(true);
    expect(actions.approve.allowed).toBe(false);
  });

  it('rótulo de execução muda depois da primeira', () => {
    expect(runLabel({ run_count: 0 })).toBe('Executar');
    expect(runLabel({ run_count: 2 })).toBe('Reexecutar');
  });

  it('contestação só nasce de achado aprovado, conclusivo, de auditoria aprovada', () => {
    const base = { status: 'approved', classification: 'possibly_undue', active: true, dispute_id: null, audit_status: 'approved' };
    expect(disputeBlock(base)).toBeNull();
    expect(disputeBlock({ ...base, audit_status: 'in_review' })).toContain('auditoria');
    expect(disputeBlock({ ...base, status: 'reviewed' })).toContain('aprovado');
    expect(disputeBlock({ ...base, dispute_id: 'd1' })).toContain('já integra');
    // Sem base documental e divergência não são conclusão.
    expect(disputeBlock({ ...base, classification: 'no_documentary_basis_found' })).toContain('Sem base documental');
    expect(disputeBlock({ ...base, classification: 'divergence_identified' })).toContain('não é uma conclusão');
  });
});

describe('auditoria · filtros', () => {
  it('chaves da URL viram os parâmetros da API de achados', () => {
    expect(
      findingsQuery({ classification: 'duplicated', finding_status: 'reviewed', fee_type: 'mdr', has_impact: 'true', needs_reevaluation: '', status: 'approved', client_id: 'c1' }),
    ).toEqual({ classification: 'duplicated', status: 'reviewed', fee_type: 'mdr', has_impact: 'true' });
  });

  it('contestações: cliente, auditoria e estado', () => {
    expect(disputesQuery({ client_id: 'c1', audit_id: 'a1', dispute_status: 'draft', status: 'approved' })).toEqual({ client_id: 'c1', audit_id: 'a1', status: 'draft' });
  });
});

describe('auditoria · validação', () => {
  it('nova auditoria exige cliente e período coerente', () => {
    const form = { client_id: '', company_id: '', title: '', category: '', period_start: '', period_end: '', run: false };
    expect(Object.keys(validateAuditForm(form)).sort()).toEqual(['client_id', 'period_end', 'period_start']);
    expect(validateAuditForm({ ...form, client_id: 'c1', period_start: '2026-03-10', period_end: '2026-03-01' })['period_end']).toContain('anterior');
    const ok = { ...form, client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31', run: true, title: '  Março  ' };
    expect(validateAuditForm(ok)).toEqual({});
    expect(buildAuditBody(ok)).toEqual({ client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31', title: 'Março', run: true });
  });

  it('classificar exige classificação e fundamentação com ao menos 10 caracteres', () => {
    expect(validateClassify('', '')).toEqual({ classification: 'Escolha a classificação.', rationale: 'Informe a fundamentação.' });
    expect(validateClassify('regular', 'curta')['rationale']).toBe('Escreva ao menos 10 caracteres.');
    expect(validateClassify('regular', '   123456789   ')['rationale']).toBe('Escreva ao menos 10 caracteres.');
    expect(validateClassify('regular', 'Confere com a cláusula 4.2.')).toEqual({});
    expect(requiredText('', 'o motivo')).toBe('Informe o motivo.');
  });

  it('evidência: cada tipo pede o seu alvo; cálculo e referência de mercado pedem a nota', () => {
    expect(evidenceTargets('statement_line').map((o) => o.value)).toEqual(['movement_id', 'transaction_id', 'document_id']);
    expect(evidenceTargets('calculation')).toEqual([]);
    const form = { evidence_type: 'invoice', target: 'document_id', target_id: '', document_version: '', page_number: '', excerpt: '', note: '' };
    expect(validateEvidence(form)['target_id']).toContain('Informe');
    expect(validateEvidence({ ...form, target_id: 'não-é-uuid' })['target_id']).toContain('inválido');
    expect(validateEvidence({ ...form, target_id: UUID, page_number: '0' })['page_number']).toBe('Página inválida.');
    expect(validateEvidence({ ...form, evidence_type: 'market_reference', target: '' })).toEqual({ note: 'Este tipo de evidência exige a nota.' });
    expect(buildEvidenceBody({ ...form, target_id: ` ${UUID} `, document_version: '2', page_number: '7', excerpt: ' trecho ', note: ' nota ' })).toEqual({
      evidence_type: 'invoice',
      document_id: UUID,
      document_version: 2,
      page_number: 7,
      excerpt: 'trecho',
      note: 'nota',
    });
  });

  it('registro de envio: canal e data informados pela pessoa; o corpo nunca leva "channel"', () => {
    const form = { channel_detail: '', sent_on: '', protocol: '', note: '' };
    expect(Object.keys(validateSubmission(form, '2026-12-22')).sort()).toEqual(['channel_detail', 'sent_on']);
    expect(validateSubmission({ ...form, channel_detail: 'Portal', sent_on: '2026-12-23' }, '2026-12-22')['sent_on']).toContain('futura');
    const body = buildSubmissionBody({ channel_detail: ' Portal da adquirente ', sent_on: '2026-12-20', protocol: ' P-1 ', note: '' });
    expect(body).toEqual({ channel_detail: 'Portal da adquirente', sent_on: '2026-12-20', protocol: 'P-1' });
    expect('channel' in body).toBe(false);
  });

  it('recuperação exige comprovação (BR-096) e valor maior que zero', () => {
    const form = { amount: '50.000000', received_on: '2026-12-20', proof_kind: '', proof_id: '', allocations: {}, note: '' };
    const errors = validateRecovery(form, ['f1'], '2026-12-22');
    expect(errors['proof_kind']).toContain('sem comprovação não há valor recuperado');
    expect(errors['proof_id']).toContain('sem comprovação não há valor recuperado');
    expect(validateRecovery({ ...form, amount: null }, ['f1'], '2026-12-22')['amount']).toBeDefined();
    expect(validateRecovery({ ...form, amount: '0.000000' }, ['f1'], '2026-12-22')['amount']).toBeDefined();
    const ok = { ...form, proof_kind: 'credit_movement_id', proof_id: UUID };
    expect(validateRecovery(ok, ['f1'], '2026-12-22')).toEqual({});
    expect(buildRecoveryBody(ok, ['f1'])).toEqual({ amount: '50.000000', received_on: '2026-12-20', credit_movement_id: UUID });
  });

  it('recuperação com mais de um achado exige parcelas, enviadas como string decimal', () => {
    const form = { amount: '50.000000', received_on: '2026-12-20', proof_kind: 'evidence_document_id', proof_id: UUID, allocations: {}, note: '' };
    expect(validateRecovery(form, ['f1', 'f2'], '2026-12-22')['allocations']).toContain('parcela');
    const filled = { ...form, allocations: { f1: '30.000000', f2: '20.000000' } };
    expect(validateRecovery(filled, ['f1', 'f2'], '2026-12-22')).toEqual({});
    const body = buildRecoveryBody(filled, ['f1', 'f2']);
    expect(body.allocations).toEqual([
      { audit_finding_id: 'f1', amount: '30.000000' },
      { audit_finding_id: 'f2', amount: '20.000000' },
    ]);
    expect(typeof body.amount).toBe('string');
  });
});

describe('auditoria · erros da API', () => {
  it('422 de regra de negócio: o detail do servidor é exibido como veio (BR-041)', () => {
    const failure = failureOf(
      httpError(422, {
        type: 'https://hermes.sylux.com/errors/no_documentary_basis',
        title: 'Regra de negócio não atendida',
        status: 422,
        detail: 'Sem base documental não fundamenta "possivelmente indevida" (BR-041).',
        errors: [{ field: 'classification', code: 'no_documentary_basis' }],
      }),
    );
    expect(failure.code).toBe('no_documentary_basis');
    expect(failure.message).toBe('Sem base documental não fundamenta "possivelmente indevida" (BR-041).');
    expect(failure.stale).toBe(false);
  });

  it('422 de validação de campos: "Campo: mensagem", com os códigos desta fase', () => {
    const failure = failureOf(
      httpError(422, {
        type: 'https://hermes.sylux.com/errors/validation_failed',
        status: 422,
        detail: 'A requisição tem campos inválidos',
        errors: [
          { field: 'evidence_document_id', code: 'proof_required' },
          { field: 'received_on', code: 'in_the_future' },
        ],
      }),
    );
    expect(failure.message).toContain('Documento comprobatório: Sem comprovação não há valor recuperado');
    expect(failure.message).toContain('Data do recebimento: A data não pode ser futura.');
  });

  it('403 mfa_required e 409 trazem a mensagem do servidor; 409 marca o estado como desatualizado', () => {
    const mfa = failureOf(httpError(403, { type: 'https://hermes.sylux.com/errors/mfa_required', status: 403, detail: 'Autorizar contestação exige MFA ativo na conta.' }));
    expect(mfa.code).toBe('mfa_required');
    expect(mfa.message).toBe('Autorizar contestação exige MFA ativo na conta.');
    const conflict = failureOf(httpError(409, { type: 'https://hermes.sylux.com/errors/finding_locked', status: 409, detail: 'O achado já foi aprovado; reabra-o para reclassificar.' }));
    expect(conflict.stale).toBe(true);
    expect(conflict.message).toContain('reabra-o');
  });
});

describe('contestação · textos nunca sugerem envio pelo sistema', () => {
  it('estado e evento "submitted" falam em registro de envio', () => {
    expect(DISPUTE_STATUS_LABELS['submitted']).toBe('Envio registrado');
    expect(DISPUTE_EVENT_LABELS['submitted']).toContain('feito por uma pessoa, fora do sistema');
    for (const label of [...Object.values(DISPUTE_STATUS_LABELS), ...Object.values(DISPUTE_EVENT_LABELS)]) {
      expect(label).not.toMatch(/enviad[ao] automaticamente|envio automático|enviar agora/i);
    }
  });
});

describe('achado · histórico', () => {
  it('mostra a mudança de classificação e de estado com os rótulos', () => {
    const [event] = historyTimeline([
      {
        id: 'h1',
        event_type: 'classified',
        from_classification: 'divergence_identified',
        to_classification: 'possibly_undue',
        from_status: 'pending_review',
        to_status: 'reviewed',
        rationale: 'Cláusula 4.2 fixa taxa menor.',
        details: {},
        actor: { id: 'u1', full_name: 'Pessoa Revisora' },
        actor_type: 'user',
        created_at: '2026-04-01T12:00:00Z',
      },
    ]);
    expect(event.action).toBe('Classificado');
    expect(event.actor).toBe('Pessoa Revisora');
    expect(event.detail).toBe('Divergência identificada → Possivelmente indevida · Pendente de revisão → Revisado · Cláusula 4.2 fixa taxa menor.');
    expect(historyTimeline(null)).toEqual([]);
  });
});
