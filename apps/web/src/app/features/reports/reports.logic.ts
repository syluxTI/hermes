/**
 * Relatórios e exportações (`services/api/internal/reports`): formatos, rótulos e regras de tela.
 */
import { Observable, exhaustMap, takeWhile, timer } from 'rxjs';

import { ApiProblem } from '../../core/api';
import { AccentState, formatDate } from '../../ui';
import { ExportType } from '../ledger/ledger.filters';

export interface ReportSource {
  table: string;
  description: string;
  records: number | null;
  file_records: number | null;
  manual_records: number | null;
  integration_records: number | null;
  ingestion_count: number | null;
}

export interface Report {
  id: string;
  report_type: string;
  format: string;
  status: string;
  client_id: string | null;
  company_id: string | null;
  filters: Record<string, unknown>;
  sources: ReportSource[];
  methodology: string;
  limitations: string;
  notes: string | null;
  period_start: string | null;
  period_end: string | null;
  row_count: number | null;
  file_name: string | null;
  file_size: number | null;
  checksum_sha256: string | null;
  failure_reason: string | null;
  requested_by: { id: string; full_name: string };
  requested_at: string;
  generated_at: string | null;
  expires_at: string | null;
  updated_at: string;
  download_available: boolean;
}

export const REPORT_TYPE_LABELS: Readonly<Record<ExportType, string>> = {
  transactions: 'Transações',
  financial_movements: 'Movimentações bancárias',
  payment_fees: 'Taxas',
  staging_records: 'Linhas de staging de uma importação',
};

export const REPORT_FORMAT_LABELS: Readonly<Record<string, string>> = {
  csv: 'CSV',
  xlsx: 'XLSX',
  pdf: 'PDF',
};

export const REPORT_STATUS_LABELS: Readonly<Record<string, string>> = {
  queued: 'Na fila',
  running: 'Gerando',
  ready: 'Pronto',
  failed: 'Falhou',
  expired: 'Expirado',
};

/** Teto de linhas de um PDF (`reports.PDFMaxRows`): acima disso a geração falha e orienta CSV ou XLSX. */
export const PDF_MAX_ROWS = 5000;
export const NOTES_MAX_LENGTH = 2000;
export const POLL_INTERVAL_MS = 2500;

export function reportStatusState(status: string): AccentState {
  switch (status) {
    case 'ready':
      return 'ok';
    case 'failed':
      return 'hot';
    case 'queued':
    case 'running':
      return 'cold';
    default:
      return 'neutral';
  }
}

/** Relatório ainda em geração: a tela continua consultando. */
export function isPending(status: string): boolean {
  return status === 'queued' || status === 'running';
}

export function isExpired(report: Pick<Report, 'status' | 'expires_at'>, now: Date = new Date()): boolean {
  if (report.status === 'expired') {
    return true;
  }
  const at = report.expires_at ? new Date(report.expires_at).getTime() : Number.NaN;
  return !Number.isNaN(at) && at <= now.getTime();
}

/** Download só é oferecido para relatório pronto, não expirado e com arquivo disponível. */
export function canDownload(report: Report, now: Date = new Date()): boolean {
  return report.status === 'ready' && report.download_available && !isExpired(report, now);
}

/** Excluir é do autor ou de quem tem escopo irrestrito (a API devolve 403 para os demais). */
export function canDelete(
  report: Pick<Report, 'requested_by'>,
  principal: { user_id: string; unrestricted_scope: boolean } | null,
): boolean {
  return principal !== null && (principal.unrestricted_scope || principal.user_id === report.requested_by.id);
}

/**
 * Sonda um relatório até ele sair de `queued`/`running`. Emite cada leitura, inclusive a final
 * (`ready`, `failed` ou `expired`), e então completa. Uma leitura lenta não é atropelada pela seguinte.
 */
export function pollReport(load: () => Observable<Report>, intervalMs: number = POLL_INTERVAL_MS): Observable<Report> {
  return timer(0, intervalMs).pipe(
    exhaustMap(() => load()),
    takeWhile((report) => isPending(report.status), true),
  );
}

/** Mensagem de falha de download: 410 e 409 têm causa conhecida e próxima ação. */
export function downloadFailure(problem: ApiProblem): string {
  if (problem.status === 410) {
    return `${problem.detail} O histórico continua registrado, mas o arquivo não existe mais.`;
  }
  if (problem.status === 409) {
    return 'O relatório ainda não está pronto para download. Aguarde a geração terminar.';
  }
  if (problem.status === 403) {
    return 'Seu papel não tem a permissão de exportar dados (reports.export), exigida para baixar relatórios.';
  }
  return problem.detail;
}

export function deleteFailure(problem: ApiProblem): string {
  if (problem.status === 403) {
    return 'Somente quem solicitou o relatório ou um usuário de escopo irrestrito pode excluí-lo.';
  }
  return problem.detail;
}

export function reportPeriod(report: Pick<Report, 'period_start' | 'period_end'>): string {
  if (!report.period_start && !report.period_end) {
    return 'Sem recorte de período';
  }
  return `${report.period_start ? formatDate(report.period_start) : 'início'} a ${
    report.period_end ? formatDate(report.period_end) : 'hoje'
  }`;
}

/** Erros de `POST /exports` vêm com o campo prefixado (`filters.q`): devolve só a chave do filtro. */
export function exportFieldErrors(fields: Readonly<Record<string, string>>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [field, message] of Object.entries(fields)) {
    out[field.startsWith('filters.') ? field.slice('filters.'.length) : field] = message;
  }
  return out;
}
