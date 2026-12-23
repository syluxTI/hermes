import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AccountDetail } from './account-detail';
import { Account, BalanceHistory } from './account.models';

const ACCOUNT_URL = `${API_BASE_URL}/financial-accounts/a1`;
const HISTORY_URL = `${ACCOUNT_URL}/balance-history?granularity=day`;

const account: Account = {
  id: 'a1',
  client_id: 'c1',
  company_id: 'e1',
  company_name: 'Aurora Matriz Ltda',
  kind: 'bank_account',
  display_name: 'Conta movimento',
  institution_name: 'Banco Exemplo',
  institution_code: null,
  branch: null,
  account_number_masked: '****5678',
  currency: 'BRL',
  opening_balance: null,
  opening_balance_date: null,
  status: 'active',
  integration_id: null,
  created_at: '2026-12-01T12:00:00Z',
  updated_at: '2026-12-01T12:00:00Z',
};

function history(status: string, reason: string, points: [string, string][] = []): BalanceHistory {
  return {
    data: points.map(([date, balance]) => ({ date, balance, currency: 'BRL', source: status === 'computed' ? 'computed' : 'movement', as_of: null })),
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

describe('AccountDetail · estados', () => {
  let fixture: ComponentFixture<AccountDetail>;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])] });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(AccountDetail);
    fixture.componentRef.setInput('id', 'a1');
    fixture.detectChanges();
  });

  afterEach(() => http.verify());

  async function settle(): Promise<string> {
    await fixture.whenStable();
    fixture.detectChanges();
    return (fixture.nativeElement as HTMLElement).textContent ?? '';
  }

  it('404 tem estado próprio', async () => {
    http.expectOne(ACCOUNT_URL).flush({ status: 404, detail: 'Conta financeira inexistente' }, { status: 404, statusText: 'Not Found' });
    http.expectOne(HISTORY_URL).flush({ status: 404 }, { status: 404, statusText: 'Not Found' });
    const text = await settle();
    expect(text).toContain('Conta não encontrada');
    expect(text).not.toContain('Tentar de novo');
  });

  it('série indisponível mostra o motivo devolvido, sem gráfico; saldo inicial ausente não vira zero', async () => {
    http.expectOne(ACCOUNT_URL).flush(account);
    http.expectOne(HISTORY_URL).flush(history('unavailable', 'Nenhum extrato ou movimentação desta conta informa saldo, e a conta não tem saldo inicial cadastrado.'));
    const text = await settle();
    expect(text).toContain('Saldo indisponível');
    expect(text).toContain('não tem saldo inicial cadastrado');
    expect(text).toContain('nenhum saldo é presumido');
    expect(text).toContain('****5678');
    expect(text).not.toContain('0,00');
    expect((fixture.nativeElement as HTMLElement).querySelector('hx-line-chart')).toBeNull();
  });

  it('série calculada traz aviso visível com o motivo', async () => {
    http.expectOne(ACCOUNT_URL).flush({ ...account, opening_balance: '100.000000', opening_balance_date: '2026-12-01' });
    http.expectOne(HISTORY_URL).flush(
      history('computed', 'A série foi calculada a partir do saldo inicial; só é correta se o extrato estiver completo.', [
        ['2026-12-02', '150.000000'],
        ['2026-12-03', '120.250000'],
      ]),
    );
    const text = await settle();
    expect(text).toContain('Série calculada, não informada.');
    expect(text).toContain('só é correta se o extrato estiver completo');
    expect((fixture.nativeElement as HTMLElement).querySelector('hx-line-chart')).not.toBeNull();
    expect(text).toContain('120,25');
  });

  it('série informada não leva o aviso de série calculada', async () => {
    http.expectOne(ACCOUNT_URL).flush(account);
    http.expectOne(HISTORY_URL).flush(history('informed', 'Série formada apenas por saldos informados.', [['2026-12-02', '150.000000']]));
    const text = await settle();
    expect(text).not.toContain('Série calculada');
    expect(text).toContain('Série formada apenas por saldos informados.');
  });
});
