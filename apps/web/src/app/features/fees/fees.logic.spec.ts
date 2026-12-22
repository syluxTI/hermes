import { describe, expect, it } from 'vitest';

import {
  CONTRACTED_STATUS_LABELS,
  analysisQuery,
  auditQuery,
  contractedStatusLabel,
  contractedStatusState,
  currenciesOf,
  definitionRows,
  feeRows,
  formatRate,
  groupLabel,
  groupingOf,
  monthRange,
} from './fees.logic';
import { CONTRACTED_STATUSES, FeeAnalysisRow } from './fees.model';

// Dados de exemplo: existem só neste teste.
function feeRow(overrides: Partial<FeeAnalysisRow> = {}): FeeAnalysisRow {
  return {
    group_key: 'acquirer_x',
    group_label: 'acquirer_x',
    currency: 'BRL',
    fee_count: 10,
    charged_amount: '250.000000',
    base_count: 10,
    base_amount: '10000.000000',
    effective_rate: '2.50000000',
    contracted_count: 10,
    contracted_base_amount: '10000.000000',
    contracted_charged_amount: '250.000000',
    contracted_expected_amount: '200.000000',
    contracted_difference_amount: '50.000000',
    contracted_effective_rate: '2.50000000',
    contracted_rate: '2.00000000',
    other_source_count: 0,
    no_basis_count: 0,
    no_basis_charged_amount: null,
    under_review_count: 0,
    not_audited_count: 0,
    not_audited_charged_amount: null,
    divergence_count: 4,
    financial_impact: '50.000000',
    contracted_status: 'complete',
    contracted_status_reason: '',
    ...overrides,
  };
}

describe('fees.logic · formatRate', () => {
  it('formata pontos percentuais em pt-BR, com ao menos duas casas', () => {
    expect(formatRate('2.50000000')).toBe('2,50%');
    expect(formatRate('2.49000000')).toBe('2,49%');
    expect(formatRate('0.12345678')).toBe('0,1235%');
    expect(formatRate('12')).toBe('12,00%');
    expect(formatRate('1234.5')).toBe('1.234,50%');
    expect(formatRate('-0.75000000')).toBe('-0,75%');
  });

  it('arredonda meio para cima só na exibição, sem ponto flutuante', () => {
    expect(formatRate('1.00005000')).toBe('1,0001%');
    expect(formatRate('1.00004999')).toBe('1,00%');
    expect(formatRate('0.99995000')).toBe('1,00%');
    // 0.1 + 0.2 em float daria 0.30000000000000004; aqui o texto é preservado.
    expect(formatRate('0.30000000')).toBe('0,30%');
    expect(formatRate('99999999999999999999.12345678')).toBe('99.999.999.999.999.999.999,1235%');
  });

  it('null, vazio ou inválido é travessão — nunca 0%', () => {
    for (const raw of [null, undefined, '', '   ', 'abc', '1,5', 'NaN']) {
      expect(formatRate(raw)).toBe('—');
    }
    expect(formatRate(null)).not.toContain('0');
  });

  it('zero real continua sendo zero (é dado, não ausência)', () => {
    expect(formatRate('0.00000000')).toBe('0,00%');
    expect(formatRate('-0.00000000')).toBe('0,00%');
  });
});

