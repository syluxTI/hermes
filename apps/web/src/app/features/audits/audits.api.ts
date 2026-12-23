import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Collection, Query } from '../../core/api';
import {
  Audit,
  ClassifyBody,
  CloseDisputeBody,
  CreateAuditBody,
  CreateDisputeBody,
  Dispute,
  DisputeDetailData,
  DisputeEventBody,
  EvidenceBody,
  Finding,
  FindingDetailData,
  RecoveryBody,
  SubmitBody,
  UpdateDisputeBody,
} from './audits.model';

export const PAGE_SIZE = 50;

/** Cliente HTTP de auditorias, achados e contestações. Só transporte: nenhuma regra de negócio. */
@Injectable({ providedIn: 'root' })
export class AuditsApi {
  private readonly api = inject(ApiService);

  /* ---------------------------------------------------------------- auditorias */

  audits(params: Query, cursor: string | null): Observable<Collection<Audit>> {
    return this.api.get<Collection<Audit>>('/audits', { ...params, cursor, limit: PAGE_SIZE });
  }

  /** `silent` é para a sondagem de fundo de uma auditoria na fila ou em execução. */
  audit(id: string, silent = false): Observable<Audit> {
    return this.api.get<Audit>(`/audits/${id}`, undefined, { silent });
  }

  createAudit(body: CreateAuditBody): Observable<Audit> {
    return this.api.post<Audit>('/audits', body);
  }

  runAudit(id: string): Observable<Audit> {
    return this.api.post<Audit>(`/audits/${id}/run`);
  }

  approveAudit(id: string, note: string): Observable<Audit> {
    return this.api.post<Audit>(`/audits/${id}/approve`, note === '' ? {} : { note });
  }

  rejectAudit(id: string, reason: string): Observable<Audit> {
    return this.api.post<Audit>(`/audits/${id}/reject`, { reason });
  }

  closeAudit(id: string, reason: string): Observable<Audit> {
    return this.api.post<Audit>(`/audits/${id}/close`, reason === '' ? {} : { reason });
  }

  auditFindings(auditId: string, params: Query, cursor: string | null): Observable<Collection<Finding>> {
    return this.api.get<Collection<Finding>>(`/audits/${auditId}/findings`, { ...params, cursor, limit: PAGE_SIZE });
  }

  /* -------------------------------------------------------------------- achados */

  finding(id: string): Observable<FindingDetailData> {
    return this.api.get<FindingDetailData>(`/findings/${id}`);
  }

  classify(id: string, body: ClassifyBody): Observable<FindingDetailData> {
    return this.api.patch<FindingDetailData>(`/findings/${id}/classification`, body);
  }

  approveFinding(id: string, note: string): Observable<FindingDetailData> {
    return this.api.post<FindingDetailData>(`/findings/${id}/approve`, note === '' ? {} : { note });
  }

  /** Devolve o achado ao revisor. */
  rejectFinding(id: string, reason: string): Observable<FindingDetailData> {
    return this.api.post<FindingDetailData>(`/findings/${id}/reject`, { reason });
  }

  reopenFinding(id: string, reason: string): Observable<FindingDetailData> {
    return this.api.post<FindingDetailData>(`/findings/${id}/reopen`, { reason });
  }

  resolveReevaluation(id: string, note: string): Observable<FindingDetailData> {
    return this.api.post<FindingDetailData>(`/findings/${id}/reevaluation/resolve`, { note });
  }

  addEvidence(id: string, body: EvidenceBody): Observable<FindingDetailData> {
    return this.api.post<FindingDetailData>(`/findings/${id}/evidences`, body);
  }

  /** Revoga (não apaga). O motivo vai na query string, que o handler aceita no lugar do corpo do DELETE. */
  revokeEvidence(id: string, evidenceId: string, reason: string): Observable<FindingDetailData> {
    return this.api.delete<FindingDetailData>(`/findings/${id}/evidences/${evidenceId}`, { query: { reason } });
  }

  /* --------------------------------------------------------------- contestações */

  disputes(params: Query, cursor: string | null): Observable<Collection<Dispute>> {
    return this.api.get<Collection<Dispute>>('/disputes', { ...params, cursor, limit: PAGE_SIZE });
  }

  dispute(id: string): Observable<DisputeDetailData> {
    return this.api.get<DisputeDetailData>(`/disputes/${id}`);
  }

  createDispute(body: CreateDisputeBody): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>('/disputes', body);
  }

  updateDispute(id: string, body: UpdateDisputeBody): Observable<DisputeDetailData> {
    return this.api.patch<DisputeDetailData>(`/disputes/${id}`, body);
  }

  sendToReview(id: string, note: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/review`, note === '' ? {} : { note });
  }

  requestAuthorization(id: string, note: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/request-authorization`, note === '' ? {} : { note });
  }

  authorize(id: string, note: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/authorize`, note === '' ? {} : { note });
  }

  refuseAuthorization(id: string, reason: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/refuse-authorization`, { reason });
  }

  /** REGISTRA um envio feito por uma pessoa fora do sistema. O Hermes não envia nada. */
  recordSubmission(id: string, body: SubmitBody): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/submit`, body);
  }

  addEvent(id: string, body: DisputeEventBody): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/events`, body);
  }

  /** A mesma chave em todas as tentativas do mesmo formulário: reenviar não duplica a recuperação. */
  recordRecovery(id: string, body: RecoveryBody, idempotencyKey: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/recovery`, body, { idempotencyKey });
  }

  reverseRecovery(id: string, recoveryId: string, reason: string): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/recoveries/${recoveryId}/reverse`, { reason });
  }

  closeDispute(id: string, body: CloseDisputeBody): Observable<DisputeDetailData> {
    return this.api.post<DisputeDetailData>(`/disputes/${id}/close`, body);
  }
}
