import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, ApiService, Collection, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { SETTINGS_TABS } from '../../core/modules/modules.registry';
import {
  HxBadge,
  HxCard,
  HxEmpty,
  HxError,
  HxField,
  HxModal,
  HxPageHeader,
  HxSkeleton,
  HxTabs,
  ToastService,
  formatDateTime,
} from '../../ui';
import {
  Setting,
  apiErrorsByKey,
  buildPatch,
  groupSettings,
  initialDrafts,
  isAtDefault,
  isModified,
  lastChangeLabel,
  normalizedDraft,
  pendingChanges,
  rangeHint,
  settingText,
  validateDrafts,
} from './settings.model';

@Component({
  selector: 'app-settings',
  imports: [RouterLink, HxPageHeader, HxTabs, HxCard, HxField, HxBadge, HxModal, HxEmpty, HxError, HxSkeleton],
  template: `
    <hx-page-header
      eyebrow="Administração"
      title="Configurações"
      lead="Parâmetros da instância. Toda alteração exige motivo e fica registrada na trilha de auditoria com o valor anterior e o novo."
    >
      @if (!canWrite) {
        <span class="tag grid">somente leitura</span>
      }
      <button type="button" class="ghost compact" [disabled]="settings.loading() || saving()" (click)="reload()">Recarregar</button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Configurações" />

    @if (settings.loading() && !settings.value()) {
      <hx-skeleton [count]="8" />
    } @else if (settings.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="settings.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (items().length === 0) {
      <hx-empty label="Nenhuma configuração" message="A API não devolveu nenhuma chave no catálogo de configurações." />
    } @else {
      @if (!canWrite) {
        <p class="alert cold note">Seu papel pode consultar as configurações, mas não alterá-las (falta a permissão settings.write).</p>
      }

      <form class="stack" (submit)="review($event)" novalidate>
        @for (group of groups(); track group.group) {
          <hx-card>
            <section class="stack" [attr.aria-label]="group.label">
              <h2>{{ group.label }}</h2>
              @for (item of group.items; track item.key) {
                <article class="item" [class.modified]="modified(item)">
                  <div class="text">
                    <div class="cluster">
                      <h3>{{ item.label }}</h3>
                      <hx-badge [label]="atDefault(item) ? 'padrão' : 'personalizado'" [state]="atDefault(item) ? 'neutral' : 'cold'" />
                      @if (modified(item)) {
                        <hx-badge label="modificado · não salvo" state="warn" />
                      }
                      @if (item.read_only) {
                        <span class="tag grid">somente leitura</span>
                      }
                    </div>
                    <p class="desc">{{ item.description }}</p>
                    <p class="mono micro">{{ item.key }}</p>
                    <p class="micro">{{ lastChange(item) }}</p>
                    @if (canSeeLogs) {
                      <a class="micro link" routerLink="/logs" [queryParams]="{ entity_type: 'instance_setting', entity_id: item.key }">
                        Ver histórico de alterações
                      </a>
                    }
                  </div>
                  <div class="control">
                    <hx-field
                      [label]="item.label"
                      type="text"
                      [name]="item.key"
                      [inputmode]="item.type === 'decimal' ? 'decimal' : item.type === 'integer' ? 'numeric' : null"
                      [value]="draft(item)"
                      (valueChange)="edit(item, $event)"
                      [disabled]="item.read_only || !canWrite || saving()"
                      [error]="errorOf(item)"
                      [hint]="hint(item)"
                      autocomplete="off"
                    />
                    @if (item.read_only) {
                      <p class="micro">Esta chave é definida na implantação e não pode ser alterada pela interface.</p>
                    } @else if (canWrite) {
                      <div class="cluster">
                        <button type="button" class="ghost compact" [disabled]="saving() || draftIsDefault(item)" (click)="restore(item)">
                          Restaurar padrão
                        </button>
                        @if (modified(item)) {
                          <button type="button" class="ghost compact" [disabled]="saving()" (click)="undo(item)">Desfazer</button>
                        }
                      </div>
                    }
                  </div>
                </article>
              }
            </section>
          </hx-card>
        }

        @if (canWrite) {
          <hx-card>
            <section class="stack" aria-label="Salvar alterações">
              <h2>Salvar alterações</h2>
              <p class="micro" aria-live="polite">{{ changeSummary() }}</p>
              <hx-field
                label="Motivo da alteração"
                [multiline]="true"
                [rows]="3"
                [maxlength]="500"
                [required]="true"
                [(value)]="reason"
                [disabled]="saving()"
                [error]="reasonError()"
                hint="Obrigatório. Fica gravado na trilha junto do valor anterior e do novo."
              />
              @if (problem(); as p) {
                <p class="alert" role="alert">{{ p.detail }}</p>
              }
              <div class="cluster">
                <button type="submit" class="primary" [disabled]="saving() || changes().length === 0">
                  {{ saving() ? 'Salvando…' : 'Revisar e salvar' }}
                </button>
                <button type="button" class="ghost" [disabled]="saving() || changes().length === 0" (click)="discard()">
                  Descartar alterações
                </button>
              </div>
            </section>
          </hx-card>
        }
      </form>
    }

    @if (confirming()) {
      <hx-modal title="Confirmar alterações" (closed)="confirming.set(false)">
        <p>As alterações abaixo são aplicadas juntas: ou todas, ou nenhuma.</p>
        <table class="changes">
          <thead>
            <tr>
              <th scope="col">Configuração</th>
              <th scope="col">De</th>
              <th scope="col">Para</th>
            </tr>
          </thead>
          <tbody>
            @for (change of changes(); track change.key) {
              <tr>
                <th scope="row">{{ change.label }}<span class="mono micro key">{{ change.key }}</span></th>
                <td class="mono">{{ change.from || '—' }}</td>
                <td class="mono to">{{ change.to }}</td>
              </tr>
            }
          </tbody>
        </table>
        <p class="micro">Motivo: {{ reason().trim() }}</p>
        <div slot="actions" class="cluster">
          <button type="button" class="ghost" (click)="confirming.set(false)">Voltar</button>
          <button type="button" class="primary" (click)="save()">Aplicar {{ changes().length }} alteração(ões)</button>
        </div>
      </hx-modal>
    }
  `,
  styles: `
    .note {
      margin-bottom: var(--s-5);
    }

    h2,
    h3,
    p {
      margin: 0;
    }

    h2 {
      font-size: 17px;
      font-weight: 500;
      color: var(--fg);
    }

    h3 {
      font-size: 14px;
      font-weight: 500;
      color: var(--fg);
    }

    .item {
      display: grid;
      grid-template-columns: minmax(0, 1.4fr) minmax(220px, 1fr);
      gap: var(--s-5);
      padding: var(--s-4) 0 var(--s-4) var(--s-3);
      border-top: 1px solid var(--line);
      border-left: 2px solid transparent;
    }

    .item.modified {
      border-left-color: var(--warn);
    }

    @media (max-width: 760px) {
      .item {
        grid-template-columns: 1fr;
      }
    }

    .text,
    .control {
      display: flex;
      flex-direction: column;
      gap: 6px;
      min-width: 0;
    }

    .control {
      gap: var(--s-2);
    }

    .desc {
      font-size: 13px;
      color: var(--fg-body);
    }

    .link {
      color: var(--fg-body);
      text-decoration: underline;
      text-underline-offset: 3px;
      align-self: flex-start;
    }

    .changes {
      width: 100%;
      margin: var(--s-4) 0;
      border-collapse: collapse;
      font-size: 13px;
    }

    .changes th,
    .changes td {
      padding: 8px 10px 8px 0;
      text-align: left;
      vertical-align: top;
      border-bottom: 1px solid var(--line);
      font-weight: 400;
      overflow-wrap: anywhere;
    }

    .changes thead th {
      font-size: 9.5px;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
    }

    .changes .to {
      color: var(--fg);
      font-weight: 500;
    }

    .key {
      display: block;
    }
  `,
})
export class Settings {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly tabs = SETTINGS_TABS;
  protected readonly canWrite = this.auth.can('settings.write');
  protected readonly canSeeLogs = this.auth.can('logs.read');

