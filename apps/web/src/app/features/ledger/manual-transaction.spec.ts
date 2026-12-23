import { describe, expect, it } from 'vitest';

import { Transaction } from './ledger.models';
import {
  buildManualBody,
  buildPatchBody,
  checkIdentity,
  classificationOf,
  emptyManualForm,
  idempotencySession,
  ledgerFieldErrors,
  localToInstant,
  validateClassification,
  validateManual,
} from './manual-transaction';

const minimal = () => ({
  ...emptyManualForm(),
  company_id: 'e-1',
  direction: 'inflow',
  gross_amount: '100.000000',
  occurred_at: '2026-03-10T14:30',
  justification: 'Recebimento fora do arquivo',
});

describe('corpo do lançamento manual', () => {
  it('campo opcional vazio fica ausente — nunca "0", nunca texto vazio', () => {
    const body = buildManualBody(minimal());
    expect(body).toEqual({
      company_id: 'e-1',
      direction: 'inflow',
      kind: 'other',
      status: 'pending',
      gross_amount: '100.000000',
      currency: 'BRL',
      occurred_at: '2026-03-10T17:30:00Z',
      description: '',
      justification: 'Recebimento fora do arquivo',
    });
    for (const key of ['net_amount', 'fee_amount', 'tax_amount', 'discount_amount', 'settled_at', 'competence_date', 'installment_number', 'financial_account_id', 'counterparty_tax_id']) {
      expect(key in body).toBe(false);
    }
    expect(Object.values(body)).not.toContain('0');
    expect(Object.values(body)).not.toContain(0);
  });

  it('valores informados seguem como string decimal, inclusive o zero digitado de propósito', () => {
    const body = buildManualBody({ ...minimal(), net_amount: '97.500000', fee_amount: '2.500000', tax_amount: '0.000000' });
    expect(body['net_amount']).toBe('97.500000');
    expect(body['fee_amount']).toBe('2.500000');
    expect(body['tax_amount']).toBe('0.000000');
    expect('discount_amount' in body).toBe(false);
    expect(typeof body['gross_amount']).toBe('string');
  });

  it('parcelas viram inteiro; datas e textos são aparados', () => {
    const body = buildManualBody({
      ...minimal(),
      installment_number: ' 2 ',
      installment_total: '10',
      settled_at: '2026-03-11T09:00',
      competence_date: '2026-03-01',
      counterparty_name: '  ACME  ',
      currency: 'usd',
    });
    expect(body['installment_number']).toBe(2);
    expect(body['installment_total']).toBe(10);
    expect(body['settled_at']).toBe('2026-03-11T12:00:00Z');
    expect(body['competence_date']).toBe('2026-03-01');
    expect(body['counterparty_name']).toBe('ACME');
    expect(body['currency']).toBe('USD');
  });

  it('a mesma entrada gera o mesmo corpo (condição da idempotência no reenvio)', () => {
    expect(JSON.stringify(buildManualBody(minimal()))).toBe(JSON.stringify(buildManualBody(minimal())));
  });

  it('converte a hora de São Paulo para UTC e recusa data impossível', () => {
    expect(localToInstant('2026-01-01T00:00')).toBe('2026-01-01T03:00:00Z');
    expect(localToInstant('2026-02-30T10:00')).toBeNull();
    expect(localToInstant('ontem')).toBeNull();
  });
});

describe('validação do lançamento manual', () => {
  it('formulário mínimo válido não tem erro', () => {
    expect(validateManual(minimal())).toEqual({});
  });

  it('exige empresa, sentido, bruto, data e justificativa', () => {
    const errors = validateManual(emptyManualForm());
    expect(Object.keys(errors).sort()).toEqual(['company_id', 'direction', 'gross_amount', 'justification', 'occurred_at']);
  });

  it('identidade só é conferida quando todos os componentes são conhecidos', () => {
    expect(checkIdentity({ gross_amount: '100', net_amount: '90', fee_amount: '5', tax_amount: null, discount_amount: null }).mismatch).toBe(false);
    expect(checkIdentity({ gross_amount: '100', net_amount: '90', fee_amount: '5', tax_amount: '0', discount_amount: '0' }).mismatch).toBe(true);
    expect(checkIdentity({ gross_amount: '100', net_amount: '95', fee_amount: '5', tax_amount: '0', discount_amount: '0' }).mismatch).toBe(false);
    // Dentro da tolerância de um centavo.
    expect(checkIdentity({ gross_amount: '100', net_amount: '94.99', fee_amount: '5', tax_amount: '0', discount_amount: '0' }).mismatch).toBe(false);
  });

  it('identidade violada vira erro no líquido', () => {
    const errors = validateManual({ ...minimal(), net_amount: '90', fee_amount: '5', tax_amount: '0', discount_amount: '0' });
    expect(errors['net_amount']).toContain('não fecham');
  });

  it('parcelas incoerentes são recusadas', () => {
    expect(validateManual({ ...minimal(), installment_total: '3' })['installment_total']).toContain('exige o número');
    expect(validateManual({ ...minimal(), installment_number: '4', installment_total: '3' })['installment_total']).toContain('menor');
    expect(validateManual({ ...minimal(), installment_number: '0' })['installment_number']).toBeDefined();
  });
});

