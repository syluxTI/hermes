import { Component, effect, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, Collection, cursorList, problemOf } from '../../core/api';
import { HxBadge, HxCard, HxCheckbox, HxEmpty, HxError, HxField, HxLoadMore, HxPermission, HxSkeleton, ToastService, formatDateTime } from '../../ui';
import { CHANGE_TYPE_LABELS, TaxUpdate, labelOf } from './tax.models';

@Component({
  selector: 'app-tax-updates-tab',
  imports: [RouterLink, HxCard, HxCheckbox, HxEmpty, HxError, HxSkeleton, HxBadge, HxField, HxLoadMore, HxPermission],
  template: `
    <hx-card>
      <p class="micro">
        Alterações em regras cadastradas: nova versão, correção, mudança de verificação e vigência expirada sem sucessora.
        O Hermes registra o que mudou na própria base; não monitora fontes oficiais nem avalia impacto por conta própria.
      </p>
      <hx-checkbox label="Só as que aguardam avaliação de impacto" [checked]="pending()" (checkedChange)="pending.set($event)" />
    </hx-card>

    @if (list.loading()) {
      <hx-card><hx-skeleton [count]="4" /></hx-card>
    } @else if (list.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail" />
      <button type="button" class="ghost compact" (click)="list.reload()">Tentar de novo</button>
    } @else if (list.isEmpty()) {
      <hx-empty label="Nenhuma alteração registrada"
                [message]="pending() ? 'Nenhuma alteração aguarda avaliação de impacto.' : 'Nenhuma regra cadastrada foi alterada ou expirou até agora.'" />
    }

    @for (u of list.items(); track u.id) {
      <hx-card>
        <div class="stack">
          <div class="head">
            <span>
              <a [routerLink]="['/tributacao/regras', u.tax_rule_id]"><strong>{{ u.rule_title }}</strong></a>
              <span class="micro"> · <span class="mono">{{ u.rule_key }}</span> · versão {{ u.rule_version }}</span>
            </span>
            <span class="cluster">
              <hx-badge [label]="typeLabel(u.change_type)" state="cold" />
              <hx-badge [label]="u.reviewed_at ? 'Impacto avaliado' : 'Aguarda avaliação'" [state]="u.reviewed_at ? 'ok' : 'warn'" />
            </span>
          </div>
          <p>{{ u.summary }}</p>
          <p class="micro">
            Detectada em {{ dateTime(u.detected_at) }}
            · {{ u.notification_sent_at ? 'Responsáveis notificados em ' + dateTime(u.notification_sent_at) : 'Sem notificação enviada' }}
            · Análises anteriores afetadas:
            {{ u.affected_analysis_count === null ? 'total não disponível para a sua carteira' : u.affected_analysis_count }}
          </p>
          @if (u.affected_companies.length) {
            <p class="micro">Empresas com análise que usou esta regra (no seu escopo): {{ companyNames(u) }}</p>
          } @else {
            <p class="micro">Nenhuma empresa do seu escopo tem análise que usou esta regra.</p>
          }

          @if (u.impact_assessment) {
            <p class="alert ok" role="note">
              <strong>Avaliação de impacto</strong> ({{ u.reviewed_by_name ?? 'ator não registrado' }}, {{ dateTime(u.reviewed_at!) }}):
              {{ u.impact_assessment }}
            </p>
          } @else {
            <ng-container *hxPermission="'tax.write'">
              @if (assessing() === u.id) {
                <form class="stack" (submit)="assess($event, u)" novalidate>
                  <hx-field label="Avaliação de impacto" [(value)]="text" [multiline]="true" [rows]="3" [required]="true" [maxlength]="4000"
                            [error]="error()" hint="Conclusão humana sobre o efeito da alteração. Fica registrada com seu nome e não pode ser reescrita." />
                  <div class="cluster">
                    <button type="button" class="ghost compact" (click)="assessing.set(null)">Cancelar</button>
                    <button type="submit" class="primary compact" [disabled]="saving()">{{ saving() ? 'Salvando…' : 'Registrar avaliação' }}</button>
                  </div>
                </form>
              } @else {
                <div><button type="button" class="ghost compact" (click)="start(u)">Avaliar impacto</button></div>
              }
            </ng-container>
          }
        </div>
      </hx-card>
    }

    <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                  [error]="list.moreError()?.detail ?? null" noun="alteração(ões)" (more)="list.loadMore()" />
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
    p {
      margin: 0;
    }
  `,
})
export class TaxUpdatesTab {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  protected readonly pending = signal(false);
  protected readonly assessing = signal<string | null>(null);
  protected readonly text = signal('');
  protected readonly error = signal<string | null>(null);
  protected readonly saving = signal(false);

  protected readonly list = cursorList<TaxUpdate, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<TaxUpdate>>('/tax/updates', { ...params, cursor, limit: 30 }),
  );

  constructor() {
    effect(() => this.list.reload(this.pending() ? { pending: 'true' } : {}));
  }

  protected typeLabel(type: string): string {
    return labelOf(CHANGE_TYPE_LABELS, type);
  }

  protected dateTime(value: string): string {
    return formatDateTime(value);
  }

  protected companyNames(update: TaxUpdate): string {
    return update.affected_companies.map((company) => company.legal_name).join('; ');
  }

  protected start(update: TaxUpdate): void {
    this.text.set('');
    this.error.set(null);
    this.assessing.set(update.id);
  }

  protected assess(event: Event, update: TaxUpdate): void {
    event.preventDefault();
    const text = this.text().trim();
    if (text === '') {
      this.error.set('Escreva a avaliação de impacto.');
      return;
    }
    if (this.saving()) {
      return;
    }
    this.saving.set(true);
    this.error.set(null);
    this.api.post<TaxUpdate>(`/tax/updates/${update.id}/assess`, { impact_assessment: text }).subscribe({
      next: (saved) => {
        this.saving.set(false);
        this.assessing.set(null);
        this.list.replace(saved);
        this.toast.push('Avaliação de impacto registrada.', 'ok');
      },
      error: (failure: unknown) => {
        const problem = problemOf(failure);
        this.saving.set(false);
        this.error.set(problem.fields['impact_assessment'] ?? problem.detail);
      },
    });
  }
}