  protected readonly settings = apiResource({
    params: () => true,
    load: () => this.api.get<Collection<Setting>>('/settings'),
  });

  protected readonly items = computed<readonly Setting[]>(() => this.settings.value()?.data ?? []);
  protected readonly groups = computed(() => groupSettings(this.items()));

  /** Texto digitado por chave. Nunca é convertido em número: decimal trafega como string. */
  private readonly drafts = signal<Record<string, string>>({});
  protected readonly reason = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly confirming = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly apiErrors = signal<Record<string, string>>({});

  protected readonly changes = computed(() => pendingChanges(this.items(), this.drafts()));
  private readonly localErrors = computed(() => validateDrafts(this.items(), this.drafts()));

  protected readonly reasonError = computed(() => {
    const api = this.apiErrors()['reason'];
    if (api) {
      return 'Informe o motivo da alteração.';
    }
    return this.submitted() && this.reason().trim() === '' ? 'Informe o motivo da alteração.' : null;
  });

  protected readonly changeSummary = computed(() => {
    const count = this.changes().length;
    if (count === 0) {
      return 'Nenhuma configuração modificada.';
    }
    return count === 1 ? '1 configuração modificada, ainda não salva.' : `${count} configurações modificadas, ainda não salvas.`;
  });

  constructor() {
    // Cada leitura do servidor redefine os rascunhos: o que está na tela parte sempre do valor vigente.
    effect(() => {
      const items = this.items();
      untracked(() => this.drafts.set(initialDrafts(items)));
    });
  }

