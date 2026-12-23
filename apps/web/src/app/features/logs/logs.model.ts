import { isCivilDate } from '../../ui';

/** Registro da trilha como `GET /activity-logs` devolve; `before`/`after` só vêm no detalhe. */
export interface ActivityLog {
  id: string;
  client_id: string | null;
  client_name: string | null;
  actor_user_id: string | null;
  actor_name: string | null;
  actor_type: string;
  action: string;
  entity_type: string;
  entity_id: string | null;
  ip: string | null;
  user_agent: string | null;
  request_id: string | null;
  occurred_at: string;
  has_details: boolean;
}

export interface ActivityLogDetail extends ActivityLog {
  before: unknown;
  after: unknown;
}

/** Ações gravadas hoje pelos pacotes de `services/api/internal` (busca por `action` no backend). */
const ACTION_LABELS: Readonly<Record<string, string>> = {
  'auth.login': 'Entrou no sistema',
  'auth.login_failed': 'Tentativa de login recusada',
  'auth.logout': 'Saiu do sistema',
  'auth.mfa_enabled': 'Segundo fator ativado',
  'auth.mfa_disabled': 'Segundo fator desativado',
  'auth.mfa_failed': 'Código de segundo fator recusado',
  'auth.mfa_setup_required': 'Matrícula de segundo fator exigida',
  'auth.recovery_codes_issued': 'Códigos de recuperação emitidos',
  'auth.refresh_reuse_detected': 'Reuso de token de sessão detectado',
  'users.created': 'Usuário criado',
  'users.role_granted': 'Papel concedido a usuário',
  'users.role_revoked': 'Papel revogado de usuário',
  'users.status_changed': 'Situação de usuário alterada',
  'clients.created': 'Cliente criado',
  'clients.updated': 'Cliente alterado',
  'clients.deleted': 'Cliente excluído',
  'companies.created': 'Empresa criada',
  'companies.updated': 'Empresa alterada',
  'companies.tax_regime_changed': 'Regime tributário alterado',
  'companies.deleted': 'Empresa excluída',
  'financial_accounts.created': 'Conta financeira criada',
  'financial_accounts.updated': 'Conta financeira alterada',
  'financial_accounts.deleted': 'Conta financeira excluída',
  'transactions.created': 'Transação criada',
  'transactions.updated': 'Transação alterada',
  'transactions.deleted': 'Transação excluída',
  'reports.requested': 'Relatório solicitado',
  'reports.generated': 'Relatório gerado',
  'reports.downloaded': 'Relatório baixado',
  'reports.deleted': 'Relatório excluído',
  'reports.expired': 'Relatório expirado',
  'tasks.retried': 'Tarefa reprocessada',
  'tasks.cancelled': 'Tarefa cancelada',
  'settings.updated': 'Configuração alterada',
  'contracts.created': 'Contrato criado',
  'contracts.updated': 'Contrato alterado',
  'contracts.terminated': 'Contrato encerrado',
  'contracts.amendment_created': 'Aditivo de contrato registrado',
  'contracts.clause_created': 'Cláusula registrada',
  'contracts.clause_superseded': 'Cláusula sucedida por nova versão',
  'contracts.clause_corrected': 'Cláusula corrigida por nova versão',
  'contracts.clause_validated': 'Cláusula validada',
  'contracts.clause_rejected': 'Cláusula rejeitada',
  'contracts.clause_dependents_flagged': 'Dependentes de cláusula marcados como desatualizados',
  'documents.uploaded': 'Documento enviado',
  'documents.version_added': 'Nova versão de documento enviada',
  'documents.updated': 'Dados do documento alterados',
  'documents.downloaded': 'Documento original baixado',
  'documents.text_extracted': 'Texto do documento lido',
  'documents.text_failed': 'Leitura do texto do documento falhou',
  'documents.text_unsupported': 'Documento em formato sem leitura de texto',
  'documents.reprocess_requested': 'Reprocessamento de documento solicitado',
  'documents.extraction_created': 'Extração manual registrada',
  'documents.extraction_confirmed': 'Extração confirmada',
  'documents.extraction_rejected': 'Extração rejeitada',
  'documents.extraction_reverted': 'Decisão sobre extração revertida',
  'documents.purged': 'Conteúdo de documento expurgado por retenção',
  'tax.profile_created': 'Perfil tributário registrado',
  'tax.profile_superseded': 'Perfil tributário sucedido por nova vigência',
  'tax.profile_corrected': 'Perfil tributário corrigido',
  'tax.rule_created': 'Regra tributária cadastrada',
  'tax.rule_superseded': 'Regra tributária sucedida por nova versão',
  'tax.rule_corrected': 'Regra tributária corrigida',
  'tax.rule_verification_changed': 'Verificação de regra tributária alterada',
  'tax.rule_expired': 'Regra tributária expirada',
  'tax.update_assessed': 'Impacto de alteração tributária avaliado',
  'tax.analysis_run': 'Análise tributária executada',
  'audits.created': 'Auditoria criada',
  'audits.updated': 'Auditoria alterada',
  'audits.run_requested': 'Execução de auditoria solicitada',
  'audits.run_completed': 'Execução de auditoria concluída',
  'audits.run_failed': 'Execução de auditoria falhou',
  'audits.approved': 'Auditoria aprovada',
  'audits.rejected': 'Auditoria devolvida para revisão',
  'audits.closed': 'Auditoria encerrada',
  'audits.finding_classified': 'Achado de auditoria classificado',
  'audits.finding_irregularity_confirmed': 'Irregularidade confirmada em achado',
  'audits.finding_approved': 'Achado de auditoria aprovado',
  'audits.finding_rejected': 'Achado de auditoria devolvido',
  'audits.finding_reopened': 'Achado de auditoria reaberto',
  'audits.finding_reevaluated': 'Reavaliação de achado resolvida',
  'audits.evidence_added': 'Evidência anexada ao achado',
  'audits.evidence_revoked': 'Evidência do achado revogada',
  'disputes.created': 'Contestação criada',
  'disputes.updated': 'Contestação alterada',
  'disputes.sent_to_review': 'Contestação enviada para revisão interna',
  'disputes.authorization_requested': 'Autorização de contestação solicitada',
  'disputes.authorization_refused': 'Autorização de contestação recusada',
  'disputes.authorized': 'Contestação autorizada',
  'disputes.submitted': 'Envio de contestação registrado',
  'disputes.response_recorded': 'Resposta de contestação registrada',
  'disputes.note_added': 'Anotação registrada na contestação',
  'disputes.recovery_recorded': 'Valor recuperado registrado',
  'disputes.recovery_reversed': 'Recuperação estornada',
  'disputes.closed': 'Contestação encerrada',
  'leakage.run_requested': 'Detecção de vazamento solicitada',
  'leakage.run_completed': 'Detecção de vazamento concluída',
  'leakage.run_failed': 'Detecção de vazamento falhou',
  'leakage.stage_changed': 'Estágio de achado de vazamento alterado',
  'integrations.created': 'Integração criada',
  'integrations.updated': 'Integração alterada',
  'integrations.credential_set': 'Credencial de integração registrada',
  'integrations.credential_rotated': 'Credencial de integração rotacionada',
  'integrations.credential_revoked': 'Credencial de integração revogada',
  'integrations.account_linked': 'Conta financeira vinculada à integração',
  'integrations.authorization_started': 'Autorização no provedor iniciada',
  'integrations.authorized': 'Autorização no provedor concluída',
  'integrations.authorization_failed': 'Autorização no provedor falhou',
  'integrations.connected': 'Integração conectada (comunicação confirmada)',
  'integrations.test_failed': 'Teste de conexão falhou',
  'integrations.sync_requested': 'Sincronização de integração pedida',
  'integrations.sync_completed': 'Sincronização de integração concluída',
  'integrations.sync_failed': 'Sincronização de integração falhou',
  'integrations.webhook_processed': 'Webhook de integração processado',
  'integrations.suspended': 'Integração suspensa',
  'integrations.resumed': 'Integração reativada',
  'integrations.disconnected': 'Integração desconectada',
  'integrations.deleted': 'Integração excluída',
  'transactions.provider_updated': 'Transação atualizada pelo provedor',
  'reconciliation.run_requested': 'Execução de conciliação solicitada',
  'reconciliation.run_completed': 'Execução de conciliação concluída',
  'reconciliation.run_failed': 'Execução de conciliação falhou',
  'reconciliation.item_approved': 'Resultado de conciliação aprovado',
  'reconciliation.item_rejected': 'Resultado de conciliação rejeitado',
  'reconciliation.candidate_rejected': 'Candidato de conciliação rejeitado',
  'reconciliation.suggestion_approved': 'Sugestão de conciliação aprovada',
  'reconciliation.manual_matched': 'Associação manual de conciliação criada',
  'reconciliation.unmatched': 'Associação de conciliação desfeita',
  'reconciliation.suggestion_queued': 'Sugestão externa enviada à revisão da conciliação',
  'ai.consent_granted': 'Consentimento de IA registrado',
  'ai.consent_revoked': 'Consentimento de IA revogado',
  'ai.analysis_requested': 'Análise de IA solicitada',
  'ai.provider_called': 'Chamada ao provedor de IA',
  'ai.analysis_blocked': 'Análise de IA bloqueada',
  'ai.analysis_failed': 'Análise de IA falhou',
  'ai.proposal_accepted': 'Proposta de IA aceita',
  'ai.proposal_rejected': 'Proposta de IA rejeitada',
};

