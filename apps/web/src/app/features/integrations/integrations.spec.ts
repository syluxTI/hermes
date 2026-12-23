import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { Integrations } from './integrations';
import { BrowserLocation } from './integrations.api';
import { BASE, Reply, Served, asaas, button, connection, grant, settle, type } from './integrations.testing';

@Component({ template: 'detalhe' })
class DetailStub {}

const SECRET = '$aact_hmlg_segredo-digitado-no-teste-123456';

const pluggy = asaas({
  key: 'pluggy',
  name: 'Pluggy',
  category: 'Agregador bancário',
  description: 'Agregador de dados bancários.',
  auth_type: '',
  implementation: 'investigated_no_adapter',
  implementation_note: 'Só a investigação documentada existe; nenhum adaptador foi escrito.',
  credentials: [],
  settings: [],
  resources: [],
  capabilities: [{ key: 'accounts', label: 'Contas', supported: false, reason: 'Não há adaptador para este provedor.' }],
  webhook: { supported: false },
  connectable: false,
  status: undefined,
});

const stone = asaas({
  ...pluggy,
  key: 'stone',
  name: 'Stone',
  implementation: 'not_investigated',
  implementation_note: 'Provedor previsto, ainda não investigado.',
});

const company = { id: 'e1', client_id: 'cli1', legal_name: 'Aurora Matriz Ltda', trade_name: null, status: 'active' };

function replies(extra: readonly Reply[] = [], connections = [connection()]): Reply[] {
  return [
    ...extra,
    { method: 'GET', url: `${BASE}/catalog`, body: { data: [asaas(), pluggy, stone] } },
    { method: 'GET', url: BASE, body: { data: connections, page: { has_more: false } } },
    { method: 'GET', url: `${API_BASE_URL}/companies`, body: { data: [company] } },
  ];
}

