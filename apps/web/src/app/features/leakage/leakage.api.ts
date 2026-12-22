import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Collection, Query } from '../../core/api';
import { CreateRunBody, DetectorSummary, DetectorsMeta, Finding, FindingDetail, PromoteBody, Run, Summary } from './leakage.model';

export const PAGE_SIZE = 50;

const BASE = '/leakage';

/** Cliente HTTP do vazamento de receita. Só transporte: nenhuma regra de negócio. */
@Injectable({ providedIn: 'root' })
export class LeakageApi {
  private readonly api = inject(ApiService);

  summary(params: Query): Observable<Summary> {
    return this.api.get<Summary>(`${BASE}/summary`, params);
  }

  detectors(params: Query): Observable<Collection<DetectorSummary, DetectorsMeta>> {
    return this.api.get<Collection<DetectorSummary, DetectorsMeta>>(`${BASE}/detectors`, params);
  }

  findings(params: Query, cursor: string | null): Observable<Collection<Finding>> {
    return this.api.get<Collection<Finding>>(`${BASE}/findings`, { ...params, cursor, limit: PAGE_SIZE });
  }

  finding(id: string): Observable<FindingDetail> {
    return this.api.get<FindingDetail>(`${BASE}/findings/${id}`);
  }

  promote(id: string, body: PromoteBody): Observable<FindingDetail> {
    return this.api.post<FindingDetail>(`${BASE}/findings/${id}/promote`, body);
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
}