describe('política da chave de idempotência', () => {
  it('nasce uma vez, é reutilizada em todo reenvio e só muda após sucesso confirmado', () => {
    let n = 0;
    const session = idempotencySession(() => `chave-${++n}`);
    const first = session.current();
    expect(first).toBe('chave-1');
    // Reenvios após falha de rede, 422 ou clique repetido usam a mesma chave.
    expect(session.current()).toBe(first);
    expect(session.current()).toBe(first);
    expect(n).toBe(1);
    session.complete();
    expect(session.current()).toBe('chave-2');
    expect(session.current()).toBe('chave-2');
  });

  it('sessões diferentes (formulário reaberto) têm chaves diferentes', () => {
    let n = 0;
    const generate = () => `k-${++n}`;
    expect(idempotencySession(generate).current()).not.toBe(idempotencySession(generate).current());
  });
});

describe('erros de domínio por campo', () => {
  it('identity_mismatch usa o detalhe do backend; demais códigos são explicados', () => {
    const error = {
      error: {
        errors: [
          { field: 'net_amount', code: 'identity_mismatch' },
          { field: 'installment_total', code: 'inconsistent_installments' },
          { field: 'gross_amount', code: 'immutable' },
          { field: 'company_id', code: 'required' },
        ],
      },
    };
    const out = ledgerFieldErrors(error, 'líquido esperado 95,00; diferença 5,00', { company_id: 'Campo obrigatório.' });
    expect(out['net_amount']).toBe('líquido esperado 95,00; diferença 5,00');
    expect(out['installment_total']).toContain('Parcelas incoerentes');
    expect(out['gross_amount']).toContain('imutável');
    expect(out['company_id']).toBe('Campo obrigatório.');
  });

  it('tolera erro sem corpo', () => {
    expect(ledgerFieldErrors(null, 'x', {})).toEqual({});
  });
});

describe('edição de classificação', () => {
  const original = {
    kind: 'sale',
    status: 'pending',
    competence_date: '2026-03-10',
    description: 'Venda',
    counterparty_name: 'ACME',
    counterparty_tax_id: null,
    external_reference: null,
    installment_number: 1,
    installment_total: 3,
    financial_account_id: null,
  } as unknown as Transaction;

  it('envia só o que mudou, mais o motivo; campo esvaziado vai como null', () => {
    const form = { ...classificationOf(original), kind: 'fee', counterparty_name: '', installment_total: '', reason: ' reclassificação ' };
    expect(buildPatchBody(form, original)).toEqual({ kind: 'fee', counterparty_name: null, installment_total: null, reason: 'reclassificação' });
  });

  it('nunca inclui valores, moeda, sentido ou data de ocorrência', () => {
    const body = buildPatchBody({ ...classificationOf(original), status: 'settled', reason: 'm' }, original);
    for (const key of ['gross_amount', 'net_amount', 'fee_amount', 'currency', 'direction', 'occurred_at']) {
      expect(key in body).toBe(false);
    }
  });

  it('exige motivo e alguma alteração', () => {
    expect(validateClassification(classificationOf(original), original)['reason']).toBe('Informe o motivo da alteração.');
    expect(validateClassification({ ...classificationOf(original), reason: 'm' }, original)['reason']).toBe('Nenhum campo foi alterado.');
    expect(validateClassification({ ...classificationOf(original), kind: 'fee', reason: 'm' }, original)).toEqual({});
  });
});
