import { describe, expect, it } from 'vitest';

import {
  CONNECTION_STATUS_OPTIONS,
  can,
  confirmText,
  credentialSummary,
  defaultSettings,
  fieldErrors,
  filledValues,
  implementationLabel,
  isTransient,
  lastSyncLabel,
  missingCredentials,
  oauthRedirectUri,
  oauthReturn,
  runStatusLabel,
  settingsSummary,
  skippedEntries,
  splitCapabilities,
  statusLabel,
  statusState,
  syncCountsText,
  syncError,
  webhookUnavailableReason,
  webhookUrl,
} from './integrations.logic';
import { CONNECTION_STATUSES } from './integrations.models';
import { asaas, connection, syncRun } from './integrations.testing';

const query = (params: Record<string, string>) => (key: string) => params[key] ?? null;

describe('integrações · estados', () => {
  it('rotula os dez estados da conexão em pt-BR', () => {
    expect(CONNECTION_STATUSES).toHaveLength(10);
    expect(Object.fromEntries(CONNECTION_STATUSES.map((status) => [status, statusLabel(status)]))).toEqual({
      available: 'Disponível',
      not_configured: 'Não configurada',
      awaiting_auth: 'Aguardando autenticação',
      connecting: 'Conectando',
      connected: 'Conectada',
      syncing: 'Sincronizando',
      connection_error: 'Erro de conexão',
      auth_expired: 'Autorização expirada',
      disconnected: 'Desconectada',
      suspended: 'Suspensa',
    });
  });

  it('estado desconhecido aparece como veio, nunca como conectado', () => {
    expect(statusLabel('novo_estado')).toBe('novo_estado');
    expect(statusState('novo_estado')).toBe('neutral');
    expect(statusState('connected')).toBe('ok');
    expect(statusState('connection_error')).toBe('hot');
  });

  it('o filtro de conexões não oferece "available" (estado só de catálogo)', () => {
    expect(CONNECTION_STATUS_OPTIONS.map((option) => option.value)).not.toContain('available');
    expect(CONNECTION_STATUS_OPTIONS).toHaveLength(9);
  });

  it('só syncing e connecting pedem recarga periódica', () => {
    expect(CONNECTION_STATUSES.filter(isTransient)).toEqual(['connecting', 'syncing']);
  });

  it('estados de execução de sincronização', () => {
    expect(['queued', 'running', 'partial', 'succeeded', 'failed'].map(runStatusLabel)).toEqual([
      'Na fila',
      'Em execução',
      'Interrompida — será retomada',
      'Concluída',
      'Falhou',
    ]);
  });
});

describe('integrações · catálogo', () => {
  it('texto do estado real de implementação', () => {
    expect(implementationLabel({ implementation: 'implemented_unvalidated', implementation_note: 'x' })).toBe(
      'Implementado, não validado com credencial real',
    );
    expect(implementationLabel({ implementation: 'investigated_no_adapter', implementation_note: 'x' })).toBe(
      'Em investigação — sem adaptador',
    );
    expect(implementationLabel({ implementation: 'not_investigated', implementation_note: 'Provedor previsto, ainda não investigado.' })).toBe(
      'Indisponível: Provedor previsto, ainda não investigado.',
    );
  });

  it('estado de implementação desconhecido não é apresentado como implementado', () => {
    expect(implementationLabel({ implementation: 'outro', implementation_note: 'x' })).toContain('não reconhecido');
  });

  it('separa capacidades suportadas das indisponíveis e acha a razão do webhook', () => {
    const split = splitCapabilities(asaas().capabilities);
    expect(split.supported.map((c) => c.key)).toEqual(['charges', 'webhooks', 'historical_backfill']);
    expect(split.unavailable).toEqual([
      { key: 'fees', label: 'Taxas por transação', supported: false, reason: 'A cobrança traz só o valor líquido.' },
    ]);
    expect(splitCapabilities(null)).toEqual({ supported: [], unavailable: [] });
    expect(webhookUnavailableReason(asaas().capabilities)).toBeNull();
    expect(
      webhookUnavailableReason([{ key: 'webhooks', label: 'Webhooks', supported: false, reason: 'A Conta Azul não oferece webhooks.' }]),
    ).toBe('A Conta Azul não oferece webhooks.');
  });
});

