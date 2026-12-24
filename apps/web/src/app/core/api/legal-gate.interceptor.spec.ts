import { HttpClient, provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { LegalService } from '../legal/legal.service';
import { ToastService } from '../../ui/toast';
import { API_BASE_URL } from './api.config';
import { LEGAL_ACCEPTANCE_REQUIRED, LEGAL_GATE_ROUTE, apiErrorInterceptor } from './error.interceptor';

const problem = (code: string, detail: string) => ({
  type: `https://hermes.sylux.com/errors/${code}`,
  title: 'Sem permissão',
  status: 403,
  detail,
});

const forbidden = { status: 403, statusText: 'Forbidden' };

describe('apiErrorInterceptor · aceite legal pendente', () => {
  let client: HttpClient;
  let http: HttpTestingController;
  let toast: ToastService;
  let legal: LegalService;
  let navigate: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([apiErrorInterceptor])),
        provideHttpClientTesting(),
        provideRouter([]),
      ],
    });
    client = TestBed.inject(HttpClient);
    http = TestBed.inject(HttpTestingController);
    toast = TestBed.inject(ToastService);
    legal = TestBed.inject(LegalService);
    navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  });

  afterEach(() => {
    http.verify();
    vi.restoreAllMocks();
  });

  const messages = (): string[] => toast.toasts().map((item) => item.message);

  it('expõe o código do problema lido de type', () => {
    expect(LEGAL_ACCEPTANCE_REQUIRED).toBe('legal_acceptance_required');
    expect(LEGAL_GATE_ROUTE).toBe('/aceite-legal');
  });

  it('trata o 403 comum como falta de permissão, sem desviar a navegação', () => {
    let status = 0;
    client.post(`${API_BASE_URL}/transactions`, {}).subscribe({ error: (e) => (status = e.status) });
    http.expectOne(`${API_BASE_URL}/transactions`).flush(problem('forbidden', 'Seu papel não permite.'), forbidden);

    expect(status).toBe(403);
    expect(messages()).toEqual(['Sem permissão. Seu papel não permite.']);
    expect(navigate).not.toHaveBeenCalled();
  });

  it('leva ao passo de aceite quando o backend recusa a escrita por aceite pendente', () => {
    legal.setPending([]);
    let status = 0;
    client.post(`${API_BASE_URL}/clients`, {}).subscribe({ error: (e) => (status = e.status) });

    http
      .expectOne(`${API_BASE_URL}/clients`)
      .flush(
        problem(LEGAL_ACCEPTANCE_REQUIRED, 'Há versão nova dos documentos legais aguardando o seu aceite.'),
        forbidden,
      );

    expect(status).toBe(403);
    expect(navigate).toHaveBeenCalledWith([LEGAL_GATE_ROUTE]);
    expect(messages()).toEqual(['Há versão nova dos documentos legais aguardando o seu aceite.']);
  });

  it('invalida o que sabia sobre pendências para recarregá-las no passo de aceite', async () => {
    legal.setPending([]);
    expect(legal.hasPendingAcceptance()).toBe(false);

    client.put(`${API_BASE_URL}/clients/1`, {}).subscribe({ error: () => undefined });
    http
      .expectOne(`${API_BASE_URL}/clients/1`)
      .flush(problem(LEGAL_ACCEPTANCE_REQUIRED, 'Aceite pendente.'), forbidden);

    const reread = legal.ensurePending();
    const reload = http.expectOne(`${API_BASE_URL}/legal/acceptances/me`);
    expect(reload.request.method).toBe('GET');
    reload.flush({ pending: [], accepted: [] });

    expect(await reread).toEqual([]);
  });
});
