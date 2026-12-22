import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { IntegrationDetail, POLL_INTERVAL_MS } from './integration-detail';
import { BrowserLocation } from './integrations.api';
import { Connection } from './integrations.models';
import { BASE, Reply, Served, asaas, button, connection, grant, settle, syncRun, type, webhookEvent } from './integrations.testing';

const ALL = ['integrations.read', 'integrations.connect', 'integrations.sync'];
const SECRET = '$aact_prod_valor-secreto-digitado-no-teste-987654';

const contaAzul = asaas({
  key: 'contaazul',
  name: 'Conta Azul',
  auth_type: 'oauth2',
  credentials: [
    {
      kind: 'oauth_client',
      label: 'Aplicação OAuth',
      required: true,
      fields: [
        { key: 'client_id', label: 'client_id', secret: false, required: true, min_length: 8 },
        { key: 'client_secret', label: 'client_secret', secret: true, required: true, min_length: 8 },
      ],
    },
  ],
  settings: [],
  webhook: { supported: false },
});

function replies(c: Connection, extra: readonly Reply[] = []): Reply[] {
  return [
    ...extra,
    { method: 'GET', url: `${BASE}/${c.id}`, body: c },
    { method: 'GET', url: `${BASE}/catalog`, body: { data: [asaas(), contaAzul] } },
    { method: 'GET', url: `${BASE}/${c.id}/syncs`, body: { data: [], page: { has_more: false } } },
    { method: 'GET', url: `${BASE}/${c.id}/webhook-events`, body: { data: [], page: { has_more: false } } },
    { method: 'GET', url: `${API_BASE_URL}/financial-accounts`, body: { data: [] } },
  ];
}