describe('fees.logic · rótulos', () => {
  it('cada contracted_status tem rótulo próprio em pt-BR', () => {
    expect(CONTRACTED_STATUSES.map((status) => contractedStatusLabel(status))).toEqual([
      'Comparação completa',
      'Comparação parcial',
      'Não auditado',
      'Sem base documental',
      'Comparação indisponível',
    ]);
    expect(contractedStatusLabel('novo_estado')).toBe('novo_estado');
    expect(contractedStatusLabel(null)).toBe('—');
  });

  it('"sem base documental" nunca é apresentada como indevida ou irregular', () => {
    const label = CONTRACTED_STATUS_LABELS['no_documentary_basis'];
    expect(label).toBe('Sem base documental');
    expect(label.toLowerCase()).not.toContain('indevid');
    expect(label.toLowerCase()).not.toContain('irregular');
    // Estado visual neutro: não é alerta de cobrança errada.
    expect(contractedStatusState('no_documentary_basis')).toBe('neutral');
  });

  it('rótulo do grupo conforme o agrupamento; chave ausente é "não informado"', () => {
    expect(groupLabel({ group_key: 'mdr', group_label: 'mdr' }, 'fee_type')).toBe('MDR');
    expect(groupLabel({ group_key: '2026-03-01', group_label: null }, 'month')).toBe('mar/2026');
    expect(groupLabel({ group_key: 'a1', group_label: 'Conta movimento · Banco de Teste' }, 'account')).toBe('Conta movimento · Banco de Teste');
    expect(groupLabel({ group_key: 'credit', group_label: 'credit' }, 'modality')).toBe('credit');
    expect(groupLabel({ group_key: null, group_label: null }, 'provider')).toBe('Provedor não informado');
    expect(groupLabel({ group_key: null, group_label: null }, 'modality')).toBe('Modalidade não informada');
  });

  it('legenda vem de meta.definitions, na ordem de leitura, com o texto do servidor', () => {
    const rows = definitionRows({ not_audited: 'D', effective_rate: 'A', extra: 'Z', contracted_rate: 'C', no_basis: 'N', contracted_effective_rate: 'B' });
    expect(rows.map((row) => row.key)).toEqual(['effective_rate', 'contracted_effective_rate', 'contracted_rate', 'no_basis', 'not_audited', 'extra']);
    expect(rows[0]).toEqual({ key: 'effective_rate', label: 'Taxa efetiva', text: 'A' });
    expect(rows[5].label).toBe('extra');
    expect(definitionRows(null)).toEqual([]);
  });
});

describe('fees.logic · consultas', () => {
  it('query só com filtros preenchidos e sempre com group_by válido', () => {
    expect(analysisQuery({ client_id: '', group_by: '' })).toEqual({ group_by: 'provider' });
    expect(
      analysisQuery({
        client_id: 'c1',
        company_id: 'e1',
        financial_account_id: 'a1',
        provider_key: ' acquirer_x ',
        fee_type: 'mdr',
        date_from: '2026-03-01',
        date_to: '2026-03-31',
        group_by: 'month',
      }),
    ).toEqual({
      client_id: 'c1',
      company_id: 'e1',
      financial_account_id: 'a1',
      provider_key: 'acquirer_x',
      fee_type: 'mdr',
      date_from: '2026-03-01',
      date_to: '2026-03-31',
      group_by: 'month',
    });
    expect(analysisQuery({ group_by: 'qualquer' })).toEqual({ group_by: 'provider' });
    expect(groupingOf('modality')).toBe('modality');
  });

  it('intervalo do mês respeita o calendário', () => {
    expect(monthRange('2026-02-01')).toEqual({ from: '2026-02-01', to: '2026-02-28' });
    expect(monthRange('2028-02-01')).toEqual({ from: '2028-02-01', to: '2028-02-29' });
    expect(monthRange('2026-12-01')).toEqual({ from: '2026-12-01', to: '2026-12-31' });
    expect(monthRange('x')).toBeNull();
  });

  it('link para achados só quando os filtros de /findings reproduzem a linha', () => {
    const filters = { client_id: 'c1', company_id: '', fee_type: '', date_from: '2026-03-10', date_to: '', financial_account_id: '', provider_key: '' };
    expect(auditQuery({ group_key: 'mdr' }, 'fee_type', filters)).toEqual({ client_id: 'c1', date_from: '2026-03-10', fee_type: 'mdr' });
    // Mês: o recorte nunca alarga o período já filtrado.
    expect(auditQuery({ group_key: '2026-03-01' }, 'month', filters)).toEqual({ client_id: 'c1', date_from: '2026-03-10', date_to: '2026-03-31' });
    // A lista de achados não filtra por provedor, conta nem modalidade: sem link.
    expect(auditQuery({ group_key: 'acquirer_x' }, 'provider', filters)).toBeNull();
    expect(auditQuery({ group_key: 'a1' }, 'account', filters)).toBeNull();
    expect(auditQuery({ group_key: 'credit' }, 'modality', filters)).toBeNull();
    expect(auditQuery({ group_key: null }, 'fee_type', filters)).toBeNull();
    expect(auditQuery({ group_key: 'mdr' }, 'fee_type', { ...filters, provider_key: 'acquirer_x' })).toBeNull();
    expect(auditQuery({ group_key: 'mdr' }, 'fee_type', { ...filters, financial_account_id: 'a1' })).toBeNull();
  });
});

