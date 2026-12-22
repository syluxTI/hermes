import { Component, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, apiResource } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { PLATFORM_MODULES, PlatformModule } from '../../core/modules/modules.registry';
import {
  HxCard,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxOption,
  HxPageHeader,
  HxSection,
  HxSegmented,
  HxSkeleton,
  formatDate,
  formatDateTime,
  routeFilters,
  todayCivil,
} from '../../ui';
import { FilterFields } from '../ledger/filter-fields';
import { filterOptionsResource, nameLookup } from '../ledger/filter-options';
import { describeFilters } from '../ledger/ledger.filters';
import { DATE_FIELD_LABELS, labelOf } from '../ledger/ledger.models';
import { DashboardChart } from './dashboard-chart';
import {
  CHARTS,
  DASHBOARD_DEFAULTS,
  DashboardFilterState,
  FUTURE_CHARTS,
  PERIOD_SHORTCUTS,
  ShortcutKey,
  Summary,
  activeShortcut,
  dashboardParams,
  interpretIndicator,
  periodShortcut,
} from './dashboard.logic';
import { IndicatorCard } from './indicator-card';

const FILTER_KEYS: readonly string[] = ['client_id', 'company_id', 'financial_account_id', 'date_from', 'currency'];

function sameParams(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

@Component({
  selector: 'app-overview',
  imports: [
    RouterLink, HxPageHeader, HxSection, HxCard, HxFilterBar, HxSegmented, HxSkeleton, HxError, HxEmpty,
    FilterFields, IndicatorCard, DashboardChart,
  ],
  templateUrl: './overview.html',
  styleUrl: './overview.css',
})
export class Overview {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);

  readonly principal = this.auth.principal;

  readonly scopeLabel = computed(() => {
    const current = this.principal();
    if (!current) {
      return '';
    }
    return current.unrestricted_scope
      ? 'Acesso a todos os clientes.'
      : `Carteira restrita a ${current.client_ids.length} cliente(s).`;
  });

  /** O dashboard resume transações: exige a mesma permissão da listagem. */
  protected readonly canRead = computed(() => this.auth.can('transactions.read'));

  protected readonly filterKeys = FILTER_KEYS;
  protected readonly shortcuts = PERIOD_SHORTCUTS;
  protected readonly charts = CHARTS;
  protected readonly futureCharts = FUTURE_CHARTS;

  protected readonly filters = routeFilters<DashboardFilterState>(DASHBOARD_DEFAULTS, { ignoreInCount: ['granularity'] });
  protected readonly options = filterOptionsResource(this.api, () => this.canRead());
  protected readonly params = computed(() => dashboardParams(this.filters.value()), { equal: sameParams });
  protected readonly refresh = signal(0);

  protected readonly summary = apiResource({
    params: () => (this.canRead() ? { query: this.params(), refresh: this.refresh() } : undefined),
    load: ({ query }) => this.api.get<Summary>('/dashboard/summary', query),
  });

  protected readonly meta = computed(() => this.summary.value()?.meta ?? null);
  protected readonly completeness = computed(() => this.meta()?.data_completeness.status ?? null);
  protected readonly reasons = computed(() => this.meta()?.data_completeness.reasons ?? []);
  protected readonly indicators = computed(() => (this.summary.value()?.indicators ?? []).map(interpretIndicator));

  protected readonly activeShortcut = computed(() =>
    activeShortcut(this.filters.value().date_from, this.filters.value().date_to, todayCivil()),
  );

  protected readonly granularities = computed<readonly HxOption[]>(() => [
    { value: '', label: 'Automática' },
    ...(this.options.value()?.granularities ?? []).map((g) => ({ value: g.key, label: g.label })),
  ]);

  protected readonly periodLabel = computed(() => {
    const period = this.meta()?.period;
    if (!period) {
      return '';
    }
    const field = labelOf(DATE_FIELD_LABELS, period.date_field).toLowerCase();
    if (!period.from && !period.to) {
      return `todo o histórico (por ${field})`;
    }
    return `${period.from ? formatDate(period.from, period.from) : 'início'} a ${
      period.to ? formatDate(period.to, period.to) : 'hoje'
    } (por ${field})`;
  });

  /** Filtros aplicados segundo a própria resposta (`meta.filters`), sem o período, que tem linha própria. */
  protected readonly appliedFilters = computed(() =>
    describeFilters(this.meta()?.filters, nameLookup(this.options.value())).filter(
      (line) => !['date_from', 'date_to', 'date_field'].includes(line.key),
    ),
  );

  protected readonly generatedAt = computed(() => formatDateTime(this.meta()?.generated_at));
  protected readonly lastDataAt = computed(() => {
    const at = this.meta()?.last_data_at;
    return at ? formatDateTime(at) : null;
  });

  readonly modules = PLATFORM_MODULES;
  readonly availableCount = computed(() => PLATFORM_MODULES.filter((m) => m.route !== null).length);

  protected can(permission: string): boolean {
    return this.auth.can(permission);
  }

  protected applyShortcut(key: ShortcutKey): void {
    this.filters.set(periodShortcut(key, todayCivil()));
  }

  protected reload(): void {
    this.refresh.update((value) => value + 1);
  }

  isAvailable(module: PlatformModule): boolean {
    return module.route !== null;
  }

  canSee(module: PlatformModule): boolean {
    if (module.permission === null) {
      return true;
    }
    return (this.principal()?.permissions ?? []).includes(module.permission);
  }

  statusLabel(module: PlatformModule): string {
    if (!this.isAvailable(module)) {
      return `Fase ${module.phase}`;
    }
    return this.canSee(module) ? 'disponível' : 'sem permissão';
  }
}