  protected draft(item: Setting): string {
    return this.drafts()[item.key] ?? settingText(item.value);
  }

  protected modified(item: Setting): boolean {
    return isModified(item, this.drafts()[item.key]);
  }

  protected atDefault = isAtDefault;

  protected draftIsDefault(item: Setting): boolean {
    return normalizedDraft(item, this.draft(item)) === settingText(item.default);
  }

  protected hint(item: Setting): string {
    return [rangeHint(item), `Padrão: ${settingText(item.default) || '—'}`].filter((part) => part !== null).join(' · ');
  }

  protected lastChange(item: Setting): string {
    return lastChangeLabel(item, (value) => formatDateTime(value));
  }

  /** Erro da API tem precedência; o de tela aparece assim que o item é modificado. */
  protected errorOf(item: Setting): string | null {
    return this.apiErrors()[item.key] ?? this.localErrors()[item.key] ?? null;
  }

  protected edit(item: Setting, value: string): void {
    this.drafts.update((drafts) => ({ ...drafts, [item.key]: value }));
    this.clearApiError(item.key);
  }

  protected restore(item: Setting): void {
    this.edit(item, settingText(item.default));
  }

  protected undo(item: Setting): void {
    this.edit(item, settingText(item.value));
  }

  protected discard(): void {
    this.drafts.set(initialDrafts(this.items()));
    this.apiErrors.set({});
    this.problem.set(null);
    this.submitted.set(false);
  }

  protected reload(): void {
    this.apiErrors.set({});
    this.problem.set(null);
    this.settings.reload();
  }

  protected review(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    this.problem.set(null);
    if (!this.canWrite || this.saving() || this.changes().length === 0) {
      return;
    }
    if (Object.keys(this.localErrors()).length > 0 || this.reason().trim() === '') {
      return;
    }
    this.confirming.set(true);
  }

  protected save(): void {
    if (this.saving()) {
      return;
    }
    this.confirming.set(false);
    this.saving.set(true);
    this.apiErrors.set({});
    const body = buildPatch(this.items(), this.drafts(), this.reason());
    this.api.patch<Collection<Setting>>('/settings', body).subscribe({
      next: (response) => {
        this.saving.set(false);
        this.settings.set(response);
        this.reason.set('');
        this.submitted.set(false);
        const count = Object.keys(body.values).length;
        this.toast.push(count === 1 ? 'Configuração salva.' : `${count} configurações salvas.`, 'ok');
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
        this.apiErrors.set(apiErrorsByKey(error instanceof HttpErrorResponse ? error.error : null));
      },
    });
  }

  private clearApiError(key: string): void {
    if (key in this.apiErrors()) {
      this.apiErrors.update((errors) => {
        const next = { ...errors };
        delete next[key];
        return next;
      });
    }
  }
}
