export type CredentialSource = 'vault' | 'env' | 'none';
export type CredentialStatus = 'configurada' | 'vencida' | 'nao_configurada';

export interface Credential {
  readonly key: string;
  readonly group: string;
  readonly group_label: string;
  readonly label: string;
  readonly description: string;
  readonly env_var: string;
  readonly min_length: number;
  readonly hint: string;
  readonly source: CredentialSource;
  readonly status: CredentialStatus;
  readonly configured: boolean;
  readonly fingerprint: string | null;
  readonly encryption_version: number | null;
  readonly expires_at: string | null;
  readonly configured_at: string | null;
  readonly configured_by: string | null;
  readonly configured_by_id: string | null;
  readonly revoked_at: string | null;
  readonly revoked_by: string | null;
  readonly rotations: number;
  readonly env_present: boolean;
}

export interface CredentialGroup {
  readonly group: string;
  readonly label: string;
  readonly items: Credential[];
}

export function groupCredentials(credentials: readonly Credential[]): CredentialGroup[] {
  const groups: CredentialGroup[] = [];
  const index = new Map<string, CredentialGroup>();
  for (const credential of credentials) {
    let group = index.get(credential.group);
    if (!group) {
      group = { group: credential.group, label: credential.group_label || credential.group, items: [] };
      index.set(credential.group, group);
      groups.push(group);
    }
    group.items.push(credential);
  }
  return groups;
}

export function statusLabel(credential: Pick<Credential, 'status'>): string {
  switch (credential.status) {
    case 'configurada':
      return 'configurada';
    case 'vencida':
      return 'vencida';
    default:
      return 'não configurada';
  }
}

export function statusState(credential: Pick<Credential, 'status'>): 'ok' | 'warn' | 'neutral' {
  switch (credential.status) {
    case 'configurada':
      return 'ok';
    case 'vencida':
      return 'warn';
    default:
      return 'neutral';
  }
}

export function originLabel(credential: Pick<Credential, 'source' | 'env_var'>): string {
  switch (credential.source) {
    case 'vault':
      return 'Valor vindo do cofre.';
    case 'env':
      return `Valor vindo da variável de ambiente ${credential.env_var}. Registrar no cofre passa a ter precedência.`;
    default:
      return `Sem valor no cofre e sem a variável de ambiente ${credential.env_var}.`;
  }
}

export function lastChangeLabel(
  credential: Pick<Credential, 'configured_at' | 'configured_by' | 'revoked_at' | 'revoked_by'>,
  formatAt: (value: string) => string,
): string {
  if (credential.configured_at) {
    return credential.configured_by
      ? `Registrada por ${credential.configured_by} em ${formatAt(credential.configured_at)}.`
      : `Registrada em ${formatAt(credential.configured_at)}.`;
  }
  if (credential.revoked_at) {
    return credential.revoked_by
      ? `Revogada por ${credential.revoked_by} em ${formatAt(credential.revoked_at)}.`
      : `Revogada em ${formatAt(credential.revoked_at)}.`;
  }
  return 'Nunca registrada no cofre.';
}

export function expiryLabel(credential: Pick<Credential, 'expires_at'>, formatAt: (value: string) => string): string | null {
  return credential.expires_at ? `Validade até ${formatAt(credential.expires_at)}.` : null;
}

export function rotationLabel(credential: Pick<Credential, 'rotations'>): string | null {
  if (credential.rotations < 1) {
    return null;
  }
  return credential.rotations === 1 ? '1 versão anterior no histórico.' : `${credential.rotations} versões anteriores no histórico.`;
}

export function validateSecret(credential: Pick<Credential, 'label' | 'min_length'>, secret: string): string | null {
  if (secret === '') {
    return 'Informe o segredo.';
  }
  if (/\s/.test(secret)) {
    return 'O segredo não pode conter espaço nem quebra de linha.';
  }
  if ([...secret].length < credential.min_length) {
    return `O segredo deve ter pelo menos ${credential.min_length} caracteres.`;
  }
  if (secret.length > 4096) {
    return 'O segredo deve ter no máximo 4096 bytes.';
  }
  return null;
}

export function validateExpiry(expiry: string, now: Date): string | null {
  if (expiry === '') {
    return null;
  }
  const at = new Date(expiry);
  if (Number.isNaN(at.getTime())) {
    return 'Data de validade inválida.';
  }
  if (at.getTime() <= now.getTime()) {
    return 'A validade informada já passou.';
  }
  return null;
}

export function expiryToRFC3339(expiry: string): string | null {
  if (expiry.trim() === '') {
    return null;
  }
  const at = new Date(expiry);
  if (Number.isNaN(at.getTime())) {
    return null;
  }
  return at.toISOString();
}

const API_CODES: Readonly<Record<string, string>> = {
  required: 'Campo obrigatório.',
  invalid_value: 'Valor recusado: o segredo não pode conter espaço nem quebra de linha.',
  too_short: 'Segredo curto demais para esta dependência.',
  too_long: 'Segredo longo demais.',
  in_the_past: 'A validade informada já passou.',
  invalid_date: 'Data de validade inválida.',
  unknown_key: 'Credencial desconhecida pelo servidor.',
};

export function credentialApiErrors(body: unknown): Record<string, string> {
  const errors = (body as { errors?: unknown } | null | undefined)?.errors;
  const out: Record<string, string> = {};
  if (!Array.isArray(errors)) {
    return out;
  }
  for (const item of errors as { field?: unknown; code?: unknown }[]) {
    if (typeof item?.field === 'string' && typeof item.code === 'string' && !(item.field in out)) {
      out[item.field] = API_CODES[item.code] ?? `Valor recusado (${item.code}).`;
    }
  }
  return out;
}
