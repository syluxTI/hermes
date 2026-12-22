import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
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

  it('cliente sem dados mostra estados vazios e dimensões futuras como indisponíveis', async () => {
    http.expectOne(OVERVIEW_URL).flush(overview());
    const text = await settle();
    expect(text).toContain('Nenhum contato');
    expect(text).toContain('Nenhuma conta');
    expect(text).toContain('Nenhuma importação');
    expect(text).toContain('Nenhuma transação');
    expect(text).toContain('Nenhuma movimentação');
    expect(text).toContain('indisponível não é zero');
    expect(text).toContain('Fase 5');
    expect(text).toContain('Fase 8');
    // Sem transações não existe total monetário na tela.
    expect((fixture.nativeElement as HTMLElement).querySelectorAll('hx-money')).toHaveLength(0);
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
