// Apoio dos specs desta feature. Não é importado pelo código da aplicação.
import { HttpTestingController } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { CatalogItem, Connection, SyncRun, WebhookEvent } from './integrations.models';

export const BASE = `${API_BASE_URL}/integrations`;

/** Dá ao usuário do teste as permissões indicadas pelo mesmo caminho da aplicação (`/auth/refresh` + `/auth/me`). */
export function grant(permissions: readonly string[]): void {
  const auth = TestBed.inject(AuthService);
  const http = TestBed.inject(HttpTestingController);
  auth.refresh().subscribe();
  http.expectOne(`${API_BASE_URL}/auth/refresh`).flush({ access_token: 'token-de-teste', token_type: 'Bearer', expires_in: 900 });
  auth.loadPrincipal().subscribe();
  http.expectOne(`${API_BASE_URL}/auth/me`).flush({
    user_id: 'u1',
    email: 'teste@hermes.local',
    full_name: 'Teste',
    status: 'active',
    mfa_enabled: false,
    roles: [],
    permissions: [...permissions],
    client_ids: [],
    unrestricted_scope: true,
  });
}

export interface Reply {
  readonly method: string;
  /** URL exata (sem query) ou expressão regular sobre ela. */
  readonly url: string | RegExp;
  readonly body: object | null;
  readonly status?: number;
}

export interface Served {
  readonly method: string;
  readonly url: string;
  readonly query: string;
  readonly body: unknown;
}

/** Responde tudo o que está pendente conforme a tabela; requisição sem resposta prevista é erro do teste. */
export function serve(http: HttpTestingController, replies: readonly Reply[], log: Served[] = []): number {
  const pending = http.match(() => true);
  for (const request of pending) {
    if (request.cancelled) {
      continue;
    }
    const { method, url } = request.request;
    const reply = replies.find(
      (candidate) => candidate.method === method && (typeof candidate.url === 'string' ? candidate.url === url : candidate.url.test(url)),
    );
    if (!reply) {
      throw new Error(`Requisição sem resposta prevista no teste: ${method} ${url}`);
    }
    log.push({ method, url, query: request.request.params.toString(), body: request.request.body });
    const status = reply.status ?? 200;
    if (status === 204) {
      request.flush(null, { status, statusText: 'No Content' });
    } else {
      request.flush(reply.body, { status, statusText: status >= 400 ? 'Erro' : 'OK' });
    }
  }
  return pending.length;
}

const macrotask = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 0));

/**
 * Renderiza e responde requisições até a tela parar de pedir. Devolve o texto visível.
 * Não usa `whenStable`: ele espera as requisições pendentes, que aqui só o próprio teste responde.
 */
export async function settle<T>(
  fixture: ComponentFixture<T>,
  http: HttpTestingController,
  replies: readonly Reply[],
  log: Served[] = [],
): Promise<string> {
  let idle = 0;
  for (let round = 0; round < 60 && idle < 3; round++) {
    fixture.detectChanges();
    await macrotask();
    idle = serve(http, replies, log) > 0 ? 0 : idle + 1;
  }
  fixture.detectChanges();
  return (fixture.nativeElement as HTMLElement).textContent ?? '';
}

export function button(root: HTMLElement, action: string): HTMLButtonElement | null {
  return root.querySelector<HTMLButtonElement>(`button[data-action="${action}"]`);
}

export function type(input: HTMLInputElement | HTMLTextAreaElement, value: string): void {
  input.value = value;
  input.dispatchEvent(new Event('input'));
}

