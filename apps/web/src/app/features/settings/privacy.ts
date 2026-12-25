import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';

import { ApiProblem, ApiService, apiResource, problemOf } from '../../core/api';
import { formatDateTime } from '../../core/format';
import {
  AcceptanceState,
  CookieCategory,
  CookieConsent,
  CookieDecision,
  LegalAcceptance,
  NECESSARY_CATEGORY,
  PREFERENCES_CATEGORY,
  contextLabel,
  decisionLabel,
  storageLabel,
} from '../../core/legal/legal.models';
import { LegalService } from '../../core/legal/legal.service';
import { SETTINGS_TABS } from '../../core/modules/modules.registry';
import { ThemeService } from '../../core/theme/theme.service';
import {
  HxBadge,
  HxCard,
  HxColumn,
  HxConfirm,
  HxDataTable,
  HxPageHeader,
  HxSkeleton,
  HxTabs,
  HxToggle,
  ToastService,
} from '../../ui';

@Component({
  selector: 'app-privacy',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxPageHeader, HxTabs, HxCard, HxBadge, HxConfirm, HxDataTable, HxSkeleton, HxToggle],
  template: `
    <hx-page-header
      eyebrow="Sua conta"
      title="Privacidade e cookies"
      lead="A decisão vigente sobre cookies, todo o histórico de manifestações e os documentos legais que você já aceitou. Mudar de ideia não apaga o registro anterior: ele é aposentado e permanece como histórico auditável."
    >
      <button type="button" class="ghost compact" [disabled]="saving()" (click)="refresh()">Recarregar</button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Configurações" />

    <hx-card>
      <section class="block" aria-label="Decisão vigente sobre cookies">
        <h2>Decisão vigente</h2>

        @if (legal.cookieLoading() && !state()) {
          <hx-skeleton [count]="3" />
        } @else if (legal.cookieProblem(); as problem) {
          <p class="alert" role="alert">{{ problem.detail }}</p>
        } @else if (consent(); as decision) {
          <div class="cluster">
            <hx-badge [label]="label(decision.decision)" [state]="decision.preferences ? 'ok' : 'neutral'" />
            <span class="tag grid">política {{ decision.policy_version }}</span>
          </div>
          <p class="line">Registrada em {{ when(decision.recorded_at) }}.</p>
          <p class="line">
            Preferências: {{ decision.preferences ? 'aceitas' : 'recusadas' }} · Estritamente necessários: sempre
            ativos, por construção.
          </p>
          <p class="line">
            {{
              themes.remembered()
                ? 'O tema escolhido está sendo gravado neste navegador.'
                : 'O tema não está sendo gravado: o sistema segue a preferência de cor do seu sistema operacional.'
            }}
          </p>
        } @else {
          <p class="line">Nenhuma manifestação sua está registrada ainda. O aviso de cookies continuará sendo exibido.</p>
        }

        @if (needsDecision()) {
          <p class="alert cold" role="status">
            Há uma versão nova da Política de Cookies. O aviso será exibido até que você se manifeste sobre ela.
          </p>
        }

        @if (problem(); as failure) {
          <p class="alert" role="alert">{{ failure.detail }}</p>
        }

        @if (preferencesCategory(); as category) {
          <div class="choice">
            <hx-toggle
              [checked]="preferencesOn()"
              (checkedChange)="setPreferences($event)"
              [disabled]="saving()"
              [label]="category.label"
              name="cookie-preferences"
            />
            <p class="line">{{ category.description }}</p>
            <p class="effect">{{ category.effect }}</p>
            <ul class="items">
              @for (item of category.items; track item.name) {
                <li>
                  <span class="mono">{{ item.name }}</span> · {{ storage(item.storage) }} · {{ item.purpose }} ·
                  {{ item.duration }}
                </li>
              }
            </ul>
          </div>
        }

        @if (necessaryCategory(); as category) {
          <div class="choice">
            <div class="cluster">
              <hx-toggle [checked]="true" [disabled]="true" [label]="category.label" name="cookie-necessary" />
              <span class="tag grid">sempre ativa</span>
            </div>
            <p class="line">{{ category.description }}</p>
            <p class="effect">{{ category.effect }}</p>
          </div>
        }

        <div class="actions">
          <button type="button" class="primary compact" [disabled]="saving()" (click)="send('accepted_all', true)">
            Aceitar tudo
          </button>
          <button
            type="button"
            class="ghost compact"
            [disabled]="saving() || !consent()"
            (click)="confirming.set(true)"
          >
            Revogar consentimento
          </button>
        </div>
        <p class="micro">
          Revogar grava uma manifestação nova com decisão "revogado": as preferências são desligadas, o tema gravado é
          apagado do navegador e os itens estritamente necessários continuam ativos, porque sem eles não há sessão.
        </p>
      </section>
    </hx-card>

    <hx-card>
      <section class="block" aria-label="Histórico de manifestações">
        <h2>Histórico de manifestações</h2>
        <p class="line">
          Cada decisão é uma linha nova. A anterior não é apagada: fica marcada como aposentada, com data, versão da
          política e endereço de origem.
        </p>
        <hx-data-table
          [columns]="historyColumns"
          [rows]="historyRows()"
          [loading]="history.loading()"
          [error]="history.error()?.detail ?? null"
          emptyLabel="Nenhuma manifestação"
          emptyMessage="Nenhuma decisão sobre cookies foi registrada para este navegador."
          searchPlaceholder="Filtrar manifestações"
        />
      </section>
    </hx-card>

    <hx-card>
      <section class="block" aria-label="Documentos legais aceitos">
        <h2>Documentos que você aceitou</h2>
        <p class="line">
          Cada aceite guarda a versão e o hash do texto lido naquele momento, para que seja possível provar depois qual
          texto foi aceito.
        </p>
        @if (pending().length > 0) {
          <p class="alert cold" role="status">
            Há {{ pending().length }} documento(s) aguardando o seu aceite. O sistema não aceita alterações até lá.
          </p>
        }
        <hx-data-table
          [columns]="acceptanceColumns"
          [rows]="acceptanceRows()"
          [loading]="acceptances.loading()"
          [error]="acceptances.error()?.detail ?? null"
          emptyLabel="Nenhum aceite registrado"
          emptyMessage="Você ainda não aceitou nenhum documento legal nesta conta."
          searchPlaceholder="Filtrar aceites"
        />
      </section>
    </hx-card>

    @if (confirming()) {
      <hx-confirm
        title="Revogar o consentimento de cookies"
        message="As preferências serão desligadas, o tema gravado será apagado deste navegador e a decisão anterior continuará registrada no histórico."
        confirmLabel="Revogar"
        (confirmed)="revoke()"
        (cancelled)="confirming.set(false)"
      />
    }
  `,
  styles: `
    .block {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    h2 {
      font-size: 17px;
      font-weight: 500;
      color: var(--fg);
    }

    .line {
      font-size: 13px;
      max-width: 76ch;
    }

    .effect {
      font-size: 12.5px;
      color: var(--fg);
      max-width: 76ch;
    }

    .choice {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      padding: var(--s-4) 0;
      border-top: 1px solid var(--line);
    }

    .items {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 4px;
      font-size: 12px;
      color: var(--fg-body);
    }

    .actions {
      display: flex;
      gap: var(--s-2);
      flex-wrap: wrap;
      padding-top: var(--s-3);
      border-top: 1px solid var(--line);
    }

    hx-card {
      margin-bottom: var(--s-5);
    }
  `,
})
export class Privacy {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  protected readonly legal = inject(LegalService);
  protected readonly themes = inject(ThemeService);

