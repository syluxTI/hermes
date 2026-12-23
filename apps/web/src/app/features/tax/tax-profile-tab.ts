import { Component, computed, inject, signal } from '@angular/core';

import { ApiService, Collection, apiResource } from '../../core/api';
import {
  HxBadge, HxCard, HxEmpty, HxError, HxKeyValue, HxKeyValueItem, HxPermission, HxSelect, HxSkeleton,
  formatDateTime, routeFilters,
} from '../../ui';
import { companyLookup } from '../companies/company-lookup';
import { TaxProfileForm } from './tax-profile-form';
import { CurrentProfile, ProfileMode, REGIME_LABELS, TaxProfile, labelOf, validityLabel } from './tax.models';

interface FormRequest {
  readonly mode: ProfileMode;
  readonly base: TaxProfile | null;
}

@Component({
  selector: 'app-tax-profile-tab',
  imports: [HxCard, HxSelect, HxBadge, HxEmpty, HxError, HxSkeleton, HxKeyValue, HxPermission, TaxProfileForm],
  template: `
    <hx-card>
      <hx-select label="Empresa" [options]="companies.options()" [loading]="companies.loading()" [value]="companyId()"
                 (valueChange)="filters.set({ company_id: $event })" placeholder="Escolha a empresa" [hint]="companies.hint()"
                 emptyHint="Nenhuma empresa visível no seu escopo." />
    </hx-card>

    @if (!companyId()) {
      <hx-empty label="Escolha uma empresa" message="O perfil tributário é registrado por empresa, com vigência e origem da informação." />
    } @else {
      <hx-card>
        <div class="head">
          <h2 class="eyebrow">Perfil em vigor hoje</h2>
          <ng-container *hxPermission="'tax.write'">
            @if (history.value(); as rows) {
              <button type="button" class="primary compact" (click)="open(rows.length ? 'supersede' : 'create', inForce())">
                {{ rows.length ? 'Nova versão' : 'Registrar perfil' }}
              </button>
            }
          </ng-container>
        </div>
        @if (current.loading()) {
          <hx-skeleton [count]="3" />
        } @else if (current.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail" />
          <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
        } @else if (current.value(); as now) {
          @if (now.regime === 'undefined') {
            <p class="alert warn" role="note">
              <strong>Regime não definido.</strong>
              {{ now.profile ? 'O perfil em vigor registra o regime como não definido.' : 'Não há perfil tributário em vigor para esta empresa.' }}
              O Hermes não presume regime: enquanto não houver declaração com documento de origem, a análise tributária desta empresa fica sem conclusão.
            </p>
          }
          @if (now.profile; as p) {
            <hx-key-value [items]="facts(p)" [columns]="3" />
          }
        }
      </hx-card>

      <hx-card>
        <h2 class="eyebrow">Histórico de versões</h2>
        @if (history.loading()) {
          <hx-skeleton [count]="3" />
        } @else if (history.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail" />
        } @else if (history.value(); as rows) {
          @if (rows.length === 0) {
            <hx-empty label="Nenhum perfil registrado" message="Esta empresa ainda não tem perfil tributário. Nada é presumido antes do primeiro registro." />
          }
          <ul class="versions">
            @for (p of rows; track p.id) {
              <li class="stack">
                <div class="head">
                  <span>
                    <strong>Versão {{ p.version }}</strong> · {{ regimeLabel(p.regime) }} · {{ validity(p) }}
                  </span>
                  <span class="cluster">
                    @if (p.replaced_at) {
                      <hx-badge label="Substituída por correção" state="neutral" />
                    } @else if (p.in_force) {
                      <hx-badge label="Em vigor" state="ok" />
                    }
                    @if (!p.replaced_at) {
                      <button *hxPermission="'tax.write'" type="button" class="ghost compact" (click)="open('correct', p)">Corrigir</button>
                    }
                  </span>
                </div>
                <p class="micro">
                  Motivo: {{ p.reason }}
                  · Declarado por: {{ p.declared_by_name ?? 'não informado' }}
                  · Documento de origem: {{ p.source_document_title ?? (p.source_document_id ? 'documento fora do seu acesso' : 'nenhum') }}
                  · Registrado por {{ p.created_by_name ?? 'ator não registrado' }} em {{ dateTime(p.created_at) }}
                </p>
              </li>
            }
          </ul>
        }
      </hx-card>
    }

    @if (form(); as request) {
      <app-tax-profile-form [companyId]="companyId()" [companyName]="companies.names().get(companyId()) ?? null"
                            [mode]="request.mode" [base]="request.base" (closed)="form.set(null)" (saved)="onSaved()" />
    }
  `,
  styles: `
    :host {
      display: grid;
      gap: var(--s-4);
    }
    .head {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-2);
    }
    .versions {
      list-style: none;
      margin: 0;
      padding: 0;
      display: grid;
      gap: var(--s-3);
    }
    .versions li + li {
      border-top: 1px solid var(--line);
      padding-top: var(--s-3);
    }
  `,
})
export class TaxProfileTab {
  private readonly api = inject(ApiService);