/** Ficha do Asaas como o catálogo a devolve (chave de API, webhook com segredo, opção de ambiente). */
export function asaas(overrides: Partial<CatalogItem> = {}): CatalogItem {
  return {
    key: 'asaas',
    name: 'Asaas',
    category: 'Cobrança e pagamentos',
    description: 'Cobranças emitidas (boleto, Pix, cartão) e extrato da conta Asaas.',
    auth_type: 'api_key',
    implementation: 'implemented_unvalidated',
    implementation_note: 'Adaptador aprovado na suíte de contrato contra um emulador. Não foi validado com credencial real do Asaas.',
    docs_url: 'https://docs.asaas.com/',
    investigated_at: '2026-12-22',
    credentials: [
      {
        kind: 'api_key',
        label: 'Chave de API',
        required: true,
        fields: [{ key: 'api_key', label: 'Chave de API', secret: true, required: true, min_length: 20 }],
      },
      {
        kind: 'webhook_secret',
        label: 'Token de autenticação do webhook',
        required: false,
        fields: [{ key: 'webhook_secret', label: 'Token do webhook', secret: true, required: true, min_length: 32 }],
      },
    ],
    settings: [
      {
        key: 'environment',
        label: 'Ambiente',
        secret: false,
        required: true,
        options: [
          { value: 'production', label: 'Produção' },
          { value: 'sandbox', label: 'Sandbox (testes)' },
        ],
      },
    ],
    capabilities: [
      { key: 'charges', label: 'Cobranças', supported: true },
      { key: 'webhooks', label: 'Webhooks', supported: true },
      { key: 'historical_backfill', label: 'Carga histórica', supported: true },
      { key: 'fees', label: 'Taxas por transação', supported: false, reason: 'A cobrança traz só o valor líquido.' },
    ],
    resources: [{ resource: 'charges', label: 'Cobranças', record_type: 'transaction', needs_account: false }],
    webhook: { supported: true, scheme: 'cabeçalho asaas-access-token', help: 'Cadastre a URL no painel do Asaas.' },
    max_history_days: 0,
    connectable: true,
    status: 'available',
    ...overrides,
  };
}

export function connection(overrides: Partial<Connection> = {}): Connection {
  return {
    id: 'c1',
    client_id: 'cli1',
    company_id: 'e1',
    company_name: 'Aurora Matriz Ltda',
    provider_key: 'asaas',
    provider_name: 'Asaas',
    display_name: 'Asaas da matriz',
    status: 'connected',
    status_reason: null,
    auth_type: 'api_key',
    implementation: 'implemented_unvalidated',
    implementation_note: 'Adaptador aprovado na suíte de contrato contra um emulador. Não foi validado com credencial real do Asaas.',
    settings: { environment: 'sandbox' },
    external_account: null,
    sync_interval_seconds: null,
    last_sync_at: null,
    next_sync_at: null,
    last_test_at: null,
    last_verified_at: null,
    last_error: null,
    last_error_at: null,
    record_count: 0,
    error_count: 0,
    financial_account: null,
    credentials: [
      { kind: 'api_key', label: 'Chave de API', required: true, configured: true, fingerprint: 'a1b2c3d4e5f6', rotated_at: '2026-12-20T15:00:00Z', expires_at: null, managed: false },
      { kind: 'webhook_secret', label: 'Token de autenticação do webhook', required: false, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: false },
    ],
    capabilities: asaas().capabilities,
    resources: [{ resource: 'charges', label: 'Cobranças', available: true, synced_until: null }],
    webhook: { supported: true, configured: false, path: '/api/v1/webhooks/integrations/c1', scheme: 'cabeçalho asaas-access-token', help: 'Cadastre a URL no painel do Asaas.' },
    allowed_actions: ['set_credentials', 'authorize', 'test', 'sync', 'disconnect', 'suspend'],
    connected_at: '2026-12-20T15:01:00Z',
    disconnected_at: null,
    created_at: '2026-12-20T14:00:00Z',
    updated_at: '2026-12-20T15:01:00Z',
    ...overrides,
  };
}

export function syncRun(overrides: Partial<SyncRun> = {}): SyncRun {
  return {
    id: 's1',
    integration_id: 'c1',
    sync_type: 'incremental',
    trigger: 'manual',
    status: 'succeeded',
    window_from: '2026-12-01T03:00:00Z',
    window_to: '2026-12-21T15:00:00Z',
    attempt: 1,
    pages_fetched: 2,
    records_fetched: 12,
    records_promoted: 9,
    records_duplicate: 2,
    records_updated: 0,
    records_conflict: 0,
    records_rejected: 1,
    error_code: null,
    error_message: null,
    skipped: null,
    requested_by: 'u1',
    started_at: '2026-12-21T15:00:01Z',
    finished_at: '2026-12-21T15:00:09Z',
    created_at: '2026-12-21T15:00:00Z',
    ...overrides,
  };
}

export function webhookEvent(overrides: Partial<WebhookEvent> = {}): WebhookEvent {
  return {
    id: 'w1',
    integration_id: 'c1',
    provider_event_id: 'evt_1',
    event_type: 'PAYMENT_RECEIVED',
    signature_valid: true,
    status: 'processed',
    reason: null,
    payload_hash: 'f'.repeat(64),
    payload_size: 512,
    received_at: '2026-12-21T16:00:00Z',
    processed_at: '2026-12-21T16:00:01Z',
    ...overrides,
  };
}
