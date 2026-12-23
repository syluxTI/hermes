import { describe, expect, it } from 'vitest';

import { ApiProblem } from '../../core/api';
import { filterParams, readFilters } from '../../ui';
import { balanceQuery } from './account-detail';
import { HISTORY_LOCK_NOTE, accountFailureMessage } from './account-form';
import {
  Account,
  AccountDraft,
  BalanceHistory,
  accountCreateBody,
  accountDraftErrors,
  accountDraftOf,
  accountPatchBody,
  balanceChart,
  balanceView,
  movementSummaryRows,
  transactionSummaryRows,
} from './account.models';
import { ACCOUNT_FILTER_DEFAULTS, clientFilterPatch } from './accounts';

const account: Account = {
  id: 'a1',
  client_id: 'c1',
  company_id: 'e1',
  company_name: 'Aurora Matriz Ltda',
  kind: 'bank_account',
  display_name: 'Conta movimento',
  institution_name: 'Banco Exemplo',
  institution_code: '001',
  branch: '1234',
  account_number_masked: '****5678',
  currency: 'BRL',
  opening_balance: '100.000000',
  opening_balance_date: '2026-01-01',
  status: 'active',
  integration_id: null,
  created_at: '2026-12-01T12:00:00Z',
  updated_at: '2026-12-01T12:00:00Z',
};

function draft(patch: Partial<AccountDraft> = {}): AccountDraft {
  return {
    companyId: 'e1',
    kind: 'bank_account',
    displayName: 'Conta movimento',
    institutionName: 'Banco Exemplo',
    institutionCode: '',
    branch: '',
    numberMode: 'replace',
    accountNumber: '',
    currency: 'BRL',
    openingBalance: null,
    openingBalanceDate: '',
    status: 'active',
    ...patch,
  };
}

function history(status: string, points: [string, string][], reason: string | null = 'motivo do servidor'): BalanceHistory {
  return {
    data: points.map(([date, balance]) => ({ date, balance, currency: 'BRL', source: 'movement', as_of: null })),
    meta: {
      financial_account_id: 'a1',
      currency: 'BRL',
      granularity: 'day',
      date_from: null,
      date_to: null,
      timezone: 'America/Sao_Paulo',
      data_completeness: { status, reason },
    },
  };
}

describe('conta · validação de tela', () => {
  it('exige empresa, tipo, nome e instituição', () => {
    const errors = accountDraftErrors(draft({ companyId: '', kind: '', displayName: ' ', institutionName: '' }), null);
    expect(Object.keys(errors).sort()).toEqual(['company_id', 'display_name', 'institution_name', 'kind']);
    expect(accountDraftErrors(draft(), null)).toEqual({});
  });

  it('saldo inicial e data andam juntos', () => {
    expect(accountDraftErrors(draft({ openingBalance: '10.000000' }), null)).toEqual({
      opening_balance_date: 'Informe a data a que o saldo inicial se refere.',
    });
    expect(accountDraftErrors(draft({ openingBalanceDate: '2026-01-01' }), null)).toEqual({
      opening_balance: 'Informe o saldo inicial ou apague a data.',
    });
    expect(accountDraftErrors(draft({ openingBalance: '-10.000000', openingBalanceDate: '2026-01-01' }), null)).toEqual({});
    expect(accountDraftErrors(draft({ openingBalance: '1.000000', openingBalanceDate: '2026-02-30' }), null)).toEqual({
      opening_balance_date: 'Data inválida.',
    });
  });

  it('valida moeda, códigos curtos e número da conta', () => {
    const errors = accountDraftErrors(
      draft({ currency: 'REAL', institutionCode: 'código#', branch: 'x'.repeat(21), accountNumber: '-123' }),
      null,
    );
    expect(Object.keys(errors).sort()).toEqual(['account_number', 'branch', 'currency', 'institution_code']);
    expect(accountDraftErrors(draft({ accountNumber: '12345-6' }), null)).toEqual({});
  });

  it('na edição, substituir exige o novo número; manter e remover não validam o campo', () => {
    const base = accountDraftOf(account);
    expect(accountDraftErrors({ ...base, numberMode: 'replace' }, account)['account_number']).toContain('novo número');
    expect(accountDraftErrors({ ...base, numberMode: 'keep', accountNumber: '###' }, account)).toEqual({});
    expect(accountDraftErrors({ ...base, numberMode: 'remove' }, account)).toEqual({});
  });
});

