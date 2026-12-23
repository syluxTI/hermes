import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { IntegrationsApi } from './integrations.api';
import { BASE } from './integrations.testing';

describe('IntegrationsApi · contrato HTTP da central de integrações', () => {
  let api: IntegrationsApi;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    api = TestBed.inject(IntegrationsApi);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  it('GET /integrations/catalog', () => {
    api.catalog().subscribe();
    const req = http.expectOne(`${BASE}/catalog`);
    expect(req.request.method).toBe('GET');
    req.flush({ data: [] });
  });

  it('GET /integrations com filtros, limite e cursor; vazios não vão na query', () => {
    api.list({ provider_key: 'asaas', status: 'connected', company_id: '', client_id: 'cli' }, 'cur').subscribe();
    const req = http.expectOne((r) => r.url === BASE);
    expect(req.request.method).toBe('GET');
    expect(req.request.params.keys().sort()).toEqual(['client_id', 'cursor', 'limit', 'provider_key', 'status']);
    expect(req.request.params.get('provider_key')).toBe('asaas');
    expect(req.request.params.get('status')).toBe('connected');
    expect(req.request.params.get('cursor')).toBe('cur');
    expect(req.request.params.get('limit')).toBe('50');
    req.flush({ data: [], page: { has_more: false } });

    api.list({}, null).subscribe();
    const first = http.expectOne((r) => r.url === BASE);
    expect(first.request.params.keys()).toEqual(['limit']);
    first.flush({ data: [] });
  });

  it('POST /integrations com empresa, provedor e opções', () => {
    api.create({ company_id: 'e1', provider_key: 'asaas', display_name: 'Asaas da matriz', settings: { environment: 'sandbox' } }).subscribe();
    const req = http.expectOne(BASE);
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({
      company_id: 'e1',
      provider_key: 'asaas',
      display_name: 'Asaas da matriz',
      settings: { environment: 'sandbox' },
    });
    req.flush({}, { status: 201, statusText: 'Created' });
  });

  it('GET, PATCH e DELETE /integrations/{id}', () => {
    api.get('c1').subscribe();
    expect(http.expectOne(`${BASE}/c1`).request.method).toBe('GET');

    api.update('c1', { display_name: 'Novo nome', clear_sync_interval: true }).subscribe();
    const patch = http.expectOne(`${BASE}/c1`);
    expect(patch.request.method).toBe('PATCH');
    expect(patch.request.body).toEqual({ display_name: 'Novo nome', clear_sync_interval: true });

    let removed = false;
    api.remove('c1').subscribe(() => (removed = true));
    const del = http.expectOne(`${BASE}/c1`);
    expect(del.request.method).toBe('DELETE');
    del.flush(null, { status: 204, statusText: 'No Content' });
    expect(removed).toBe(true);
  });

  it('PUT /integrations/{id}/credentials/{kind} com { values }', () => {
    api.setCredential('c1', 'api_key', { api_key: 'segredo-de-teste-0000000000' }).subscribe();
    const req = http.expectOne(`${BASE}/c1/credentials/api_key`);
    expect(req.request.method).toBe('PUT');
    expect(req.request.body).toEqual({ values: { api_key: 'segredo-de-teste-0000000000' } });
    req.flush({});
  });

  it('DELETE /integrations/{id}/credentials/webhook_secret', () => {
    api.revokeWebhookSecret('c1').subscribe();
    const req = http.expectOne(`${BASE}/c1/credentials/webhook_secret`);
    expect(req.request.method).toBe('DELETE');
    req.flush({});
  });

  it('OAuth: POST authorize com redirect_uri e POST oauth/complete com state e code', () => {
    api.authorize('c1', 'https://hermes.exemplo.com.br/integracoes').subscribe();
    const authorize = http.expectOne(`${BASE}/c1/authorize`);
    expect(authorize.request.method).toBe('POST');
    expect(authorize.request.body).toEqual({ redirect_uri: 'https://hermes.exemplo.com.br/integracoes' });
    authorize.flush({ authorization_url: 'https://provedor.exemplo/authorize', expires_at: '2026-12-22T12:10:00Z' });

    api.completeOAuth('estado', 'codigo').subscribe();
    const complete = http.expectOne(`${BASE}/oauth/complete`);
    expect(complete.request.method).toBe('POST');
    expect(complete.request.body).toEqual({ state: 'estado', code: 'codigo' });
    complete.flush({});
  });

  it('POST /integrations/{id}/test-connection', () => {
    api.test('c1').subscribe();
    const req = http.expectOne(`${BASE}/c1/test-connection`);
    expect(req.request.method).toBe('POST');
    req.flush({});
  });

  it('PUT /integrations/{id}/account vincula e, com null, desvincula', () => {
    api.setAccount('c1', 'acc-1').subscribe();
    const link = http.expectOne(`${BASE}/c1/account`);
    expect(link.request.method).toBe('PUT');
    expect(link.request.body).toEqual({ financial_account_id: 'acc-1' });
    link.flush({});

    api.setAccount('c1', null).subscribe();
    const unlink = http.expectOne(`${BASE}/c1/account`);
    expect(unlink.request.body).toEqual({ financial_account_id: null });
    unlink.flush({});
  });

  it('POST /integrations/{id}/sync: "from" só vai quando informado', () => {
    api.sync('c1', 'incremental').subscribe();
    const incremental = http.expectOne(`${BASE}/c1/sync`);
    expect(incremental.request.method).toBe('POST');
    expect(incremental.request.body).toEqual({ mode: 'incremental' });
    incremental.flush({}, { status: 202, statusText: 'Accepted' });

    api.sync('c1', 'full', '2026-01-15').subscribe();
    const full = http.expectOne(`${BASE}/c1/sync`);
    expect(full.request.body).toEqual({ mode: 'full', from: '2026-01-15' });
    full.flush({}, { status: 202, statusText: 'Accepted' });

    api.sync('c1', 'full', '').subscribe();
    const open = http.expectOne(`${BASE}/c1/sync`);
    expect(open.request.body).toEqual({ mode: 'full' });
    open.flush({}, { status: 202, statusText: 'Accepted' });
  });

  it('GET syncs, records e webhook-events com filtros e cursor', () => {
    api.syncs('c1', 'cur').subscribe();
    const syncs = http.expectOne((r) => r.url === `${BASE}/c1/syncs`);
    expect(syncs.request.params.get('cursor')).toBe('cur');
    expect(syncs.request.params.get('limit')).toBe('20');
    syncs.flush({ data: [] });

    api.records('c1', { integration_sync_id: 's1', status: 'rejected' }, null).subscribe();
    const records = http.expectOne((r) => r.url === `${BASE}/c1/records`);
    expect(records.request.params.keys().sort()).toEqual(['integration_sync_id', 'limit', 'status']);
    expect(records.request.params.get('integration_sync_id')).toBe('s1');
    expect(records.request.params.get('status')).toBe('rejected');
    records.flush({ data: [] });

    api.records('c1', { webhook_event_id: 'w1', status: '' }, null).subscribe();
    const byEvent = http.expectOne((r) => r.url === `${BASE}/c1/records`);
    expect(byEvent.request.params.keys().sort()).toEqual(['limit', 'webhook_event_id']);
    byEvent.flush({ data: [] });

    api.webhookEvents('c1', { status: 'rejected' }, null).subscribe();
    const events = http.expectOne((r) => r.url === `${BASE}/c1/webhook-events`);
    expect(events.request.params.get('status')).toBe('rejected');
    events.flush({ data: [] });

    api.webhookEvent('c1', 'w1').subscribe();
    const event = http.expectOne(`${BASE}/c1/webhook-events/w1`);
    expect(event.request.method).toBe('GET');
    event.flush({});
  });

  it('ciclo de vida: disconnect (motivo opcional), suspend (motivo) e resume', () => {
    api.disconnect('c1').subscribe();
    const plain = http.expectOne(`${BASE}/c1/disconnect`);
    expect(plain.request.method).toBe('POST');
    expect(plain.request.body).toEqual({});
    plain.flush({});

    api.disconnect('c1', '  troca de provedor ').subscribe();
    const reasoned = http.expectOne(`${BASE}/c1/disconnect`);
    expect(reasoned.request.body).toEqual({ reason: 'troca de provedor' });
    reasoned.flush({});

    api.suspend('c1', ' custo ').subscribe();
    const suspend = http.expectOne(`${BASE}/c1/suspend`);
    expect(suspend.request.method).toBe('POST');
    expect(suspend.request.body).toEqual({ reason: 'custo' });
    suspend.flush({});

    api.resume('c1').subscribe();
    const resume = http.expectOne(`${BASE}/c1/resume`);
    expect(resume.request.method).toBe('POST');
    resume.flush({});
  });

  it('cadastros de apoio: empresas e contas da empresa', () => {
    api.companies().subscribe();
    const companies = http.expectOne((r) => r.url === `${API_BASE_URL}/companies`);
    expect(companies.request.params.get('limit')).toBe('200');
    companies.flush({ data: [] });

    api.accounts('e1').subscribe();
    const accounts = http.expectOne((r) => r.url === `${API_BASE_URL}/financial-accounts`);
    expect(accounts.request.params.get('company_id')).toBe('e1');
    accounts.flush({ data: [] });
  });
});
