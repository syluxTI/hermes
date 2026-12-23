import { describe, expect, it } from 'vitest';

import {
  Credential,
  credentialApiErrors,
  expiryToRFC3339,
  groupCredentials,
  lastChangeLabel,
  originLabel,
  rotationLabel,
  statusLabel,
  statusState,
  validateExpiry,
  validateSecret,
} from './credentials.model';

function credential(patch: Partial<Credential> = {}): Credential {
  return {
    key: 'ai.api_key',
    group: 'ai',
    group_label: 'Inteligência artificial',
    label: 'Chave da API da Anthropic',
    description: 'Autentica as análises de IA.',
    env_var: 'HERMES_ANTHROPIC_API_KEY',
    min_length: 20,
    hint: 'Começa por sk-ant-.',
    source: 'none',
    status: 'nao_configurada',
    configured: false,
    fingerprint: null,
    encryption_version: null,
    expires_at: null,
    configured_at: null,
    configured_by: null,
    configured_by_id: null,
    revoked_at: null,
    revoked_by: null,
    rotations: 0,
    env_present: false,
    ...patch,
  };
}

describe('credentials.model', () => {
  it('nenhum campo do modelo carrega o segredo', () => {
    expect(Object.keys(credential())).not.toContain('secret');
    expect(Object.keys(credential())).not.toContain('value');
    expect(Object.keys(credential())).not.toContain('encrypted_value');
  });

  it('agrupa preservando a ordem do catálogo', () => {
    const groups = groupCredentials([
      credential({ key: 'ai.api_key', group: 'ai', group_label: 'Inteligência artificial' }),
      credential({ key: 'mail.api_key', group: 'mail', group_label: 'Envio de e-mail' }),
      credential({ key: 'ai.outra', group: 'ai', group_label: 'Inteligência artificial' }),
    ]);
    expect(groups.map((g) => g.group)).toEqual(['ai', 'mail']);
    expect(groups[0].items.map((i) => i.key)).toEqual(['ai.api_key', 'ai.outra']);
  });

  it('traduz as três situações', () => {
    expect(statusLabel(credential({ status: 'configurada' }))).toBe('configurada');
    expect(statusLabel(credential({ status: 'vencida' }))).toBe('vencida');
    expect(statusLabel(credential())).toBe('não configurada');
    expect(statusState(credential({ status: 'configurada' }))).toBe('ok');
    expect(statusState(credential({ status: 'vencida' }))).toBe('warn');
    expect(statusState(credential())).toBe('neutral');
  });

  it('explica a precedência entre cofre e variável de ambiente', () => {
    expect(originLabel(credential({ source: 'vault' }))).toContain('cofre');
    expect(originLabel(credential({ source: 'env' }))).toContain('HERMES_ANTHROPIC_API_KEY');
    expect(originLabel(credential({ source: 'env' }))).toContain('precedência');
    expect(originLabel(credential())).toContain('Sem valor no cofre');
  });

  it('descreve quem registrou e quando, e a revogação quando não há ativa', () => {
    const fmt = (value: string) => `[${value}]`;
    expect(lastChangeLabel(credential({ configured_at: '2026-01-02T03:04:05Z', configured_by: 'Ana' }), fmt)).toBe(
      'Registrada por Ana em [2026-01-02T03:04:05Z].',
    );
    expect(lastChangeLabel(credential({ revoked_at: '2026-01-03T00:00:00Z', revoked_by: 'Bia' }), fmt)).toBe(
      'Revogada por Bia em [2026-01-03T00:00:00Z].',
    );
    expect(lastChangeLabel(credential(), fmt)).toBe('Nunca registrada no cofre.');
  });

  it('conta as versões anteriores do histórico', () => {
    expect(rotationLabel(credential())).toBeNull();
    expect(rotationLabel(credential({ rotations: 1 }))).toBe('1 versão anterior no histórico.');
    expect(rotationLabel(credential({ rotations: 3 }))).toBe('3 versões anteriores no histórico.');
  });

  it('valida o segredo pelas mesmas regras do servidor', () => {
    expect(validateSecret(credential(), '')).toBe('Informe o segredo.');
    expect(validateSecret(credential(), 'sk-ant chave com espaco')).toContain('espaço');
    expect(validateSecret(credential(), 'sk-ant-curta')).toBe('O segredo deve ter pelo menos 20 caracteres.');
    expect(validateSecret(credential(), 'sk-ant-api03-chave-valida-0001')).toBeNull();
  });

  it('recusa validade no passado e aceita data futura', () => {
    const agora = new Date('2026-06-01T12:00:00Z');
    expect(validateExpiry('', agora)).toBeNull();
    expect(validateExpiry('2026-05-01', agora)).toBe('A validade informada já passou.');
    expect(validateExpiry('nao-e-data', agora)).toBe('Data de validade inválida.');
    expect(validateExpiry('2027-01-01', agora)).toBeNull();
  });

  it('converte a data civil em RFC 3339 e o vazio em nulo', () => {
    expect(expiryToRFC3339('')).toBeNull();
    expect(expiryToRFC3339('  ')).toBeNull();
    expect(expiryToRFC3339('2027-01-01')).toBe('2027-01-01T00:00:00.000Z');
  });

  it('traduz os códigos de erro por campo', () => {
    const errors = credentialApiErrors({ errors: [{ field: 'secret', code: 'too_short' }, { field: 'reason', code: 'required' }] });
    expect(errors['secret']).toBe('Segredo curto demais para esta dependência.');
    expect(errors['reason']).toBe('Campo obrigatório.');
    expect(credentialApiErrors(null)).toEqual({});
    expect(credentialApiErrors({ errors: [{ field: 'secret', code: 'codigo_novo' }] })['secret']).toContain('codigo_novo');
  });
});
