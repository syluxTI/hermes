import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Fees } from './fees';
import { FeeAnalysis, FeeAnalysisRow } from './fees.model';

const URL = `${API_BASE_URL}/fees/analysis`;
const ALL = ['fees.read', 'audits.read'];

const DEFINITIONS = {
  effective_rate: 'Soma do valor cobrado ÷ soma do valor-base (bruto da transação), só das cobranças com valor-base conhecido na mesma moeda.',
  contracted_rate: 'Soma do valor esperado ÷ soma do valor-base, só das cobranças auditadas cujo valor esperado veio de cláusula contratual validada por humano.',
  contracted_effective_rate: 'Taxa efetiva do mesmo subconjunto usado na taxa contratada: é esta que se compara com a contratada.',
  no_basis: 'Cobranças auditadas sem base documental localizada. Não são cobranças indevidas: falta localizar a base.',
  not_audited: 'Cobranças que ainda não passaram por nenhuma auditoria. Execute uma auditoria para o período.',
};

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

function analysis(data: FeeAnalysisRow[], meta: Partial<FeeAnalysis['meta']> = {}): FeeAnalysis {
  return {
    data,
    meta: {
      group_by: 'provider',
      date_from: null,
      date_to: null,
      timezone: 'America/Sao_Paulo',
      generated_at: '2026-03-31T12:00:00Z',
      truncated: false,
      definitions: DEFINITIONS,
      ...meta,
    },
  };
}

