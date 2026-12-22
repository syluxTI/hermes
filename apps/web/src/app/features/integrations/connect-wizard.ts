import { Component, computed, inject, input, output, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, apiResource, problemOf } from '../../core/api';
import { HxBadge, HxEmpty, HxError, HxField, HxModal, HxOption, HxSelect, HxSkeleton, HxStepper } from '../../ui';
import { IntegrationAuthPanel } from './auth-panel';
import { IntegrationCredentialForm } from './credential-form';
import { IntegrationsApi } from './integrations.api';
import {
  authTypeLabel,
  companyLabel,
  credentialEntries,
  defaultSettings,
  fieldErrors,
  filledValues,
  implementationLabel,
  statusLabel,
  statusState,
} from './integrations.logic';
import { CatalogItem, Connection, ProviderField } from './integrations.models';

/** Assistente de conexão: empresa e opções → cria a conexão → credenciais → autorização ou teste real. */
@Component({
  selector: 'app-integration-connect-wizard',
  imports: [
    RouterLink, HxModal, HxStepper, HxSelect, HxField, HxBadge, HxEmpty, HxError, HxSkeleton, IntegrationCredentialForm,
    IntegrationAuthPanel,
  ],
  template: `
    <hx-modal [title]="'Conectar ' + provider().name" (closed)="closed.emit()">
      <div class="stack">
        <hx-stepper [steps]="steps" [current]="connection() ? 1 : 0" />
        <p class="alert warn" role="note">
          <strong>{{ implementation() }}.</strong> {{ provider().implementation_note }}
        </p>

        @if (connection(); as c) {
          <p class="cluster">
            <span>{{ c.display_name }} · {{ c.company_name }}</span>
            <hx-badge [label]="status(c.status)" [state]="state(c.status)" />
          </p>
          @if (c.status_reason) {
            <p class="micro">{{ c.status_reason }}</p>
          }

          @for (entry of credentials(); track entry.spec.kind) {
            <app-integration-credential-form
              [connectionId]="c.id" [spec]="entry.spec" [info]="entry.info" (saved)="connection.set($event)"
            />
          }

          <div>
            <p class="eyebrow">{{ authLabel(c.auth_type) }}</p>
            <app-integration-auth-panel [connection]="c" (changed)="connection.set($event)" />
          </div>

          <div class="cluster">
            <a class="btn ghost compact" [routerLink]="['/integracoes', c.id]">Abrir a conexão</a>
            <button type="button" class="ghost compact" (click)="closed.emit()">Fechar</button>
          </div>
        } @else if (companies.loading()) {
          <hx-skeleton [count]="3" />
        } @else if (companies.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="companies.reload()">Tentar de novo</button>
          </hx-error>
        } @else if (companyOptions().length === 0) {
          <hx-empty label="Nenhuma empresa" message="A conexão pertence a uma empresa. Cadastre uma empresa antes de conectar um provedor.">
            <a class="btn ghost compact" routerLink="/empresas">Abrir empresas</a>
          </hx-empty>
        } @else {
          <form class="stack" (submit)="create($event)" novalidate>
            <hx-select
              label="Empresa" [options]="companyOptions()" [required]="true" placeholder="Escolha a empresa"
              [(value)]="companyId" [error]="shown('company_id', companyError())" [disabled]="creating()"
            />
            <hx-field
              label="Nome da conexão" [(value)]="displayName" [maxlength]="120" [disabled]="creating()"
              [error]="apiError('display_name')" hint="Opcional. Em branco, a conexão leva o nome do provedor."
            />
            @for (field of settingFields(); track field.key) {
              @if (field.options?.length) {
                <hx-select
                  [label]="field.label" [options]="field.options ?? []" [required]="field.required"
                  [hint]="field.help ?? null" [error]="shown('settings.' + field.key, settingErrors()[field.key] ?? null)"
                  [disabled]="creating()" placeholder="Escolha"
                  [value]="settings()[field.key] ?? ''" (valueChange)="setSetting(field.key, $event)"
                />
              } @else {
                <hx-field
                  [label]="field.label" [required]="field.required" [hint]="field.help ?? null"
                  [error]="shown('settings.' + field.key, settingErrors()[field.key] ?? null)" [disabled]="creating()"
                  [value]="settings()[field.key] ?? ''" (valueChange)="setSetting(field.key, $event)"
                />
              }
            }

            @if (problem(); as p) {
              @if (!hasFieldErrors()) {
                <p class="alert" role="alert">{{ p.detail }}</p>
              }
            }

            <div class="cluster">
              <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
              <button type="submit" class="primary" [disabled]="creating()">
                {{ creating() ? 'Criando…' : 'Criar conexão' }}
              </button>
            </div>
            <p class="micro">A conexão é criada como "Não configurada". Só um teste real com o provedor a torna "Conectada".</p>
          </form>
        }
      </div>
    </hx-modal>
  `,
})
export class IntegrationConnectWizard {
  private readonly api = inject(IntegrationsApi);

  readonly provider = input.required<CatalogItem>();
  readonly closed = output<void>();
  /** Emitido quando a conexão passa a existir, para a lista da central recarregar. */
  readonly created = output<Connection>();

  protected readonly steps = ['Empresa e opções', 'Credenciais e autenticação'];

  protected readonly companies = apiResource({ params: () => true, load: () => this.api.companies() });
  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.data ?? []).map((company) => ({ value: company.id, label: companyLabel(company) })),
  );

  protected readonly companyId = signal('');
  protected readonly displayName = signal('');
  private readonly settingsEdits = signal<Readonly<Record<string, string>>>({});
  protected readonly settings = computed(() => ({ ...defaultSettings(this.provider().settings), ...this.settingsEdits() }));

  protected readonly creating = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  protected readonly connection = signal<Connection | null>(null);

  protected readonly settingFields = computed<readonly ProviderField[]>(() => this.provider().settings ?? []);
  protected readonly settingErrors = computed(() => fieldErrors(this.settingFields(), this.settings()));
  protected readonly companyError = computed(() => (this.companyId() === '' ? 'Escolha a empresa.' : null));
  protected readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);
  protected readonly implementation = computed(() => implementationLabel(this.provider()));
  protected readonly credentials = computed(() =>
    credentialEntries(this.provider().credentials, this.connection()?.credentials),
  );

  protected readonly status = statusLabel;
  protected readonly state = statusState;
  protected readonly authLabel = authTypeLabel;

  protected apiError(field: string): string | null {
    return this.problem()?.fields[field] ?? null;
  }

  protected shown(field: string, local: string | null): string | null {
    return this.apiError(field) ?? (this.submitted() ? local : null);
  }

  protected setSetting(key: string, value: string): void {
    this.settingsEdits.update((current) => ({ ...current, [key]: value }));
  }

  protected create(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (this.creating() || this.companyError() !== null || Object.keys(this.settingErrors()).length > 0) {
      return;
    }
    const name = this.displayName().trim();
    const settings = filledValues(this.settingFields(), this.settings());
    this.creating.set(true);
    this.problem.set(null);
    this.api
      .create({
        company_id: this.companyId(),
        provider_key: this.provider().key,
        ...(name ? { display_name: name } : {}),
        ...(Object.keys(settings).length > 0 ? { settings } : {}),
      })
      .subscribe({
        next: (connection) => {
          this.creating.set(false);
          this.connection.set(connection);
          this.created.emit(connection);
        },
        error: (error: unknown) => {
          this.creating.set(false);
          this.problem.set(problemOf(error));
        },
      });
  }
}