describe('integrações · ações e credenciais', () => {
  it('can() segue allowed_actions, inclusive quando a lista vem nula', () => {
    const c = connection({ allowed_actions: ['test', 'disconnect'] });
    expect(can(c, 'test')).toBe(true);
    expect(can(c, 'sync')).toBe(false);
    expect(can(connection({ allowed_actions: null }), 'test')).toBe(false);
    expect(can(undefined, 'delete')).toBe(false);
  });

  it('resumo de credencial mostra só metadados', () => {
    expect(
      credentialSummary({ kind: 'api_key', label: 'Chave de API', required: true, configured: true, fingerprint: 'a1b2c3d4e5f6', rotated_at: '2026-12-20T15:00:00Z', expires_at: null, managed: false }),
    ).toBe('configurada · impressão digital a1b2c3d4e5f6… · rotacionada em 20/12/2026 12:00');
    expect(credentialSummary(null)).toBe('não configurada');
    expect(
      credentialSummary({ kind: 'oauth_token', label: 'Token', required: true, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: true }),
    ).toContain('conclua a autorização');
  });

  it('credencial obrigatória digitada que falta', () => {
    const c = connection({
      credentials: [
        { kind: 'oauth_client', label: 'Aplicação OAuth', required: true, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: false },
        { kind: 'oauth_token', label: 'Token', required: true, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: true },
        { kind: 'webhook_secret', label: 'Segredo', required: false, configured: false, fingerprint: null, rotated_at: null, expires_at: null, managed: false },
      ],
    });
    expect(missingCredentials(c).map((credential) => credential.kind)).toEqual(['oauth_client']);
    expect(missingCredentials(connection({ credentials: null }))).toEqual([]);
  });

  it('valida campos do provedor e envia só o preenchido, sem espaços', () => {
    const fields = asaas().credentials![0].fields;
    expect(fieldErrors(fields, {})).toEqual({ api_key: 'Informe Chave de API.' });
    expect(fieldErrors(fields, { api_key: 'curta' })).toEqual({ api_key: 'Chave de API deve ter ao menos 20 caracteres.' });
    expect(fieldErrors(fields, { api_key: 'x'.repeat(20) })).toEqual({});
    expect(filledValues(fields, { api_key: `  ${'x'.repeat(20)}  `, outro: 'ignorado' })).toEqual({ api_key: 'x'.repeat(20) });
    expect(filledValues([{ key: 'opcional', label: 'Opcional', secret: false, required: false }], { opcional: '  ' })).toEqual({});
  });

  it('opções: padrão do catálogo e resumo com o rótulo da opção', () => {
    expect(defaultSettings([{ key: 'environment', label: 'Ambiente', secret: false, required: true, default: 'production' }])).toEqual({
      environment: 'production',
    });
    expect(defaultSettings(asaas().settings)).toEqual({});
    expect(settingsSummary(asaas().settings, { environment: 'sandbox' })).toEqual([{ label: 'Ambiente', value: 'Sandbox (testes)' }]);
    expect(settingsSummary(null, { x: 'y' })).toEqual([{ label: 'x', value: 'y' }]);
  });

  it('confirmações: desconectar avisa que as credenciais são apagadas; suspender leva o motivo', () => {
    const c = connection();
    const disconnect = confirmText('disconnect', c);
    expect(disconnect.message).toContain('credenciais guardadas são apagadas');
    expect(disconnect.irreversible).toBe(true);
    expect(confirmText('suspend', c, { reason: 'custo acima do previsto' }).message).toContain('Motivo: custo acima do previsto.');
    expect(confirmText('sync', c, { mode: 'full', from: '2026-01-15' }).message).toContain('completa de Asaas da matriz a partir de 15/01/2026');
    expect(confirmText('sync', c, { mode: 'incremental' }).message).toContain('incremental');
    expect(confirmText('delete', c).irreversible).toBe(true);
  });
});

describe('integrações · OAuth e webhook', () => {
  it('detecta o retorno do provedor por code + state', () => {
    expect(oauthReturn(query({ code: 'abc', state: 'xyz' }))).toEqual({ code: 'abc', state: 'xyz', error: null });
    expect(oauthReturn(query({ code: 'abc' }))).toBeNull();
    expect(oauthReturn(query({ state: 'xyz' }))).toBeNull();
    expect(oauthReturn(query({ status: 'connected' }))).toBeNull();
    expect(oauthReturn(query({ error: 'access_denied', state: 'xyz' }))).toEqual({ code: null, state: 'xyz', error: 'access_denied' });
  });

  it('endereço de retorno é a própria página da central', () => {
    expect(oauthRedirectUri('https://hermes.exemplo.com.br')).toBe('https://hermes.exemplo.com.br/integracoes');
    expect(oauthRedirectUri('http://localhost:4200/')).toBe('http://localhost:4200/integracoes');
  });

  it('URL de entrega do webhook = origem + caminho informado pela API', () => {
    expect(webhookUrl('https://hermes.exemplo.com.br', '/api/v1/webhooks/integrations/c1')).toBe(
      'https://hermes.exemplo.com.br/api/v1/webhooks/integrations/c1',
    );
    expect(webhookUrl('https://hermes.exemplo.com.br', undefined)).toBeNull();
  });
});

describe('integrações · histórico de sincronização', () => {
  it('"última sincronização" é a data real ou "nunca"', () => {
    expect(lastSyncLabel(null)).toBe('nunca');
    expect(lastSyncLabel('2026-12-21T15:00:00Z')).toBe('21/12/2026 12:00');
  });

  it('contagens na ordem coletados/promovidos/duplicados/atualizados/conflito/rejeitados', () => {
    expect(syncCountsText(syncRun())).toBe('12 coletados · 9 promovidos · 2 duplicados · 0 atualizados · 0 em conflito · 1 rejeitados');
  });

  it('recursos pulados levam o motivo e o rótulo do recurso', () => {
    expect(skippedEntries(syncRun({ skipped: { statements: 'Vincule uma conta financeira.' } }), { statements: 'Extrato' })).toEqual([
      { resource: 'Extrato', reason: 'Vincule uma conta financeira.' },
    ]);
    expect(skippedEntries(syncRun({ skipped: null }))).toEqual([]);
  });

  it('erro legível: a mensagem real; sem mensagem, o código', () => {
    expect(syncError(syncRun({ error_code: 'unauthorized', error_message: 'O provedor recusou a credencial.' }))).toBe(
      'O provedor recusou a credencial.',
    );
    expect(syncError(syncRun({ error_code: 'transient', error_message: null }))).toContain('transient');
    expect(syncError(syncRun())).toBeNull();
  });
});
