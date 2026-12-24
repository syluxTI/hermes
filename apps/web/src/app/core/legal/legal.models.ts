export type LegalKind = 'terms_of_use' | 'privacy_policy' | 'cookie_policy';
export type LegalSlug = 'termos' | 'privacidade' | 'cookies';
export type AcceptanceContext = 'first_access' | 'new_version' | 'settings';
export type CookieDecision = 'accepted_all' | 'rejected_optional' | 'custom' | 'withdrawn';

export interface LegalDocument {
  readonly id: string;
  readonly kind: LegalKind;
  readonly kind_label: string;
  readonly slug: LegalSlug;
  readonly version: string;
  readonly title: string;
  readonly summary: string;
  readonly body?: string;
  readonly content_sha256: string;
  readonly requires_acceptance: boolean;
  readonly effective_from: string;
  readonly published_at: string;
  readonly retired_at: string | null;
  readonly counsel_reviewed_at: string | null;
  readonly counsel_reviewed_by: string | null;
}

export interface LegalPending {
  readonly kind: LegalKind;
  readonly kind_label: string;
  readonly slug: LegalSlug;
  readonly version: string;
  readonly title: string;
  readonly summary: string;
  readonly content_sha256: string;
  readonly reason: 'first_access' | 'new_version';
}

export interface LegalAcceptance {
  readonly id: string;
  readonly kind: LegalKind;
  readonly kind_label: string;
  readonly version: string;
  readonly content_sha256: string;
  readonly context: string;
  readonly accepted_at: string;
  readonly ip: string | null;
  readonly user_agent: string | null;
  readonly current: boolean;
}

export interface AcceptanceState {
  readonly pending: readonly LegalPending[];
  readonly accepted: readonly LegalAcceptance[];
}

export interface CookieItem {
  readonly name: string;
  readonly storage: string;
  readonly category: string;
  readonly purpose: string;
  readonly duration: string;
  readonly essential: boolean;
  readonly why?: string;
}

export interface CookieCategory {
  readonly key: string;
  readonly label: string;
  readonly description: string;
  readonly optional: boolean;
  readonly effect: string;
  readonly items: readonly CookieItem[];
}

export interface CookieConsent {
  readonly id: string;
  readonly visitor_id: string;
  readonly user_id: string | null;
  readonly policy_version: string;
  readonly decision: CookieDecision;
  readonly necessary: boolean;
  readonly preferences: boolean;
  readonly recorded_at: string;
  readonly superseded_at: string | null;
  readonly ip: string | null;
  readonly user_agent: string | null;
}

export interface CookieState {
  readonly policy_version: string;
  readonly policy_sha256: string;
  readonly categories: readonly CookieCategory[];
  readonly consent: CookieConsent | null;
  readonly needs_decision: boolean;
}

export const PREFERENCES_CATEGORY = 'preferences';
export const NECESSARY_CATEGORY = 'necessary';

export function decisionLabel(decision: CookieDecision | null | undefined): string {
  switch (decision) {
    case 'accepted_all':
      return 'Aceitou todos os itens';
    case 'rejected_optional':
      return 'Recusou o que é opcional';
    case 'custom':
      return 'Escolheu categoria por categoria';
    case 'withdrawn':
      return 'Revogou o consentimento';
    default:
      return 'Sem manifestação registrada';
  }
}

export function reasonLabel(reason: LegalPending['reason']): string {
  return reason === 'first_access' ? 'Primeiro acesso: você ainda não aceitou este documento.' : 'Versão nova publicada depois do seu último aceite.';
}

export function contextLabel(context: string): string {
  switch (context) {
    case 'first_access':
      return 'primeiro acesso';
    case 'new_version':
      return 'versão nova';
    case 'settings':
      return 'configurações';
    default:
      return context;
  }
}

export function storageLabel(storage: string): string {
  switch (storage) {
    case 'cookie':
      return 'Cookie';
    case 'local_storage':
      return 'Armazenamento local';
    case 'session_storage':
      return 'Armazenamento de sessão';
    default:
      return storage;
  }
}