describe('Integrations · central', () => {
  let http: HttpTestingController;
  const location = { origin: () => 'https://hermes.teste', assign: vi.fn() };

  beforeEach(() => {
    location.assign.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([
          { path: 'integracoes', component: Integrations },
          { path: 'integracoes/:id', component: DetailStub },
        ]),
        { provide: BrowserLocation, useValue: location },
      ],
    });
    http = TestBed.inject(HttpTestingController);
  });

  async function open(url: string, table: readonly Reply[], log: Served[] = []) {
    const harness = await RouterTestingHarness.create(url);
    const text = await settle(harness.fixture, http, table, log);
    return { harness, text, root: harness.fixture.nativeElement as HTMLElement };
  }

  it('catálogo mostra o estado real de cada provedor e a nota de implementação', async () => {
    grant(['integrations.read', 'integrations.connect']);
    const { text, root } = await open('/integracoes', replies());

    expect(text).toContain('Implementado, não validado com credencial real');
    expect(text).toContain('Não foi validado com credencial real do Asaas.');
    expect(text).toContain('Em investigação — sem adaptador');
    expect(text).toContain('Só a investigação documentada existe; nenhum adaptador foi escrito.');
    expect(text).toContain('Indisponível: Provedor previsto, ainda não investigado.');

    // Só o provedor com adaptador pode ser conectado.
    expect(root.querySelectorAll('button[data-action="connect"]')).toHaveLength(1);
    expect(button(root.querySelector('[data-provider="asaas"]')!, 'connect')).not.toBeNull();
    expect(button(root.querySelector('[data-provider="pluggy"]')!, 'connect')).toBeNull();
    expect(root.querySelector('[data-provider="stone"]')!.textContent).toContain('não há adaptador');
  });

  it('capacidade indisponível do catálogo aparece riscada com a razão', async () => {
    grant(['integrations.read']);
    const { root } = await open('/integracoes', replies());
    const card = root.querySelector('[data-provider="asaas"]')!;
    expect(card.querySelector('s')!.textContent).toBe('Taxas por transação');
    expect(card.textContent).toContain('A cobrança traz só o valor líquido.');
  });

  it('sem integrations.connect não há botão Conectar', async () => {
    grant(['integrations.read']);
    const { text, root } = await open('/integracoes', replies());
    expect(root.querySelectorAll('button[data-action="connect"]')).toHaveLength(0);
    expect(text).toContain('Seu papel não permite criar conexões');
  });

  it('lista de conexões: estado em pt-BR, motivo, "nunca" e o último erro real', async () => {
    grant(['integrations.read']);
    const { text, root } = await open(
      '/integracoes',
      replies([], [
        connection({
          status: 'auth_expired',
          status_reason: 'O provedor recusou a credencial.',
          last_error: 'o provedor respondeu HTTP 401',
          last_error_at: '2026-12-21T15:00:00Z',
          last_sync_at: null,
        }),
      ]),
    );
    expect(text).toContain('Asaas da matriz');
    expect(text).toContain('Autorização expirada');
    expect(text).toContain('O provedor recusou a credencial.');
    expect(text).toContain('nunca');
    expect(text).toContain('o provedor respondeu HTTP 401');
    const table = root.querySelector('hx-data-table')!;
    expect(table.querySelector('hx-status')!.textContent).toContain('Autorização expirada');
    expect(table.textContent).not.toContain('Conectada');
  });

  it('filtros da URL vão para a listagem', async () => {
    grant(['integrations.read']);
    const log: Served[] = [];
    await open('/integracoes?provider_key=asaas&status=connected', replies(), log);
    const list = log.find((entry) => entry.url === BASE)!;
    expect(list.query).toContain('provider_key=asaas');
    expect(list.query).toContain('status=connected');
  });

  it('sem conexões, o vazio explica o próximo passo', async () => {
    grant(['integrations.read']);
    const { text } = await open('/integracoes', replies([], []));
    expect(text).toContain('Nenhuma conexão foi criada ainda');
  });

  it('retorno do OAuth (code + state) chama oauth/complete, limpa a URL e abre a conexão', async () => {
    grant(['integrations.read', 'integrations.connect']);
    const log: Served[] = [];
    await open(
      '/integracoes?code=codigo-do-provedor&state=estado-opaco',
      replies([
        {
          method: 'POST',
          url: `${BASE}/oauth/complete`,
          body: { ok: true, status: 'connected', message: 'Comunicação confirmada.', report: null, tested_at: '2026-12-22T12:00:00Z', connection: connection({ id: 'c9' }) },
        },
      ]),
      log,
    );
    const complete = log.filter((entry) => entry.url === `${BASE}/oauth/complete`);
    expect(complete).toHaveLength(1);
    expect(complete[0].body).toEqual({ state: 'estado-opaco', code: 'codigo-do-provedor' });
    expect(TestBed.inject(Router).url).toBe('/integracoes/c9');
  });

  it('retorno do OAuth recusado (409) mostra a mensagem do problema e tira o código da URL', async () => {
    grant(['integrations.read', 'integrations.connect']);
    const { text } = await open(
      '/integracoes?code=velho&state=expirado',
      replies([
        {
          method: 'POST',
          url: `${BASE}/oauth/complete`,
          status: 409,
          body: { type: 'https://hermes/errors/conflict', title: 'Conflito', status: 409, detail: 'A autorização expirou ou já foi usada. Inicie de novo.' },
        },
      ]),
    );
    expect(text).toContain('A autorização não foi concluída.');
    expect(text).toContain('A autorização expirou ou já foi usada. Inicie de novo.');
    expect(TestBed.inject(Router).url).toBe('/integracoes');
  });

  it('sem code + state nenhuma chamada a oauth/complete é feita', async () => {
    grant(['integrations.read']);
    const log: Served[] = [];
    // `serve` falharia com "sem resposta prevista" se a tela chamasse oauth/complete.
    await open('/integracoes?state=so-estado', replies(), log);
    expect(log.some((entry) => entry.url.endsWith('/oauth/complete'))).toBe(false);
  });

  it('assistente: cria a conexão, envia a credencial sem retê-la e mostra o resultado real do teste', async () => {
    grant(['integrations.read', 'integrations.connect']);
    const created = connection({
      status: 'not_configured',
      allowed_actions: ['set_credentials', 'disconnect', 'delete'],
      connected_at: null,
      credentials: connection().credentials!.map((credential) => ({ ...credential, configured: false, fingerprint: null, rotated_at: null })),
    });
    const withKey = connection({ status: 'awaiting_auth', allowed_actions: ['set_credentials', 'test', 'disconnect'], connected_at: null });
    const failed = connection({ status: 'connection_error', allowed_actions: ['set_credentials', 'test', 'disconnect'], connected_at: null });
    const log: Served[] = [];
    const table = replies([
      { method: 'POST', url: BASE, status: 201, body: created },
      { method: 'PUT', url: `${BASE}/c1/credentials/api_key`, body: withKey },
      {
        method: 'POST',
        url: `${BASE}/c1/test-connection`,
        body: { ok: false, status: 'connection_error', message: 'O Asaas recusou a chave: ambiente incompatível.', report: null, tested_at: '2026-12-22T12:00:00Z', connection: failed },
      },
    ]);
    const { harness, root } = await open('/integracoes', table, log);

    button(root, 'connect')!.click();
    await settle(harness.fixture, http, table, log);
    const wizard = root.querySelector('app-integration-connect-wizard') as HTMLElement;
    expect(wizard.textContent).toContain('Conectar Asaas');
    expect(wizard.textContent).toContain('Implementado, não validado com credencial real');

    // Sem empresa nem ambiente o assistente não envia nada.
    wizard.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(harness.fixture, http, table, log);
    expect(log.some((entry) => entry.method === 'POST' && entry.url === BASE)).toBe(false);
    expect(wizard.textContent).toContain('Escolha a empresa.');

    const selects = wizard.querySelectorAll('select');
    selects[0].value = 'e1';
    selects[0].dispatchEvent(new Event('change'));
    selects[1].value = 'sandbox';
    selects[1].dispatchEvent(new Event('change'));
    await settle(harness.fixture, http, table, log);
    wizard.querySelector('form')!.dispatchEvent(new Event('submit'));
    await settle(harness.fixture, http, table, log);
    expect(log.find((entry) => entry.method === 'POST' && entry.url === BASE)!.body).toEqual({
      company_id: 'e1',
      provider_key: 'asaas',
      settings: { environment: 'sandbox' },
    });
    expect(wizard.textContent).toContain('Não configurada');

    const secretInput = wizard.querySelector<HTMLInputElement>('[data-testid="credential-summary"]')!
      .closest('form')!
      .querySelector<HTMLInputElement>('input')!;
    expect(secretInput.type).toBe('password');
    expect(secretInput.getAttribute('autocomplete')).toBe('off');
    type(secretInput, SECRET);
    await settle(harness.fixture, http, table, log);
    secretInput.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(harness.fixture, http, table, log);

    expect(log.find((entry) => entry.method === 'PUT')!.body).toEqual({ values: { api_key: SECRET } });
    expect(root.innerHTML).not.toContain(SECRET);
    expect([...root.querySelectorAll('input')].some((input) => input.value === SECRET)).toBe(false);
    expect(wizard.textContent).toContain('configurada · impressão digital a1b2c3d4e5f6…');
    expect(wizard.textContent).toContain('Aguardando autenticação');

    button(wizard, 'test')!.click();
    await settle(harness.fixture, http, table, log);
    const result = wizard.querySelector('[data-testid="test-result"]')!;
    expect(result.textContent).toContain('O teste de conexão falhou.');
    expect(result.textContent).toContain('O Asaas recusou a chave: ambiente incompatível.');
    expect(wizard.textContent).toContain('Erro de conexão');
    expect(wizard.textContent).not.toContain('Comunicação confirmada');
  });
});
