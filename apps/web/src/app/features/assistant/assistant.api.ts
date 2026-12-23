import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Collection, Query } from '../../core/api';
import {
  AiStatus,
  AnalysisRequest,
  ClientRef,
  CompanyRef,
  Consent,
  GrantConsentRequest,
  Proposal,
  Run,
  RunDetail,
  Usage,
} from './assistant.model';

/** Cliente HTTP da camada de IA. Só transporte: nenhuma regra de negócio. */
@Injectable({ providedIn: 'root' })
export class AssistantApi {
  private readonly api = inject(ApiService);

  /** Única rota que responde sem provedor configurado: é ela que diz por que o resto está indisponível. */
  status(): Observable<AiStatus> {
    return this.api.get<AiStatus>('/ai/status');
  }

  consents(clientId: string): Observable<Collection<Consent>> {
    return this.api.get<Collection<Consent>>('/ai/consents', { client_id: clientId });
  }

  grantConsent(body: GrantConsentRequest): Observable<Consent> {
    return this.api.post<Consent>('/ai/consents', body);
  }

  revokeConsent(id: string, reason: string): Observable<Consent> {
    return this.api.post<Consent>(`/ai/consents/${id}/revoke`, { reason });
  }

  requestAnalysis(body: AnalysisRequest): Observable<Run> {
    return this.api.post<Run>('/ai/analyses', body);
  }

  runs(params: Query): Observable<Collection<Run>> {
    return this.api.get<Collection<Run>>('/ai/analyses', params);
  }

  run(id: string): Observable<RunDetail> {
    return this.api.get<RunDetail>(`/ai/analyses/${id}`);
  }

  proposals(params: Query): Observable<Collection<Proposal>> {
    return this.api.get<Collection<Proposal>>('/ai/proposals', params);
  }

  decide(id: string, accept: boolean, justification: string): Observable<Proposal> {
    return this.api.post<Proposal>(`/ai/proposals/${id}/${accept ? 'accept' : 'reject'}`, { justification });
  }

  usage(params: Query): Observable<Usage> {
    return this.api.get<Usage>('/ai/usage', params);
  }

  clients(): Observable<Collection<ClientRef>> {
    return this.api.get<Collection<ClientRef>>('/clients', { limit: 200 }, { silent: true });
  }

  companies(clientId: string): Observable<Collection<CompanyRef>> {
    return this.api.get<Collection<CompanyRef>>('/companies', { client_id: clientId, limit: 200 }, { silent: true });
  }
}