describe('conta · formulário → corpo', () => {
  it('criação: opcionais vazios como null, moeda em maiúsculas, saldo como string decimal', () => {
    const body = accountCreateBody(
      draft({ currency: 'usd', accountNumber: ' 12345-6 ', openingBalance: '-1234.560000', openingBalanceDate: '2026-01-01' }),
    );
    expect(body).toEqual({
      company_id: 'e1',
      kind: 'bank_account',
      display_name: 'Conta movimento',
      institution_name: 'Banco Exemplo',
      institution_code: null,
      branch: null,
      account_number: '12345-6',
      currency: 'USD',
      opening_balance: '-1234.560000',
      opening_balance_date: '2026-01-01',
      status: 'active',
    });
    expect(typeof body.opening_balance).toBe('string');
    expect(accountCreateBody(draft()).account_number).toBeNull();
    expect(accountCreateBody(draft()).opening_balance).toBeNull();
  });

  it('o rascunho de edição nunca recebe o número da conta de volta', () => {
    const base = accountDraftOf(account);
    expect(base.accountNumber).toBe('');
    expect(base.numberMode).toBe('keep');
  });

  it('PATCH sem alteração é vazio e não toca no número', () => {
    const patch = accountPatchBody(account, accountDraftOf(account));
    expect(patch).toEqual({});
    expect('account_number' in patch).toBe(false);
  });

  it('PATCH: manter omite, substituir envia o novo, remover envia null', () => {
    const base = accountDraftOf(account);
    expect('account_number' in accountPatchBody(account, { ...base, numberMode: 'keep', accountNumber: '999' })).toBe(false);
    expect(accountPatchBody(account, { ...base, numberMode: 'replace', accountNumber: ' 99887-7 ' })).toEqual({
      account_number: '99887-7',
    });
    expect(accountPatchBody(account, { ...base, numberMode: 'remove' })).toEqual({ account_number: null });
  });

  it('PATCH limpa opcionais e o saldo inicial com null', () => {
    const base = accountDraftOf(account);
    expect(
      accountPatchBody(account, { ...base, institutionCode: '', branch: ' ', openingBalance: null, openingBalanceDate: '' }),
    ).toEqual({ institution_code: null, branch: null, opening_balance: null, opening_balance_date: null });
  });

  it('PATCH compara o saldo como decimal, não como texto', () => {
    const base = accountDraftOf(account);
    expect(accountPatchBody(account, { ...base, openingBalance: '100.00' })).toEqual({});
    expect(accountPatchBody(account, { ...base, openingBalance: '100.010000' })).toEqual({ opening_balance: '100.010000' });
  });

  it('409 de empresa/moeda com histórico explica o motivo e o caminho', () => {
    const problem: ApiProblem = {
      status: 409,
      title: 'Conflito',
      detail: 'Empresa e moeda da conta não podem ser alteradas: há movimentações financeiras vinculadas.',
      fields: {},
      codes: [],
      requestId: null,
    };
    expect(accountFailureMessage(problem)).toBe(`${problem.detail} ${HISTORY_LOCK_NOTE}`);
    expect(accountFailureMessage({ ...problem, status: 422, fields: { currency: 'Valor inválido.' } })).toBe(
      'Revise os campos destacados.',
    );
    expect(accountFailureMessage({ ...problem, status: 500, detail: 'falhou' })).toBe('falhou');
  });
});