  protected readonly tabs = SETTINGS_TABS;
  protected readonly saving = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  protected readonly confirming = signal(false);

  protected readonly state = this.legal.cookieState;
  protected readonly consent = this.legal.consent;
  protected readonly needsDecision = this.legal.needsCookieDecision;
  protected readonly pending = this.legal.pendingAcceptances;

  private readonly reloadCount = signal(0);

  protected readonly history = apiResource({
    params: () => this.reloadCount(),
    load: () => this.legal.consentHistory(),
  });

  protected readonly acceptances = apiResource({
    params: () => this.reloadCount(),
    load: () => this.api.get<AcceptanceState>('/legal/acceptances/me'),
  });

  protected readonly historyRows = computed<readonly CookieConsent[]>(() => this.history.value()?.data ?? []);

  protected readonly acceptanceRows = computed<readonly LegalAcceptance[]>(
    () => this.acceptances.value()?.accepted ?? [],
  );

  protected readonly preferencesCategory = computed<CookieCategory | null>(
    () => this.state()?.categories.find((category) => category.key === PREFERENCES_CATEGORY) ?? null,
  );

  protected readonly necessaryCategory = computed<CookieCategory | null>(
    () => this.state()?.categories.find((category) => category.key === NECESSARY_CATEGORY) ?? null,
  );

  protected readonly preferencesOn = computed(() => this.consent()?.preferences === true);

  protected readonly historyColumns: readonly HxColumn<CookieConsent>[] = [
    { key: 'recorded_at', label: 'Registrada em', value: (row) => formatDateTime(row.recorded_at) },
    { key: 'decision', label: 'Decisão', value: (row) => decisionLabel(row.decision) },
    { key: 'preferences', label: 'Preferências', value: (row) => (row.preferences ? 'aceitas' : 'recusadas') },
    { key: 'policy_version', label: 'Política', value: (row) => row.policy_version, mono: true },
    {
      key: 'superseded_at',
      label: 'Situação',
      value: (row) => (row.superseded_at ? `aposentada em ${formatDateTime(row.superseded_at)}` : 'vigente'),
    },
    { key: 'ip', label: 'Origem', value: (row) => row.ip ?? '—', mono: true },
  ];

  protected readonly acceptanceColumns: readonly HxColumn<LegalAcceptance>[] = [
    { key: 'kind_label', label: 'Documento', value: (row) => row.kind_label },
    { key: 'version', label: 'Versão', value: (row) => row.version, mono: true },
    { key: 'accepted_at', label: 'Aceito em', value: (row) => formatDateTime(row.accepted_at) },
    { key: 'context', label: 'Momento', value: (row) => contextLabel(row.context) },
    { key: 'current', label: 'Situação', value: (row) => (row.current ? 'versão vigente' : 'versão anterior') },
    { key: 'content_sha256', label: 'Hash do texto', value: (row) => row.content_sha256, mono: true },
  ];

  protected label = decisionLabel;
  protected storage = storageLabel;

  constructor() {
    if (!this.legal.cookieState()) {
      this.legal.loadCookieState();
    }
  }

  protected when(value: string): string {
    return formatDateTime(value);
  }

  protected refresh(): void {
    this.problem.set(null);
    this.legal.loadCookieState();
    this.reloadCount.update((count) => count + 1);
  }

  protected setPreferences(value: boolean): void {
    this.send('custom', value);
  }

  protected revoke(): void {
    this.confirming.set(false);
    this.send('withdrawn', false);
  }

  protected send(decision: CookieDecision, preferences: boolean): void {
    if (this.saving()) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.legal.recordConsent(decision, preferences).subscribe({
      next: (consent) => {
        this.saving.set(false);
        this.reloadCount.update((count) => count + 1);
        this.toast.push(`Decisão registrada: ${decisionLabel(consent.decision).toLowerCase()}.`, 'ok');
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
      },
    });
  }
}