const AREA_LABELS: Readonly<Record<string, string>> = {
  auth: 'Autenticação',
  users: 'Usuários',
  clients: 'Clientes',
  companies: 'Empresas',
  financial_accounts: 'Contas financeiras',
  transactions: 'Transações',
  reports: 'Relatórios',
  tasks: 'Tarefas',
  settings: 'Configurações',
  contracts: 'Contratos',
  documents: 'Documentos',
  tax: 'Tributação',
  integrations: 'Integrações',
  reconciliation: 'Conciliação',
  ai: 'Assistente (IA)',
};

const ENTITY_LABELS: Readonly<Record<string, string>> = {
  user: 'Usuário',
  session: 'Sessão',
  client: 'Cliente',
  company: 'Empresa',
  financial_account: 'Conta financeira',
  transaction: 'Transação',
  report: 'Relatório',
  task: 'Tarefa',
  instance_setting: 'Configuração',
  contract: 'Contrato',
  contract_clause: 'Cláusula de contrato',
  document: 'Documento',
  tax_profile: 'Perfil tributário',
  tax_rule: 'Regra tributária',
  tax_update: 'Alteração tributária',
  tax_analysis: 'Análise tributária',
  integration: 'Integração',
  reconciliation_run: 'Execução de conciliação',
  reconciliation_item: 'Resultado de conciliação',
  audit: 'Auditoria',
  audit_finding: 'Achado de auditoria',
  dispute: 'Contestação',
  leakage_run: 'Detecção de vazamento',
  leakage_finding: 'Achado de vazamento',
  ai_consent: 'Consentimento de IA',
  ai_run: 'Análise de IA',
  ai_proposal: 'Proposta de IA',
};