describe('conta · histórico de saldo', () => {
  it('unavailable vira estado vazio, mesmo se viesse algum ponto', () => {
    expect(balanceView(history('unavailable', []))).toBe('unavailable');
    expect(balanceView(history('informed', []))).toBe('unavailable');
  });

  it('computed e informed são distinguidos para o aviso', () => {
    expect(balanceView(history('computed', [['2026-12-01', '10.000000']]))).toBe('computed');
    expect(balanceView(history('informed', [['2026-12-01', '10.000000']]))).toBe('informed');
  });

  it('o gráfico tem um ponto por saldo devolvido, como string, sem preencher dias ausentes', () => {
    const chart = balanceChart(history('informed', [['2026-12-01', '10.000000'], ['2026-12-05', '-3.500000']]));
    expect(chart.categories).toEqual(['01/12/2026', '05/12/2026']);
    expect(chart.series).toHaveLength(1);
    expect(chart.series[0].values).toEqual(['10.000000', '-3.500000']);
  });

  it('sem pontos não há série', () => {
    expect(balanceChart(undefined)).toEqual({ categories: [], series: [] });
    expect(balanceChart(history('unavailable', [])).series).toEqual([]);
  });

  it('parâmetros da série: período vazio não vai; período invertido não consulta', () => {
    expect(balanceQuery({ date_from: '', date_to: '', granularity: 'day' })).toEqual({ granularity: 'day' });
    expect(balanceQuery({ date_from: '2026-01-01', date_to: '2026-03-31', granularity: 'month' })).toEqual({
      granularity: 'month',
      date_from: '2026-01-01',
      date_to: '2026-03-31',
    });
    expect(balanceQuery({ date_from: '2026-03-01', date_to: '2026-01-01', granularity: 'day' })).toBeNull();
    expect(balanceQuery({ date_from: '', date_to: '', granularity: 'semana' })).toEqual({ granularity: 'day' });
  });
});

describe('conta · resumos', () => {
  it('movimentações: uma linha por moeda e sentido; sentido ausente não vira zero', () => {
    const rows = movementSummaryRows({
      count: 4,
      totals: [
        { currency: 'BRL', count: 3, inflow: { count: 2, amount: '10.000000' }, outflow: { count: 1, amount: '4.000000' } },
        { currency: 'USD', count: 1, inflow: null, outflow: { count: 1, amount: '2.000000' } },
      ],
    });
    expect(rows.map((r) => `${r.currency} ${r.directionLabel} ${r.count} ${r.amount}`)).toEqual([
      'BRL Entrada 2 10.000000',
      'BRL Saída 1 4.000000',
      'USD Saída 1 2.000000',
    ]);
  });

  it('transações usam o valor bruto', () => {
    const rows = transactionSummaryRows({
      count: 1,
      totals: [{ currency: 'BRL', count: 1, inflow: { count: 1, gross_amount: '99.990000' }, outflow: null }],
    });
    expect(rows).toEqual([
      { key: 'BRL|inflow', currency: 'BRL', direction: 'inflow', directionLabel: 'Entrada', count: 1, amount: '99.990000' },
    ]);
    expect(transactionSummaryRows(undefined)).toEqual([]);
  });
});

describe('conta · filtros ↔ query string', () => {
  it('lê os filtros do drilldown (cliente, empresa, tipo)', () => {
    const value = readFilters(ACCOUNT_FILTER_DEFAULTS, (key) => ({ client_id: 'c1', company_id: 'e1', kind: 'acquirer' })[key] ?? null);
    expect(filterParams(value)).toEqual({ client_id: 'c1', company_id: 'e1', kind: 'acquirer' });
  });

  it('trocar o cliente limpa a empresa', () => {
    expect(clientFilterPatch('c2')).toEqual({ client_id: 'c2', company_id: '' });
    expect(clientFilterPatch('')).toEqual({ client_id: '', company_id: '' });
  });
});