  protected readonly filters = routeFilters({ company_id: '' });
  protected readonly companies = companyLookup();
  protected readonly companyId = computed(() => this.filters.value().company_id);
  protected readonly form = signal<FormRequest | null>(null);

  protected readonly current = apiResource({
    params: () => this.companyId() || undefined,
    load: (id: string) => this.api.get<CurrentProfile>('/tax/profiles/current', { company_id: id }),
  });

  private readonly historyResource = apiResource({
    params: () => this.companyId() || undefined,
    load: (id: string) => this.api.get<Collection<TaxProfile>>('/tax/profiles', { company_id: id }),
  });

  protected readonly history = {
    loading: this.historyResource.loading,
    error: this.historyResource.error,
    value: computed(() => this.historyResource.value()?.data),
  };

  /** Versão que uma sucessão encerra: a de início mais recente ainda não substituída. */
  protected readonly inForce = computed(() => {
    const live = (this.history.value() ?? []).filter((p) => p.replaced_at === null);
    return live.reduce<TaxProfile | null>((latest, p) => (!latest || p.effective_from > latest.effective_from ? p : latest), null);
  });

  protected regimeLabel(regime: string): string {
    return labelOf(REGIME_LABELS, regime);
  }

  protected validity(p: TaxProfile): string {
    return validityLabel(p.effective_from, p.effective_to);
  }

  protected dateTime(value: string): string {
    return formatDateTime(value);
  }

  protected facts(p: TaxProfile): readonly HxKeyValueItem[] {
    return [
      { label: 'Regime', value: this.regimeLabel(p.regime) },
      { label: 'Vigência', value: this.validity(p) },
      { label: 'Versão', value: String(p.version) },
      { label: 'CNAE principal', value: p.main_cnae, mono: true },
      { label: 'CNAEs secundários', value: p.secondary_cnaes.join(', ') },
      { label: 'Inscrição estadual', value: p.state_registration, mono: true },
      { label: 'Inscrição municipal', value: p.municipal_registration, mono: true },
      { label: 'UF do ICMS', value: p.icms_state },
      { label: 'Município do ISS (IBGE)', value: p.iss_municipality, mono: true },
      { label: 'Classificações fiscais', value: p.classifications.join(', ') },
      { label: 'Retenções', value: p.withholding_notes },
      { label: 'Declarado por', value: p.declared_by_name },
      { label: 'Documento de origem', value: p.source_document_title },
      { label: 'Motivo do registro', value: p.reason },
    ];
  }

  protected open(mode: ProfileMode, base: TaxProfile | null): void {
    this.form.set({ mode, base });
  }

  protected reload(): void {
    this.current.reload();
    this.historyResource.reload();
  }

  protected onSaved(): void {
    this.form.set(null);
    this.reload();
  }
}