describe('Fees · análise de taxas', () => {
  let fixture: ComponentFixture<Fees>;
  let http: HttpTestingController;
  let router: Router;

  async function setup(permissions: string[] = ALL, url = '/'): Promise<void> {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    await router.navigateByUrl(url);
    fixture = TestBed.createComponent(Fees);
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const request = (): TestRequest => http.expectOne((r) => r.url === URL);
  const options = (): TestRequest => http.expectOne((r) => r.url === `${API_BASE_URL}/dashboard/filters`);
  const bodyRows = (): HTMLTableRowElement[] => [...el().querySelectorAll<HTMLTableRowElement>('tbody tr')];
  const cell = (row: Element, name: string): string => (row.querySelector(`[data-cell="${name}"]`)?.textContent ?? '').replace(/\s+/g, ' ').trim();

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function answer(result: FeeAnalysis): Promise<void> {
    options().flush({ clients: [{ id: 'c1', name: 'Cliente de Teste' }], companies: [], accounts: [], currencies: ['BRL', 'USD'] });
    request().flush(result);
    await settle();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  it('sem fees.read: avisa e não chama a API', async () => {
    await setup([]);
    expect(text()).toContain('Sem permissão');
    http.expectNone(() => true);
  });

  it('carregando: esqueleto enquanto a resposta não chega', async () => {
    await setup();
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    await answer(analysis([]));
  });

  it('vazio: explica a ausência, sem número inventado; a legenda do servidor aparece', async () => {
    await setup();
    await answer(analysis([]));
    expect(text()).toContain('Nenhuma cobrança de taxa');
    expect(el().querySelector('table')).toBeNull();
    expect(text()).not.toContain('0,00');
    expect(el().querySelector('[data-test="definitions"]')?.textContent).toContain('Não são cobranças indevidas: falta localizar a base.');
  });

  it('erro: mostra o detalhe do backend e deixa tentar de novo', async () => {
    await setup();
    options().flush({}, { status: 500, statusText: 'x' });
    request().flush({ status: 500, title: 'Falha no servidor', detail: 'Análise indisponível agora.' }, { status: 500, statusText: 'x' });
    await settle();
    expect(text()).toContain('Análise indisponível agora.');
    const retry = [...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Tentar de novo')) as HTMLButtonElement;
    retry.click();
    fixture.detectChanges();
    request().flush(analysis([feeRow()]));
    await settle();
    expect(bodyRows()).toHaveLength(1);
  });

  it('fora do escopo (404) é tratado como erro exibido, sem quebrar a tela', async () => {
    await setup(ALL, '/?client_id=fora');
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    request().flush({ status: 404, title: 'Não encontrado', detail: 'O registro não existe ou está fora do seu escopo.' }, { status: 404, statusText: 'x' });
    await settle();
    expect(text()).toContain('O registro não existe ou está fora do seu escopo.');
    expect(el().querySelector('table')).toBeNull();
  });

  it('uma linha por grupo e moeda; nenhuma linha de total e nenhuma soma entre moedas', async () => {
    await setup();
    await answer(
      analysis([
        feeRow({ currency: 'BRL', charged_amount: '1000.000000', base_amount: '40000.000000' }),
        feeRow({ currency: 'USD', charged_amount: '50.000000', base_amount: '2000.000000', contracted_difference_amount: '7.000000', financial_impact: '7.000000' }),
      ]),
    );
    const rows = bodyRows();
    expect(rows).toHaveLength(2);
    expect(rows.map((row) => row.getAttribute('data-currency'))).toEqual(['BRL', 'USD']);
    expect(cell(rows[0], 'group')).toBe('acquirer_x');
    expect(cell(rows[0], 'charged_amount')).toBe('1.000,00');
    expect(cell(rows[1], 'charged_amount')).toBe('50,00');
    expect(cell(rows[0], 'fee_count')).toBe('10');
    expect(cell(rows[0], 'effective_rate')).toBe('2,50%');
    expect(cell(rows[0], 'contracted_effective_rate')).toBe('2,50%');
    expect(cell(rows[0], 'contracted_rate')).toBe('2,00%');
    expect(cell(rows[0], 'contracted_difference_amount')).toContain('+50,00');
    expect(cell(rows[1], 'contracted_difference_amount')).toContain('+7,00');
    expect(cell(rows[0], 'financial_impact')).toContain('50,00');
    expect(cell(rows[0], 'contracted_status')).toContain('Comparação completa');
    // BRL 1000 + USD 50, bases 40000 + 2000, diferenças 50 + 7: nenhuma soma aparece.
    expect(text()).not.toContain('1.050,00');
    expect(text()).not.toContain('42.000,00');
    expect(text()).not.toContain('57,00');
    expect(el().querySelector('tfoot')).toBeNull();
    expect(text()).not.toMatch(/subtotal de|total geral/i);
    expect([...el().querySelectorAll('tbody th, tbody td')].some((c) => /^\s*(sub)?tota(l|is)\b/i.test(c.textContent ?? ''))).toBe(false);
    expect(el().querySelector('[data-test="no-total"]')?.textContent).toContain('nunca são somados');
    expect(el().querySelector('[data-test="no-total"]')?.textContent).toContain('BRL, USD');
  });

  it('null aparece como travessão com explicação, nunca como 0', async () => {
    await setup();
    await answer(
      analysis([
        feeRow({
          base_count: 0,
          base_amount: null,
          effective_rate: null,
          contracted_count: 0,
          contracted_base_amount: null,
          contracted_charged_amount: null,
          contracted_expected_amount: null,
          contracted_difference_amount: null,
          contracted_effective_rate: null,
          contracted_rate: null,
          not_audited_count: 10,
          not_audited_charged_amount: '250.000000',
          divergence_count: 0,
          financial_impact: null,
          contracted_status: 'not_audited',
          contracted_status_reason: 'Nenhuma cobrança do grupo foi auditada ainda.',
        }),
      ]),
    );
    const [row] = bodyRows();
    for (const name of ['effective_rate', 'contracted_effective_rate', 'contracted_rate']) {
      expect(cell(row, name)).toBe('—');
      const mark = row.querySelector(`[data-cell="${name}"] .absent`) as HTMLElement;
      expect(mark.getAttribute('title')).toBeTruthy();
    }
    expect(row.querySelector('[data-cell="effective_rate"] .absent')?.getAttribute('title')).toContain('valor-base');
    expect(row.querySelector('[data-cell="contracted_rate"] .absent')?.getAttribute('title')).toBe('Nenhuma cobrança do grupo foi auditada ainda.');
    expect(cell(row, 'base_amount')).toContain('—');
    expect(cell(row, 'contracted_difference_amount')).toContain('—');
    expect(cell(row, 'financial_impact')).toContain('—');
    for (const name of ['effective_rate', 'contracted_effective_rate', 'contracted_rate', 'base_amount', 'contracted_difference_amount', 'financial_impact']) {
      expect(cell(row, name)).not.toContain('0,00');
      expect(cell(row, name)).not.toContain('0%');
    }
    expect(cell(row, 'contracted_status')).toContain('Não auditado');
    expect(cell(row, 'contracted_status')).toContain('Nenhuma cobrança do grupo foi auditada ainda.');
    expect(row.querySelector('[data-cell="not_audited"] .mono')?.textContent).toBe('10');
    expect(row.querySelector('[data-cell="not_audited"] hx-money')?.textContent?.trim()).toBe('250,00');
  });

  it('cada contracted_status aparece com o rótulo certo e o motivo do servidor', async () => {
    await setup();
    await answer(
      analysis([
        feeRow({ group_key: 'a', group_label: 'a', contracted_status: 'complete' }),
        feeRow({ group_key: 'b', group_label: 'b', contracted_status: 'partial', contracted_status_reason: 'Só parte das cobranças do grupo tem taxa contratada validada; a comparação cobre apenas essa parte.' }),
        feeRow({ group_key: 'c', group_label: 'c', contracted_status: 'not_audited', contracted_status_reason: 'Nenhuma cobrança do grupo foi auditada ainda.' }),
        feeRow({ group_key: 'd', group_label: 'd', contracted_status: 'no_documentary_basis', contracted_status_reason: 'Sem base documental localizada: não há contrato, tabela de taxas ou cláusula validada para estas cobranças.' }),
        feeRow({ group_key: 'e', group_label: 'e', contracted_status: 'unavailable', contracted_status_reason: 'Há base para o valor esperado, mas não é cláusula contratual validada por humano.' }),
      ]),
    );
    const labels = bodyRows().map((row) => cell(row, 'contracted_status'));
    expect(labels[0]).toBe('Comparação completa');
    expect(labels[1]).toContain('Comparação parcial');
    expect(labels[1]).toContain('Só parte das cobranças');
    expect(labels[2]).toContain('Não auditado');
    expect(labels[3]).toContain('Sem base documental');
    expect(labels[4]).toContain('Comparação indisponível');
    expect(labels[4]).toContain('não é cláusula contratual validada por humano');
  });

  it('sem base documental: aparece como tal, em coluna própria — nunca como indevida nem como taxa contratada 0', async () => {
    await setup();
    await answer(
      analysis([
        feeRow({
          contracted_count: 0,
          contracted_base_amount: null,
          contracted_charged_amount: null,
          contracted_expected_amount: null,
          contracted_difference_amount: null,
          contracted_effective_rate: null,
          contracted_rate: null,
          no_basis_count: 10,
          no_basis_charged_amount: '250.000000',
          divergence_count: 0,
          financial_impact: null,
          contracted_status: 'no_documentary_basis',
          contracted_status_reason: 'Sem base documental localizada: não há contrato, tabela de taxas ou cláusula validada para estas cobranças.',
        }),
      ]),
    );
    const [row] = bodyRows();
    expect(row.getAttribute('data-status')).toBe('no_documentary_basis');
    expect(cell(row, 'contracted_status')).toContain('Sem base documental');
    expect(row.querySelector('[data-cell="no_basis"] .mono')?.textContent).toBe('10');
    expect(row.querySelector('[data-cell="no_basis"] hx-money')?.textContent?.trim()).toBe('250,00');
    expect(cell(row, 'contracted_rate')).toBe('—');
    expect(cell(row, 'contracted_difference_amount')).not.toContain('0,00');
    expect(cell(row, 'financial_impact')).toContain('—');
    // Na linha, nada chama a cobrança de indevida ou irregular.
    expect((row.textContent ?? '').toLowerCase()).not.toContain('indevid');
    expect((row.textContent ?? '').toLowerCase()).not.toContain('irregular');
    // A tela explica o que o termo significa.
    expect(text()).toContain('não é cobrança indevida nem taxa contratada zero');
  });

  it('meta.truncated vira aviso; meta.definitions vira legenda', async () => {
    await setup();
    await answer(analysis([feeRow()], { truncated: true }));
    expect(el().querySelector('[data-test="truncated"]')?.textContent).toContain('truncado');
    const legend = el().querySelector('[data-test="definitions"]')?.textContent ?? '';
    expect(legend).toContain('Taxa efetiva do subconjunto contratado');
    expect(legend).toContain(DEFINITIONS.contracted_effective_rate);
    expect(legend).toContain(DEFINITIONS.not_audited);
  });

  it('sem truncamento não há aviso', async () => {
    await setup();
    await answer(analysis([feeRow()]));
    expect(el().querySelector('[data-test="truncated"]')).toBeNull();
  });

  it('query string → query da API: filtros e agrupamento', async () => {
    await setup(
      ALL,
      '/?client_id=c1&company_id=e1&financial_account_id=a1&provider_key=acquirer_x&fee_type=mdr&date_from=2026-03-01&date_to=2026-03-31&group_by=month',
    );
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    const req = request();
    const params = req.request.params;
    expect(params.keys().sort()).toEqual(['client_id', 'company_id', 'date_from', 'date_to', 'fee_type', 'financial_account_id', 'group_by', 'provider_key']);
    expect(params.get('client_id')).toBe('c1');
    expect(params.get('company_id')).toBe('e1');
    expect(params.get('financial_account_id')).toBe('a1');
    expect(params.get('provider_key')).toBe('acquirer_x');
    expect(params.get('fee_type')).toBe('mdr');
    expect(params.get('date_from')).toBe('2026-03-01');
    expect(params.get('date_to')).toBe('2026-03-31');
    expect(params.get('group_by')).toBe('month');
    req.flush(analysis([feeRow({ group_key: '2026-03-01', group_label: null })], { group_by: 'month' }));
    await settle();
    expect(cell(bodyRows()[0], 'group')).toBe('mar/2026');
  });

  it('sem filtros a query leva só o agrupamento padrão (provider)', async () => {
    await setup();
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    const req = request();
    expect(req.request.params.keys()).toEqual(['group_by']);
    expect(req.request.params.get('group_by')).toBe('provider');
    req.flush(analysis([]));
    await settle();
  });

  it('trocar o agrupamento escreve na URL e refaz a consulta com o novo group_by', async () => {
    await setup();
    await answer(analysis([feeRow()]));
    (fixture.componentInstance as unknown as { filters: { set(patch: Record<string, string>): void } }).filters.set({ group_by: 'fee_type' });
    await vi.waitFor(() => expect(router.url).toContain('group_by=fee_type'));
    fixture.detectChanges();
    const req = request();
    expect(req.request.params.get('group_by')).toBe('fee_type');
    req.flush(analysis([feeRow({ group_key: 'mdr', group_label: 'mdr' })], { group_by: 'fee_type' }));
    await settle();
    expect(cell(bodyRows()[0], 'group')).toBe('MDR');
    const link = el().querySelector('[data-test="audit-link"]') as HTMLAnchorElement;
    expect(link.getAttribute('href')).toBe('/auditorias?fee_type=mdr');
  });

  it('link para os achados só existe quando o recorte é reproduzível e há audits.read', async () => {
    await setup();
    await answer(analysis([feeRow()]));
    // Agrupado por provedor: a lista de achados não filtra por provedor.
    expect(el().querySelector('[data-test="audit-link"]')).toBeNull();
    fixture.destroy();
    TestBed.resetTestingModule();

    await setup(['fees.read'], '/?group_by=fee_type');
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    request().flush(analysis([feeRow({ group_key: 'mdr', group_label: 'mdr' })], { group_by: 'fee_type' }));
    await settle();
    expect(bodyRows()).toHaveLength(1);
    expect(el().querySelector('[data-test="audit-link"]')).toBeNull();
  });
});
