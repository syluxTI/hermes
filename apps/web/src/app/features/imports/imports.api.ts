import { HttpErrorResponse } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable, map } from 'rxjs';

import { ApiService, Collection, DownloadedFile, UploadEvent } from '../../core/api';
import {
  AccountRef,
  ClientRef,
  CommitBody,
  CommitResult,
  CompanyRef,
  ExportFormat,
  ExportReport,
  Ingestion,
  IngestionListParams,
  IngestionResult,
  IngestionTarget,
  Mapping,
  Preview,
  StagingPage,
} from './imports.models';

export interface UploadRequest {
  readonly target: IngestionTarget;
  readonly companyId: string;
  /** Obrigatória quando o destino é extrato bancário; ignorada se vazia. */
  readonly accountId?: string | null;
  readonly files: readonly File[];
}

/** Monta o multipart de `POST /ingestions` (campo repetido `files`, na ordem recebida). */
export function buildUploadForm(request: UploadRequest): FormData {
  const form = new FormData();
  form.set('company_id', request.companyId);
  form.set('target', request.target);
  if (request.accountId) {
    form.set('financial_account_id', request.accountId);
  }
  for (const file of request.files) {
    form.append('files', file, file.name);
  }
  return form;
}

export interface ApiIssue {
  readonly field: string;
  readonly code: string;
  /** Mensagem em português que a API de ingestão manda por campo (além do `code`). */
  readonly message: string;
}

/** Problemas por campo de um 422 da ingestão, com a mensagem do backend preservada. */
export function issuesOf(error: unknown): ApiIssue[] {
  if (!(error instanceof HttpErrorResponse)) {
    return [];
  }
  const errors = (error.error as { errors?: unknown } | null)?.errors;
  if (!Array.isArray(errors)) {
    return [];
  }
  const out: ApiIssue[] = [];
  for (const item of errors as { field?: unknown; code?: unknown; message?: unknown }[]) {
    if (typeof item?.code === 'string') {
      out.push({
        field: typeof item.field === 'string' ? item.field : '',
        code: item.code,
        message: typeof item.message === 'string' ? item.message : '',
      });
    }
  }
  return out;
}

/**
 * Único ponto de contato da feature de importação com a API: toda rota, método, corpo e cabeçalho
 * do contrato de ingestão ficam aqui, para que um ajuste de contrato tenha um só lugar.
 */
@Injectable({ providedIn: 'root' })
export class ImportsApi {
  private readonly api = inject(ApiService);

  list(
    params: IngestionListParams,
    cursor: string | null,
    options: { readonly limit?: number; readonly silent?: boolean } = {},
  ): Observable<Collection<Ingestion>> {
    return this.api.get<Collection<Ingestion>>(
      '/ingestions',
      { ...params, cursor, limit: options.limit ?? 50 },
      { silent: options.silent ?? false },
    );
  }

  get(id: string, options: { readonly silent?: boolean } = {}): Observable<Ingestion> {
    return this.api.get<Ingestion>(`/ingestions/${id}`, undefined, { silent: options.silent ?? false });
  }

  /** Envia arquivos; emite progresso real e, ao fim, um resultado por arquivo na ordem enviada. */
  upload(request: UploadRequest): Observable<UploadEvent<IngestionResult[]>> {
    return this.api.upload<{ data: IngestionResult[] | null }>('/ingestions', buildUploadForm(request)).pipe(
      map(
        (event): UploadEvent<IngestionResult[]> =>
          event.kind === 'done' ? { kind: 'done', body: event.body?.data ?? [] } : event,
      ),
    );
  }

  preview(id: string): Observable<Preview> {
    return this.api.get<Preview>(`/ingestions/${id}/preview`);
  }

  saveMapping(id: string, mapping: Mapping): Observable<Ingestion> {
    return this.api.put<Ingestion>(`/ingestions/${id}/mapping`, mapping);
  }

  validate(id: string): Observable<Ingestion> {
    return this.api.post<Ingestion>(`/ingestions/${id}/validate`, {});
  }

  staging(
    id: string,
    params: { readonly validation_status?: string },
    cursor: string | null,
    limit = 50,
  ): Observable<StagingPage> {
    return this.api.get<StagingPage>(`/ingestions/${id}/staging`, {
      validation_status: params.validation_status,
      cursor,
      limit,
    });
  }

  /** `idempotencyKey` é obrigatória e vem de `CommitAttempts`: a mesma chave em todo reenvio. */
  commit(id: string, body: CommitBody, idempotencyKey: string): Observable<CommitResult> {
    return this.api.post<CommitResult>(
      `/ingestions/${id}/commit`,
      { confirm_ocr: body.confirm_ocr, include_warnings: body.include_warnings },
      { idempotencyKey },
    );
  }

  reprocess(id: string): Observable<Ingestion> {
    return this.api.post<Ingestion>(`/ingestions/${id}/reprocess`, {});
  }

  discard(id: string): Observable<void> {
    return this.api.delete<void>(`/ingestions/${id}`);
  }

  /** Pede a exportação do staging; o relatório é gerado em segundo plano. */
  exportStaging(
    ingestionId: string,
    format: ExportFormat,
    validationStatus?: string | null,
  ): Observable<ExportReport> {
    const filters: Record<string, string> = { ingestion_id: ingestionId };
    if (validationStatus) {
      filters['validation_status'] = validationStatus;
    }
    return this.api.post<ExportReport>('/exports', { type: 'staging_records', format, filters });
  }

  exportStatus(reportId: string): Observable<ExportReport> {
    return this.api.get<ExportReport>(`/exports/${reportId}`, undefined, { silent: true });
  }

  downloadExport(reportId: string, fallbackName: string): Observable<DownloadedFile> {
    return this.api.downloadAndSave(`/exports/${reportId}/download`, undefined, fallbackName);
  }

  clients(): Observable<Collection<ClientRef>> {
    return this.api.get<Collection<ClientRef>>('/clients', { limit: 200 }, { silent: true });
  }

  companies(params: { readonly client_id?: string } = {}): Observable<Collection<CompanyRef>> {
    return this.api.get<Collection<CompanyRef>>('/companies', { ...params, limit: 200 }, { silent: true });
  }

  accounts(params: { readonly company_id?: string } = {}): Observable<Collection<AccountRef>> {
    return this.api.get<Collection<AccountRef>>('/financial-accounts', { ...params, limit: 200 }, { silent: true });
  }

  company(id: string): Observable<CompanyRef> {
    return this.api.get<CompanyRef>(`/companies/${id}`, undefined, { silent: true });
  }

  account(id: string): Observable<AccountRef> {
    return this.api.get<AccountRef>(`/financial-accounts/${id}`, undefined, { silent: true });
  }
}
