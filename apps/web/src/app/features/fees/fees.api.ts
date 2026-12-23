import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';

import { ApiService, Query } from '../../core/api';
import { FeeAnalysis } from './fees.model';

/** Cliente HTTP da análise de taxas. Só transporte: nenhuma regra de negócio. */
@Injectable({ providedIn: 'root' })
export class FeesApi {
  private readonly api = inject(ApiService);

  analysis(params: Query): Observable<FeeAnalysis> {
    return this.api.get<FeeAnalysis>('/fees/analysis', params);
  }
}
