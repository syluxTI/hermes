import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Collection, Query } from '../../core/api';
import {
  CreateRunBody,
  DecisionBody,
  Item,
  ItemDetail,
  ManualMatchBody,
  RecordCandidates,
  RecordHistory,
  RecordKind,
  Run,
  Summary,
} from './reconciliation.model';

export const PAGE_SIZE = 50;

const BASE = '/reconciliation';

/** Segmento de rota de `/records/:kind/...`: a API usa o plural. */
export function recordPath(kind: RecordKind): 'transactions' | 'movements' {
  return kind === 'transaction' ? 'transactions' : 'movements';
}

/** Cliente HTTP da conciliação. Só transporte: nenhuma regra de negócio. */
@Injectable({ providedIn: 'root' })
export class ReconciliationApi {
  private readonly api = inject(ApiService);

  summary(params: Query): Observable<Summary> {
    return this.api.get<Summary>(`${BASE}/summary`, params);
  }

  runs(params: Query, cursor: string | null, limit = PAGE_SIZE): Observable<Collection<Run>> {
    return this.api.get<Collection<Run>>(`${BASE}/runs`, { ...params, cursor, limit });
  }

  /** `silent` é para a sondagem de fundo de uma execução em andamento. */
  run(id: string, silent = false): Observable<Run> {
    return this.api.get<Run>(`${BASE}/runs/${id}`, undefined, { silent });
  }

  createRun(body: CreateRunBody): Observable<Run> {
    return this.api.post<Run>(`${BASE}/runs`, body);
  }

  runItems(runId: string, params: Query, cursor: string | null): Observable<Collection<Item>> {
    return this.api.get<Collection<Item>>(`${BASE}/runs/${runId}/items`, { ...params, cursor, limit: PAGE_SIZE });
  }

  items(params: Query, cursor: string | null): Observable<Collection<Item>> {
    return this.api.get<Collection<Item>>(`${BASE}/items`, { ...params, cursor, limit: PAGE_SIZE });
  }

  reviewQueue(params: Query, cursor: string | null): Observable<Collection<Item>> {
    return this.api.get<Collection<Item>>(`${BASE}/review-queue`, { ...params, cursor, limit: PAGE_SIZE });
  }

  item(id: string): Observable<ItemDetail> {
    return this.api.get<ItemDetail>(`${BASE}/items/${id}`);
  }

  approve(id: string, body: DecisionBody): Observable<ItemDetail> {
    return this.api.post<ItemDetail>(`${BASE}/items/${id}/approve`, body);
  }

  reject(id: string, body: DecisionBody): Observable<ItemDetail> {
    return this.api.post<ItemDetail>(`${BASE}/items/${id}/reject`, body);
  }

  unmatch(id: string, justification: string): Observable<ItemDetail> {
    return this.api.post<ItemDetail>(`${BASE}/items/${id}/unmatch`, { justification });
  }

  manualMatch(body: ManualMatchBody): Observable<ItemDetail> {
    return this.api.post<ItemDetail>(`${BASE}/matches`, body);
  }

  /** Pontuação ao vivo das contrapartes possíveis de um registro (até 20). */
  candidates(kind: RecordKind, id: string): Observable<RecordCandidates> {
    return this.api.get<RecordCandidates>(`${BASE}/records/${recordPath(kind)}/${id}/candidates`);
  }

  history(kind: RecordKind, id: string): Observable<RecordHistory> {
    return this.api.get<RecordHistory>(`${BASE}/records/${recordPath(kind)}/${id}/history`, undefined, { silent: true });
  }
}
