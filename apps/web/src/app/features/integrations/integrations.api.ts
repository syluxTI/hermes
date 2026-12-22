import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Collection } from '../../core/api';
import {
  AccountOption,
  AuthorizeResult,
  CatalogItem,
  CompanyRef,
  Connection,
  ConnectionListParams,
  CreateConnectionBody,
  IntegrationRecord,
  SyncMode,
  SyncRun,
  TestResult,
  UpdateConnectionBody,
  WebhookEvent,
  WebhookEventDetail,
} from './integrations.models';

interface ReadOptions {
  readonly silent?: boolean;
}

/** Acesso ao navegador isolado para que o redirecionamento do OAuth seja substituível em teste. */
@Injectable({ providedIn: 'root' })
export class BrowserLocation {
  origin(): string {
    return window.location.origin;
  }

  assign(url: string): void {
    window.location.assign(url);
  }
}

/** Único ponto de contato da central de integrações com a API (`/integrations`). */
@Injectable({ providedIn: 'root' })
export class IntegrationsApi {
  private readonly api = inject(ApiService);

  catalog(): Observable<Collection<CatalogItem>> {
    return this.api.get<Collection<CatalogItem>>('/integrations/catalog');
  }

  list(params: ConnectionListParams, cursor: string | null, limit = 50): Observable<Collection<Connection>> {
    return this.api.get<Collection<Connection>>('/integrations', { ...params, cursor, limit });
  }

  get(id: string, options: ReadOptions = {}): Observable<Connection> {
    return this.api.get<Connection>(`/integrations/${id}`, undefined, { silent: options.silent ?? false });
  }

  create(body: CreateConnectionBody): Observable<Connection> {
    return this.api.post<Connection>('/integrations', body);
  }

  update(id: string, body: UpdateConnectionBody): Observable<Connection> {
    return this.api.patch<Connection>(`/integrations/${id}`, body);
  }

  remove(id: string): Observable<void> {
    return this.api.delete<void>(`/integrations/${id}`);
  }

  /** O valor enviado não volta: a resposta é a conexão com os metadados da credencial. */
  setCredential(id: string, kind: string, values: Readonly<Record<string, string>>): Observable<Connection> {
    return this.api.put<Connection>(`/integrations/${id}/credentials/${kind}`, { values });
  }

  // `ApiService.delete` não envia corpo; o motivo é opcional nesta rota e a trilha registra autor e instante.
  revokeWebhookSecret(id: string): Observable<Connection> {
    return this.api.delete<Connection>(`/integrations/${id}/credentials/webhook_secret`);
  }

  authorize(id: string, redirectUri: string): Observable<AuthorizeResult> {
    return this.api.post<AuthorizeResult>(`/integrations/${id}/authorize`, { redirect_uri: redirectUri });
  }

  completeOAuth(state: string, code: string): Observable<TestResult> {
    return this.api.post<TestResult>('/integrations/oauth/complete', { state, code });
  }

  test(id: string): Observable<TestResult> {
    return this.api.post<TestResult>(`/integrations/${id}/test-connection`, {});
  }

  setAccount(id: string, financialAccountId: string | null): Observable<Connection> {
    return this.api.put<Connection>(`/integrations/${id}/account`, { financial_account_id: financialAccountId });
  }

  sync(id: string, mode: SyncMode, from?: string | null): Observable<SyncRun> {
    return this.api.post<SyncRun>(`/integrations/${id}/sync`, from ? { mode, from } : { mode });
  }

  syncs(id: string, cursor: string | null, options: ReadOptions & { readonly limit?: number } = {}): Observable<Collection<SyncRun>> {
    return this.api.get<Collection<SyncRun>>(
      `/integrations/${id}/syncs`,
      { cursor, limit: options.limit ?? 20 },
      { silent: options.silent ?? false },
    );
  }

  records(
    id: string,
    params: { readonly integration_sync_id?: string; readonly webhook_event_id?: string; readonly status?: string },
    cursor: string | null,
    limit = 50,
  ): Observable<Collection<IntegrationRecord>> {
    return this.api.get<Collection<IntegrationRecord>>(`/integrations/${id}/records`, { ...params, cursor, limit });
  }

  webhookEvents(
    id: string,
    params: { readonly status?: string },
    cursor: string | null,
    limit = 20,
  ): Observable<Collection<WebhookEvent>> {
    return this.api.get<Collection<WebhookEvent>>(`/integrations/${id}/webhook-events`, { ...params, cursor, limit });
  }

  webhookEvent(id: string, eventId: string): Observable<WebhookEventDetail> {
    return this.api.get<WebhookEventDetail>(`/integrations/${id}/webhook-events/${eventId}`);
  }

  disconnect(id: string, reason?: string): Observable<Connection> {
    const text = reason?.trim() ?? '';
    return this.api.post<Connection>(`/integrations/${id}/disconnect`, text ? { reason: text } : {});
  }

  suspend(id: string, reason: string): Observable<Connection> {
    return this.api.post<Connection>(`/integrations/${id}/suspend`, { reason: reason.trim() });
  }

  resume(id: string): Observable<Connection> {
    return this.api.post<Connection>(`/integrations/${id}/resume`, {});
  }

  companies(): Observable<Collection<CompanyRef>> {
    return this.api.get<Collection<CompanyRef>>('/companies', { limit: 200 }, { silent: true });
  }

  accounts(companyId: string): Observable<Collection<AccountOption>> {
    return this.api.get<Collection<AccountOption>>(
      '/financial-accounts',
      { company_id: companyId, limit: 200 },
      { silent: true },
    );
  }
}