describe('IntegrationDetail', () => {
  let fixture: ComponentFixture<IntegrationDetail>;
  let http: HttpTestingController;
  let root: HTMLElement;
  const location = { origin: () => 'https://hermes.teste', assign: vi.fn() };

  beforeEach(() => {
    location.assign.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: BrowserLocation, useValue: location },
      ],
    });
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => vi.useRealTimers());

  async function open(table: readonly Reply[], log: Served[] = [], permissions: readonly string[] = ALL): Promise<string> {
    grant(permissions);
    fixture = TestBed.createComponent(IntegrationDetail);
    fixture.componentRef.setInput('id', 'c1');
    root = fixture.nativeElement as HTMLElement;
    return settle(fixture, http, table, log);
  }

  function confirm(): void {
    root.querySelector<HTMLButtonElement>('hx-confirm button.primary')!.click();
  }

  it('cabeçalho: provedor, empresa, estado, motivo e o aviso permanente de implementação', async () => {
    const text = await open(
      replies(connection({ status: 'connection_error', status_reason: 'Falha de comunicação com o provedor.', external_account: 'Aurora LTDA (12345)' })),
    );
    expect(text).toContain('Asaas da matriz');
    expect(text).toContain('Asaas · Aurora Matriz Ltda');
    expect(text).toContain('Erro de conexão');
    expect(text).toContain('Falha de comunicação com o provedor.');
    expect(text).toContain('Aurora LTDA (12345)');
    const note = root.querySelector('[data-testid="implementation-note"]')!;
    expect(note.textContent).toContain('Implementado, não validado com credencial real');
    expect(note.textContent).toContain('Não foi validado com credencial real do Asaas.');
    expect(text).toContain('Sandbox (testes)');
  });

  it('capacidades: suportadas e indisponíveis, cada indisponível com a razão', async () => {
    await open(replies(connection()));
    const panel = root.querySelector('app-integration-capabilities')!;
    expect([...panel.querySelectorAll('li.supported')].map((li) => li.textContent?.trim())).toEqual(['Cobranças', 'Webhooks', 'Carga histórica']);
    const unavailable = panel.querySelector('li.unavailable')!;
    expect(unavailable.querySelector('s')!.textContent).toBe('Taxas por transação');
    expect(unavailable.querySelector('.reason')!.textContent).toBe('A cobrança traz só o valor líquido.');
  });

  it('recurso indisponível mostra a razão; nunca sincronizado é "nunca"', async () => {
    const text = await open(
      replies(
        connection({
          resources: [
            { resource: 'charges', label: 'Cobranças', available: true, synced_until: null },
            { resource: 'statements', label: 'Extrato', available: false, reason: 'Vincule uma conta financeira para receber o extrato.', synced_until: null },
          ],
        }),
      ),
    );
    expect(text).toContain('Vincule uma conta financeira para receber o extrato.');
    expect(text).toContain('Não será sincronizado');
    expect(text).toContain('nunca');
  });

  it('botões de ação obedecem allowed_actions (conectada)', async () => {
    await open(replies(connection({ allowed_actions: ['set_credentials', 'test', 'sync', 'disconnect', 'suspend'] })));
    expect(button(root, 'suspend')!.disabled).toBe(false);
    expect(button(root, 'disconnect')!.disabled).toBe(false);
    expect(button(root, 'sync')!.disabled).toBe(false);
    expect(button(root, 'test')!.disabled).toBe(false);
    expect(button(root, 'resume')!.disabled).toBe(true);
    expect(button(root, 'delete')!.disabled).toBe(true);
  });

  it('botões de ação obedecem allowed_actions (suspensa)', async () => {
    const text = await open(replies(connection({ status: 'suspended', allowed_actions: ['resume', 'disconnect'] })));
    expect(button(root, 'resume')!.disabled).toBe(false);
    expect(button(root, 'disconnect')!.disabled).toBe(false);
    expect(button(root, 'suspend')!.disabled).toBe(true);
    expect(button(root, 'delete')!.disabled).toBe(true);
    expect(button(root, 'sync')!.disabled).toBe(true);
    expect(button(root, 'test')!.disabled).toBe(true);
    expect(root.querySelector<HTMLButtonElement>('[data-credential="api_key"] button[data-action="set-credential"]')!.disabled).toBe(true);
    expect(text).toContain('O teste não está disponível com a conexão no estado "Suspensa"');
  });

  it('sem integrations.connect e integrations.sync nenhuma ação é oferecida', async () => {
    await open(replies(connection()), [], ['integrations.read']);
    for (const action of ['suspend', 'resume', 'disconnect', 'delete', 'sync', 'test', 'set-credential', 'link-account']) {
      expect(button(root, action), action).toBeNull();
    }
  });

  it('teste de conexão com ok:false mostra a mensagem real e o novo estado', async () => {
    const failed = connection({ status: 'auth_expired', status_reason: 'O provedor recusou a credencial.', allowed_actions: ['set_credentials', 'test', 'disconnect'] });
    const log: Served[] = [];
    const table = replies(connection(), [
      {
        method: 'POST',
        url: `${BASE}/c1/test-connection`,
        body: { ok: false, status: 'auth_expired', message: 'O provedor recusou a credencial (HTTP 401).', report: null, tested_at: '2026-12-22T12:00:00Z', connection: failed },
      },
    ]);
    await open(table, log);
    button(root, 'test')!.click();
    const text = await settle(fixture, http, table, log);

    const result = root.querySelector('[data-testid="test-result"]')!;
    expect(result.textContent).toContain('O teste de conexão falhou.');
    expect(result.textContent).toContain('O provedor recusou a credencial (HTTP 401).');
    expect(result.classList.contains('ok')).toBe(false);
    expect(text).not.toContain('Comunicação confirmada com o provedor.');
    expect(root.querySelector('hx-page-header hx-badge')!.textContent).toContain('Autorização expirada');
    expect(button(root, 'sync')!.disabled).toBe(true);
  });

  it('teste bem-sucedido mostra o relatório devolvido pelo provedor', async () => {
    const table = replies(connection(), [
      {
        method: 'POST',
        url: `${BASE}/c1/test-connection`,
        body: {
          ok: true,
          status: 'connected',
          message: 'Comunicação com o Asaas confirmada.',
          report: { account_label: 'Aurora LTDA', account_id: '12345', detail: 'Consulta aos dados comerciais da conta.' },
          tested_at: '2026-12-22T12:00:00Z',
          connection: connection({ external_account: 'Aurora LTDA' }),
        },
      },
    ]);
    await open(table);
    button(root, 'test')!.click();
    await settle(fixture, http, table);
    const result = root.querySelector('[data-testid="test-result"]')!;
    expect(result.classList.contains('ok')).toBe(true);
    expect(result.textContent).toContain('Comunicação com o Asaas confirmada.');
    expect(result.textContent).toContain('Consulta aos dados comerciais da conta.');
    expect(result.textContent).toContain('Aurora LTDA');
  });

  it('rotação de credencial: o segredo digitado some do estado e do DOM; a resposta só traz a impressão digital', async () => {
    const rotated = connection({
      status: 'awaiting_auth',
      credentials: connection().credentials!.map((credential) =>
        credential.kind === 'api_key' ? { ...credential, fingerprint: '0f9e8d7c6b5a', rotated_at: '2026-12-22T12:00:00Z' } : credential,
      ),
    });
    const log: Served[] = [];
    const table = replies(connection(), [{ method: 'PUT', url: `${BASE}/c1/credentials/api_key`, body: rotated }]);
    const before = await open(table, log);
    expect(before).toContain('configurada · impressão digital a1b2c3d4e5f6… · rotacionada em 20/12/2026 12:00');

    root.querySelector<HTMLButtonElement>('[data-credential="api_key"] button[data-action="set-credential"]')!.click();
    await settle(fixture, http, table, log);
    const input = root.querySelector<HTMLInputElement>('[data-credential="api_key"] input')!;
    expect(input.type).toBe('password');
    expect(input.getAttribute('autocomplete')).toBe('off');
    type(input, SECRET);
    await settle(fixture, http, table, log);
    expect(input.value).toBe(SECRET);

    input.closest('form')!.dispatchEvent(new Event('submit'));
    fixture.detectChanges();
    // Já no envio, antes de qualquer resposta, o campo está vazio.
    expect(input.value).toBe('');
    const text = await settle(fixture, http, table, log);

    expect(log.find((entry) => entry.method === 'PUT')!.body).toEqual({ values: { api_key: SECRET } });
    expect(root.innerHTML).not.toContain(SECRET);
    expect([...root.querySelectorAll('input')].some((field) => field.value === SECRET)).toBe(false);
    expect(root.querySelector('[data-credential="api_key"] input')).toBeNull();
    expect(text).toContain('configurada · impressão digital 0f9e8d7c6b5a… · rotacionada em 22/12/2026 09:00');
    expect(text).not.toContain('a1b2c3d4e5f6');
  });

  it('credencial curta demais não é enviada', async () => {
    const log: Served[] = [];
    const table = replies(connection());
    await open(table, log);
    root.querySelector<HTMLButtonElement>('[data-credential="api_key"] button[data-action="set-credential"]')!.click();
    await settle(fixture, http, table, log);
    const input = root.querySelector<HTMLInputElement>('[data-credential="api_key"] input')!;
    type(input, 'curta');
    input.closest('form')!.dispatchEvent(new Event('submit'));
    const text = await settle(fixture, http, table, log);
    expect(log.some((entry) => entry.method === 'PUT')).toBe(false);
    expect(text).toContain('Chave de API deve ter ao menos 20 caracteres.');
  });

  it('webhook suportado: URL de entrega, esquema, ajuda e situação do segredo', async () => {
    const text = await open(replies(connection()));
    expect(text).toContain('https://hermes.teste/api/v1/webhooks/integrations/c1');
    expect(text).toContain('cabeçalho asaas-access-token');
    expect(text).toContain('Cadastre a URL no painel do Asaas.');
    expect(text).toContain('Segredo do webhook não configurado');
    expect(button(root, 'revoke-webhook')).toBeNull();
  });

  it('webhook não suportado: diz que o provedor não oferece, com a razão da capacidade', async () => {
    const log: Served[] = [];
    const text = await open(
      replies(
        connection({
          provider_key: 'contaazul',
          provider_name: 'Conta Azul',
          auth_type: 'oauth2',
          webhook: { supported: false, configured: false },
          capabilities: [{ key: 'webhooks', label: 'Webhooks', supported: false, reason: 'A Conta Azul informa oficialmente que não oferece webhooks.' }],
          credentials: [],
        }),
      ),
      log,
    );
    expect(text).toContain('Webhook indisponível');
    expect(text).toContain('A Conta Azul informa oficialmente que não oferece webhooks.');
    expect(log.some((entry) => entry.url.endsWith('/webhook-events'))).toBe(false);
  });

  it('revogar o segredo do webhook pede confirmação', async () => {
    const withSecret = connection({
      webhook: { ...connection().webhook, configured: true },
      credentials: connection().credentials!.map((credential) =>
        credential.kind === 'webhook_secret' ? { ...credential, configured: true, fingerprint: 'abcdefabcdef' } : credential,
      ),
    });
    const log: Served[] = [];
    const table = replies(withSecret, [{ method: 'DELETE', url: `${BASE}/c1/credentials/webhook_secret`, body: connection() }]);
    await open(table, log);
    button(root, 'revoke-webhook')!.click();
    await settle(fixture, http, table, log);
    expect(log.some((entry) => entry.method === 'DELETE')).toBe(false);
    expect(root.querySelector('hx-confirm')!.textContent).toContain('Revogar o segredo do webhook');
    confirm();
    const text = await settle(fixture, http, table, log);
    expect(log.filter((entry) => entry.method === 'DELETE')).toHaveLength(1);
    expect(text).toContain('Segredo do webhook não configurado');
  });

  it('histórico de sincronizações: estado, contagens, erro legível e recursos pulados com o motivo', async () => {
    const table: Reply[] = [
      {
        method: 'GET',
        url: `${BASE}/c1/syncs`,
        body: {
          data: [
            syncRun({ id: 's2', status: 'partial', sync_type: 'full', trigger: 'scheduled', attempt: 2, skipped: { charges: 'Recurso temporariamente indisponível.' } }),
            syncRun({ id: 's1', status: 'failed', error_code: 'unauthorized', error_message: 'O provedor recusou a credencial.' }),
          ],
          page: { has_more: false },
        },
      },
      ...replies(connection()),
    ];
    const text = await open(table);
    expect(text).toContain('Interrompida — será retomada');
    expect(text).toContain('Falhou');
    expect(text).toContain('Completa');
    expect(text).toContain('Agendada');
    expect(text).toContain('12 coletados · 9 promovidos · 2 duplicados · 0 atualizados · 0 em conflito · 1 rejeitados');
    expect(text).toContain('O provedor recusou a credencial.');
    expect(text).toContain('Cobranças não sincronizado: Recurso temporariamente indisponível.');
  });

  it('sem execuções, o histórico diz que a conexão nunca foi sincronizada', async () => {
    const text = await open(replies(connection()));
    expect(text).toContain('Esta conexão nunca foi sincronizada.');
  });

  it('eventos de webhook: rejeitado aparece com o motivo e a assinatura inválida', async () => {
    const table: Reply[] = [
      {
        method: 'GET',
        url: `${BASE}/c1/webhook-events`,
        body: {
          data: [
            webhookEvent(),
            webhookEvent({ id: 'w2', status: 'rejected', signature_valid: false, reason: 'Assinatura ausente ou inválida.', event_type: null, provider_event_id: null }),
          ],
          page: { has_more: false },
        },
      },
      ...replies(connection()),
    ];
    const text = await open(table);
    expect(text).toContain('PAYMENT_RECEIVED');
    expect(text).toContain('Processado');
    expect(text).toContain('Rejeitado');
    expect(text).toContain('Assinatura ausente ou inválida.');
    expect(text).toContain('Inválida ou ausente');
  });

  it('sincronizar pede confirmação e envia o modo escolhido', async () => {
    const log: Served[] = [];
    const table = replies(connection(), [{ method: 'POST', url: `${BASE}/c1/sync`, status: 202, body: syncRun({ status: 'queued' }) }]);
    await open(table, log);
    button(root, 'sync')!.click();
    await settle(fixture, http, table, log);
    expect(log.some((entry) => entry.url.endsWith('/sync'))).toBe(false);
    expect(root.querySelector('hx-confirm')!.textContent).toContain('sincronização incremental');
    confirm();
    await settle(fixture, http, table, log);
    expect(log.find((entry) => entry.url.endsWith('/sync'))!.body).toEqual({ mode: 'incremental' });
  });

  it('suspender exige motivo antes da confirmação', async () => {
    const log: Served[] = [];
    const suspended = connection({ status: 'suspended', status_reason: 'custo acima do previsto', allowed_actions: ['resume', 'disconnect'] });
    const table = replies(connection(), [{ method: 'POST', url: `${BASE}/c1/suspend`, body: suspended }]);
    await open(table, log);

    button(root, 'suspend')!.click();
    await settle(fixture, http, table, log);
    const form = root.querySelector<HTMLFormElement>('hx-modal form')!;
    form.dispatchEvent(new Event('submit'));
    let text = await settle(fixture, http, table, log);
    expect(text).toContain('Informe o motivo da suspensão.');
    expect(root.querySelector('hx-confirm')).toBeNull();

    type(form.querySelector('textarea')!, 'custo acima do previsto');
    await settle(fixture, http, table, log);
    form.dispatchEvent(new Event('submit'));
    await settle(fixture, http, table, log);
    expect(root.querySelector('hx-confirm')!.textContent).toContain('Motivo: custo acima do previsto.');
    expect(log.some((entry) => entry.url.endsWith('/suspend'))).toBe(false);

    confirm();
    text = await settle(fixture, http, table, log);
    expect(log.find((entry) => entry.url.endsWith('/suspend'))!.body).toEqual({ reason: 'custo acima do previsto' });
    expect(root.querySelector('hx-page-header hx-badge')!.textContent).toContain('Suspensa');
    expect(button(root, 'resume')!.disabled).toBe(false);
  });

  it('desconectar avisa que as credenciais são apagadas; cancelar não chama a API', async () => {
    const log: Served[] = [];
    const table = replies(connection());
    await open(table, log);
    button(root, 'disconnect')!.click();
    await settle(fixture, http, table, log);
    root.querySelector<HTMLFormElement>('hx-modal form')!.dispatchEvent(new Event('submit'));
    await settle(fixture, http, table, log);
    const dialog = root.querySelector('hx-confirm')!;
    expect(dialog.textContent).toContain('As credenciais guardadas são apagadas');
    expect(dialog.textContent).toContain('Esta ação não pode ser desfeita.');
    dialog.querySelector<HTMLButtonElement>('button.ghost')!.click();
    await settle(fixture, http, table, log);
    expect(root.querySelector('hx-confirm')).toBeNull();
    expect(log.some((entry) => entry.method === 'POST')).toBe(false);
  });

  it('ação recusada pelo servidor (409) mostra o motivo real e recarrega a conexão', async () => {
    const log: Served[] = [];
    const table = replies(connection({ allowed_actions: ['delete'] }), [
      { method: 'DELETE', url: `${BASE}/c1`, status: 409, body: { title: 'Conflito', status: 409, detail: 'Só é possível excluir uma conexão não configurada ou desconectada. Desconecte-a antes.' } },
    ]);
    await open(table, log);
    button(root, 'delete')!.click();
    await settle(fixture, http, table, log);
    confirm();
    await settle(fixture, http, table, log);
    expect(log.filter((entry) => entry.method === 'GET' && entry.url === `${BASE}/c1`)).toHaveLength(2);
  });

  it('OAuth: autorizar confirma, pede a URL com o redirect da central e leva o navegador ao provedor', async () => {
    const oauth = connection({
      provider_key: 'contaazul',
      provider_name: 'Conta Azul',
      auth_type: 'oauth2',
      status: 'not_configured',
      allowed_actions: ['set_credentials', 'authorize', 'disconnect', 'delete'],
      webhook: { supported: false, configured: false },
      credentials: [
        { kind: 'oauth_client', label: 'Aplicação OAuth', required: true, configured: true, fingerprint: '111111111111', rotated_at: '2026-12-22T12:00:00Z', expires_at: null, managed: false },
        { kind: 'oauth_token', label: 'Autorização da empresa (token OAuth)', required: true, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: true },
      ],
    });
    const log: Served[] = [];
    const table = replies(oauth, [
      { method: 'POST', url: `${BASE}/c1/authorize`, body: { authorization_url: 'https://auth.contaazul.com/login?state=abc', expires_at: '2026-12-22T12:10:00Z' } },
    ]);
    const text = await open(table, log);
    expect(text).toContain('https://hermes.teste/integracoes');
    expect(text).toContain('Obtida pelo Hermes na autorização; não é digitada.');
    // Sem o token do provedor não há o que testar.
    expect(button(root, 'test')!.disabled).toBe(true);

    button(root, 'authorize')!.click();
    await settle(fixture, http, table, log);
    expect(location.assign).not.toHaveBeenCalled();
    confirm();
    await settle(fixture, http, table, log);
    expect(log.find((entry) => entry.url.endsWith('/authorize'))!.body).toEqual({ redirect_uri: 'https://hermes.teste/integracoes' });
    expect(location.assign).toHaveBeenCalledWith('https://auth.contaazul.com/login?state=abc');
  });

  it('OAuth sem a aplicação registrada não deixa autorizar', async () => {
    const text = await open(
      replies(
        connection({
          provider_key: 'contaazul',
          auth_type: 'oauth2',
          status: 'not_configured',
          allowed_actions: ['set_credentials', 'authorize'],
          webhook: { supported: false, configured: false },
          credentials: [
            { kind: 'oauth_client', label: 'Aplicação OAuth', required: true, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: false },
          ],
        }),
      ),
    );
    expect(button(root, 'authorize')!.disabled).toBe(true);
    expect(text).toContain('Falta registrar: Aplicação OAuth.');
  });

  it('conta financeira: vincula a conta escolhida da mesma empresa', async () => {
    const log: Served[] = [];
    const account = { id: 'acc-1', company_id: 'e1', display_name: 'Conta Asaas', institution_name: 'Asaas', status: 'active', integration_id: null };
    const table: Reply[] = [
      { method: 'GET', url: `${API_BASE_URL}/financial-accounts`, body: { data: [account] } },
      { method: 'PUT', url: `${BASE}/c1/account`, body: connection({ financial_account: { id: 'acc-1', display_name: 'Conta Asaas' } }) },
      ...replies(connection()),
    ];
    const before = await open(table, log);
    expect(before).toContain('Nenhuma conta vinculada.');
    expect(log.find((entry) => entry.url.endsWith('/financial-accounts'))!.query).toContain('company_id=e1');
    expect(button(root, 'link-account')!.disabled).toBe(true);

    const select = button(root, 'link-account')!.parentElement!.querySelector('select')!;
    select.value = 'acc-1';
    select.dispatchEvent(new Event('change'));
    await settle(fixture, http, table, log);
    button(root, 'link-account')!.click();
    await settle(fixture, http, table, log);
    expect(log.find((entry) => entry.method === 'PUT')!.body).toEqual({ financial_account_id: 'acc-1' });
    expect(button(root, 'unlink-account')).not.toBeNull();
  });

  it('404 tem estado próprio', async () => {
    const text = await open([
      { method: 'GET', url: `${BASE}/c1`, status: 404, body: { title: 'Não encontrado', status: 404, detail: 'Integração não encontrada' } },
      { method: 'GET', url: `${BASE}/c1/syncs`, status: 404, body: { status: 404 } },
      { method: 'GET', url: `${BASE}/catalog`, body: { data: [] } },
    ]);
    expect(text).toContain('Integração não encontrada');
    expect(text).not.toContain('Tentar de novo');
  });

  it('enquanto sincroniza, recarrega no intervalo e para ao destruir', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const log: Served[] = [];
    const syncing = connection({ status: 'syncing', allowed_actions: ['disconnect', 'suspend'] });
    const table = replies(syncing);
    const text = await open(table, log);
    expect(text).toContain('Atualizando automaticamente');
    const loads = (): number => log.filter((entry) => entry.method === 'GET' && entry.url === `${BASE}/c1`).length;
    expect(loads()).toBe(1);

    vi.advanceTimersByTime(POLL_INTERVAL_MS);
    await settle(fixture, http, table, log);
    expect(loads()).toBe(2);

    fixture.destroy();
    vi.advanceTimersByTime(POLL_INTERVAL_MS * 3);
    expect(http.match(() => true)).toHaveLength(0);
  });

  it('conexão estável não agenda recarga', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const log: Served[] = [];
    const table = replies(connection());
    await open(table, log);
    vi.advanceTimersByTime(POLL_INTERVAL_MS * 3);
    expect(http.match(() => true)).toHaveLength(0);
  });
});