describe('fees.logic · linhas', () => {
  it('uma linha de exibição por linha da API, na mesma ordem, sem linha de total', () => {
    const data = [feeRow({ currency: 'BRL' }), feeRow({ currency: 'USD', charged_amount: '50.000000' }), feeRow({ group_key: 'outro', currency: 'BRL' })];
    const rows = feeRows(data, 'provider', {});
    expect(rows).toHaveLength(3);
    expect(rows.map((view) => view.row)).toEqual(data);
    expect(new Set(rows.map((view) => view.key)).size).toBe(3);
    expect(currenciesOf(data)).toEqual(['BRL', 'USD']);
  });

  it('null vira travessão com o motivo, nunca 0', () => {
    const [view] = feeRows(
      [
        feeRow({
          base_count: 0,
          base_amount: null,
          effective_rate: null,
          contracted_count: 0,
          contracted_rate: null,
          contracted_effective_rate: null,
          contracted_difference_amount: null,
          contracted_status: 'not_audited',
          contracted_status_reason: 'Nenhuma cobrança do grupo foi auditada ainda.',
        }),
      ],
      'provider',
      {},
    );
    expect(view.effectiveRate).toBe('—');
    expect(view.effectiveRateReason).toContain('valor-base');
    expect(view.contractedRate).toBe('—');
    expect(view.contractedEffectiveRate).toBe('—');
    expect(view.contractedReason).toBe('Nenhuma cobrança do grupo foi auditada ainda.');
    expect(view.statusLabel).toBe('Não auditado');
  });

  it('sem base documental: rótulo fiel, motivo do servidor e taxa contratada desconhecida (não zero)', () => {
    const [view] = feeRows(
      [
        feeRow({
          contracted_count: 0,
          contracted_rate: null,
          contracted_effective_rate: null,
          contracted_difference_amount: null,
          no_basis_count: 10,
          no_basis_charged_amount: '250.000000',
          contracted_status: 'no_documentary_basis',
          contracted_status_reason: 'Sem base documental localizada: não há contrato, tabela de taxas ou cláusula validada para estas cobranças.',
        }),
      ],
      'provider',
      {},
    );
    expect(view.statusLabel).toBe('Sem base documental');
    expect(view.statusState).toBe('neutral');
    expect(view.contractedRate).toBe('—');
    expect(view.contractedRate).not.toContain('0');
    expect(view.contractedReason).toContain('Sem base documental localizada');
    expect(`${view.statusLabel} ${view.statusReason}`.toLowerCase()).not.toContain('indevid');
  });

  it('comparação completa: as duas taxas do mesmo subconjunto, sem motivo de ausência', () => {
    const [view] = feeRows([feeRow()], 'provider', {});
    expect(view.contractedEffectiveRate).toBe('2,50%');
    expect(view.contractedRate).toBe('2,00%');
    expect(view.contractedReason).toBeNull();
    expect(view.effectiveRateReason).toBeNull();
  });
});
