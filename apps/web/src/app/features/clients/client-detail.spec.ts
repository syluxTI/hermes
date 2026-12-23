import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { ClientDetail } from './client-detail';
import { ClientOverview } from './client.models';

const OVERVIEW_URL = `${API_BASE_URL}/clients/c1/overview`;

function overview(patch: Partial<ClientOverview> = {}): ClientOverview {
  return {
    client: {
      id: 'c1',
      legal_name: 'Padaria Aurora Ltda',
      trade_name: null,
      tax_id: '11222333000181',
      status: 'active',
      onboarded_at: null,
      contacts: [],
      notes: null,
      created_at: '2026-12-01T12:00:00Z',
      updated_at: '2026-12-01T12:00:00Z',
    },
    companies: { total: 0, by_status: [] },
    financial_accounts: { total: 0, by_kind: [] },
    ingestions: { total: 0, by_status: [] },
    transactions: { count: 0, first_occurred_at: null, last_occurred_at: null, totals: [] },
    movements: { count: 0, first_occurred_at: null, last_occurred_at: null, totals: [] },
    ...patch,
  };
}

describe('ClientDetail · estados', () => {
  let fixture: ComponentFixture<ClientDetail>;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])] });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ClientDetail);
    fixture.componentRef.setInput('id', 'c1');
    fixture.detectChanges();
  });

  afterEach(() => http.verify());

  async function settle(): Promise<string> {
    await fixture.whenStable();
    fixture.detectChanges();
    return (fixture.nativeElement as HTMLElement).textContent ?? '';
  }

  it('404 tem estado próprio e não revela se o cliente existe', async () => {
    http.expectOne(OVERVIEW_URL).flush(
      { type: 'x', title: 'Recurso não encontrado', status: 404, detail: 'Cliente inexistente' },
      { status: 404, statusText: 'Not Found' },
    );
    const text = await settle();
    expect(text).toContain('Cliente não encontrado');
    expect(text).toContain('não existe ou está fora da sua carteira');
    expect(text).not.toContain('Tentar de novo');
  });

  it('falha do servidor mostra erro com nova tentativa', async () => {
    http.expectOne(OVERVIEW_URL).flush({ title: 'Erro interno', status: 500 }, { status: 500, statusText: 'Erro' });
    const text = await settle();
    expect(text).toContain('Tentar de novo');
    expect(text).not.toContain('Cliente não encontrado');
    (fixture.nativeElement as HTMLElement).querySelector<HTMLButtonElement>('hx-error button')?.click();
    fixture.detectChanges();
    http.expectOne(OVERVIEW_URL).flush(overview());
    expect(await settle()).toContain('Padaria Aurora Ltda');
  });

  it('cliente sem dados mostra estados vazios, sem inventar total', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const text = await settle();
    expect(text).toContain('Nenhum contato');
    expect(text).toContain('Nenhuma conta');
    expect(text).toContain('Nenhuma importação');
    expect(text).toContain('Nenhuma transação');
    expect(text).toContain('Nenhuma movimentação');
    // Sem transações não existe total monetário na tela.
    expect((fixture.nativeElement as HTMLElement).querySelectorAll('hx-money')).toHaveLength(0);
  });

  it('sem permissão, a dimensão aparece com o motivo verdadeiro e sem link morto', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const text = await settle();
    const list = (fixture.nativeElement as HTMLElement).querySelector('[data-test="dimensions"]');
    expect(list?.querySelectorAll('li')).toHaveLength(6);
    expect(list?.querySelectorAll('a')).toHaveLength(0);
    expect(list?.textContent).toContain('Seu papel não tem a permissão audits.read.');
    expect(text).not.toContain('indisponível não é zero');
    expect(text).not.toContain('dependem de fases ainda não entregues');
    expect(text).not.toMatch(/Fase \d/);
  });

  it('totais aparecem linha a linha, por moeda, sentido e situação, sem número único', async () => {
    http.expectOne(OVERVIEW_URL).flush(
      overview({
        transactions: {
          count: 6,
          first_occurred_at: '2026-11-01T12:00:00Z',
          last_occurred_at: '2026-12-01T12:00:00Z',
          totals: [
            { currency: 'BRL', direction: 'inflow', status: 'pending', count: 2, gross_amount: '100.500000' },
            { currency: 'BRL', direction: 'inflow', status: 'settled', count: 3, gross_amount: '900.000000' },
            { currency: 'USD', direction: 'inflow', status: 'settled', count: 1, gross_amount: '10.000000' },
          ],
        },
      }),
    );
    const text = await settle();
    const amounts = Array.from((fixture.nativeElement as HTMLElement).querySelectorAll('hx-money')).map((el) =>
      (el.textContent ?? '').replace(/\s+/g, ' ').trim(),
    );
    expect(amounts).toHaveLength(3);
    expect(amounts[0]).toContain('100,50');
    expect(amounts[1]).toContain('900,00');
    expect(amounts[2]).toContain('10,00');
    // Nenhuma soma entre linhas: nem BRL pendente + liquidada, nem BRL + USD.
    expect(text).not.toContain('1.000,50');
    expect(text).not.toContain('1.010,50');
    expect(text).toContain('Pendente');
    expect(text).toContain('Liquidada');
  });
});

describe('ClientDetail · outras dimensões', () => {
  let fixture: ComponentFixture<ClientDetail>;
  let http: HttpTestingController;

  const PERMISSIONS = [
    'clients.read',
    'integrations.read',
    'audits.read',
    'leakage.read',
    'contracts.read',
    'documents.read',
  ];

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        {
          provide: AuthService,
          useValue: {
            principal: signal({ permissions: PERMISSIONS }),
            can: (permission: string) => PERMISSIONS.includes(permission),
          },
        },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ClientDetail);
    fixture.componentRef.setInput('id', 'c1');
    fixture.detectChanges();
  });

  afterEach(() => http.verify());

  async function settle(): Promise<HTMLElement> {
    await fixture.whenStable();
    fixture.detectChanges();
    return fixture.nativeElement as HTMLElement;
  }

  it('cada dimensão vira atalho para a tela real, recortada por este cliente', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const host = await settle();
    const links = Array.from(host.querySelectorAll<HTMLAnchorElement>('[data-test="dimensions"] a'));
    expect(links.map((link) => link.getAttribute('href'))).toEqual([
      '/integracoes?client_id=c1',
      '/auditorias?client_id=c1',
      '/auditorias?client_id=c1',
      '/vazamento?client_id=c1&stage=recovered',
      '/contratos?client_id=c1',
      '/documentos?client_id=c1',
    ]);
    expect(links.every((link) => link.tabIndex >= 0)).toBe(true);
  });

  it('o painel não exibe contagem nenhuma: nem número, nem zero, nem travessão', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const host = await settle();
    const panel = host.querySelector('[data-test="dimensions"]');
    expect(panel?.textContent ?? '').not.toMatch(/[0-9—]/);
    expect(panel?.querySelectorAll('.mono, .figure')).toHaveLength(0);
  });

  it('a dimensão cujo recorte por cliente é parcial diz o limite real', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const host = await settle();
    const occurrences = Array.from(host.querySelectorAll('[data-test="dimensions"] li')).find((li) =>
      (li.textContent ?? '').includes('Ocorrências'),
    );
    expect(occurrences?.textContent).toContain('escolha uma auditoria');
    expect(occurrences?.textContent).not.toContain('não entregue');
  });
});