const ACTOR_TYPE_LABELS: Readonly<Record<string, string>> = {
  user: 'Usuário',
  system: 'Sistema',
  worker: 'Worker',
  integration: 'Integração',
  ai: 'IA',
};

export const KNOWN_ENTITY_TYPES: readonly string[] = Object.keys(ENTITY_LABELS);

/** Rótulo legível da ação; ação que a tela não conhece aparece pelo código. */
export function actionLabel(action: string): string {
  return ACTION_LABELS[action] ?? action;
}

export function isKnownAction(action: string): boolean {
  return action in ACTION_LABELS;
}

export function entityLabel(entityType: string): string {
  return ENTITY_LABELS[entityType] ?? entityType;
}

export function actorTypeLabel(actorType: string): string {
  return ACTOR_TYPE_LABELS[actorType] ?? actorType;
}

/**
 * Quem agiu: o nome do usuário quando há; senão o tipo do ator (sistema, worker, integração, IA).
 * Usuário sem nome resolvido (conta removida) aparece como "Usuário" — nunca com nome inventado.
 */
export function actorLabel(log: Pick<ActivityLog, 'actor_name' | 'actor_type'>): string {
  const name = (log.actor_name ?? '').trim();
  if (name !== '' && log.actor_type === 'user') {
    return name;
  }
  const type = actorTypeLabel(log.actor_type);
  return name !== '' ? `${type} (${name})` : type;
}

export interface ActionOption {
  readonly value: string;
  readonly label: string;
}

/**
 * Opções do filtro de ação. O backend filtra por prefixo: `auth.` traz toda a área, e o código
 * completo traz uma ação só.
 */
export function actionOptions(): ActionOption[] {
  const out: ActionOption[] = [];
  for (const area of Object.keys(AREA_LABELS)) {
    out.push({ value: `${area}.`, label: `${AREA_LABELS[area]} · todas` });
    for (const action of Object.keys(ACTION_LABELS)) {
      if (action.startsWith(`${area}.`)) {
        out.push({ value: action, label: `${AREA_LABELS[area]} · ${ACTION_LABELS[action]}` });
      }
    }
  }
  return out;
}

/** Filtros da tela, como ficam na query string. `open` é o registro aberto no painel, não um filtro. */
export interface LogFilters extends Record<string, string> {
  entity_type: string;
  entity_id: string;
  actor_user_id: string;
  action: string;
  client_id: string;
  date_from: string;
  date_to: string;
  open: string;
}

export const LOG_FILTER_DEFAULTS: LogFilters = {
  entity_type: '',
  entity_id: '',
  actor_user_id: '',
  action: '',
  client_id: '',
  date_from: '',
  date_to: '',
  open: '',
};

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(value: string): boolean {
  return UUID.test(value.trim());
}

/**
 * Parâmetros de `GET /activity-logs`. `entity_id` e `action` são texto livre (a chave de uma
 * configuração é um `entity_id` válido); UUID malformado e data inválida são descartados para um
 * link antigo não virar erro 422.
 */
export function logQuery(filters: LogFilters): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of ['entity_type', 'entity_id', 'action'] as const) {
    const text = filters[key].trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  for (const key of ['actor_user_id', 'client_id'] as const) {
    if (isUuid(filters[key])) {
      out[key] = filters[key].trim();
    }
  }
  const from = isCivilDate(filters.date_from) ? filters.date_from : '';
  const to = isCivilDate(filters.date_to) ? filters.date_to : '';
  if (from !== '' && to !== '' && from > to) {
    return out;
  }
  if (from !== '') {
    out['date_from'] = from;
  }
  if (to !== '') {
    out['date_to'] = to;
  }
  return out;
}

export function sameQuery(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

/** Query params do link "ver trilha deste registro" que outras telas apontam para `/logs`. */
export function trailLink(entityType: string, entityId: string): Record<string, string> {
  return { entity_type: entityType, entity_id: entityId };
}
