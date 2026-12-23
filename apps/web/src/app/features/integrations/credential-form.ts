import { Component, computed, inject, input, output, signal } from '@angular/core';

import { ApiProblem, problemOf } from '../../core/api';
import { HxField, HxSelect, ToastService } from '../../ui';
import { IntegrationsApi } from './integrations.api';
import { credentialSummary, fieldErrors, filledValues } from './integrations.logic';
import { Connection, CredentialInfo, CredentialSpec, ProviderField } from './integrations.models';

/**
 * Registro ou rotação de uma credencial. O que é digitado vive só neste componente e é descartado no
 * instante do envio; depois disso a tela mostra apenas os metadados devolvidos pela API.
 */
@Component({
  selector: 'app-integration-credential-form',
  imports: [HxField, HxSelect],
  template: `
    <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
      <div>
        <p class="title">{{ spec().label }}{{ spec().required ? '' : ' (opcional)' }}</p>
        <p class="micro summary" data-testid="credential-summary">{{ summary() }}</p>
        @if (spec().help) {
          <p class="micro">{{ spec().help }}</p>
        }
      </div>

      <div class="form-grid">
        @for (field of fields(); track field.key) {
          @if (field.options?.length) {
            <hx-select
              [label]="field.label"
              [options]="field.options ?? []"
              [required]="field.required"
              [hint]="field.help ?? null"
              [error]="shown(field)"
              [disabled]="saving()"
              [value]="values()[field.key] ?? ''"
              (valueChange)="set(field.key, $event)"
            />
          } @else {
            <hx-field
              [label]="field.label"
              [type]="field.secret ? 'password' : 'text'"
              autocomplete="off"
              [name]="'credential-' + field.key"
              [required]="field.required"
              [hint]="field.help ?? null"
              [error]="shown(field)"
              [disabled]="saving()"
              [value]="values()[field.key] ?? ''"
              (valueChange)="set(field.key, $event)"
            />
          }
        }
      </div>

      @if (problem(); as p) {
        @if (!hasFieldErrors()) {
          <p class="alert" role="alert">{{ p.detail }}</p>
        }
      }

      <div class="cluster">
        <button type="submit" class="primary compact" [disabled]="saving()">
          {{ saving() ? 'Enviando…' : info()?.configured ? 'Rotacionar credencial' : 'Registrar credencial' }}
        </button>
        @if (cancellable()) {
          <button type="button" class="ghost compact" [disabled]="saving()" (click)="cancel()">Cancelar</button>
        }
      </div>
      <p class="micro">
        O valor é enviado uma única vez, guardado cifrado e nunca mais exibido. Para trocar, registre um novo.
      </p>
    </form>
  `,
  styles: `
    .title {
      color: var(--fg);
      font-size: 13.5px;
      font-weight: 500;
    }

    .summary {
      margin: 2px 0;
    }
  `,
})
export class IntegrationCredentialForm {
  private readonly api = inject(IntegrationsApi);
  private readonly toast = inject(ToastService);

  readonly connectionId = input.required<string>();
  readonly spec = input.required<CredentialSpec>();
  readonly info = input<CredentialInfo | null>(null);
  readonly cancellable = input(false);

  readonly saved = output<Connection>();
  readonly cancelled = output<void>();

  protected readonly values = signal<Readonly<Record<string, string>>>({});
  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);

  protected readonly fields = computed<readonly ProviderField[]>(() => this.spec().fields ?? []);
  protected readonly summary = computed(() => credentialSummary(this.info()));
  private readonly localErrors = computed(() => fieldErrors(this.fields(), this.values()));
  protected readonly hasFieldErrors = computed(() =>
    this.fields().some((field) => `values.${field.key}` in (this.problem()?.fields ?? {})),
  );

  protected set(key: string, value: string): void {
    this.values.update((current) => ({ ...current, [key]: value }));
  }

  protected shown(field: ProviderField): string | null {
    return this.problem()?.fields[`values.${field.key}`] ?? (this.submitted() ? (this.localErrors()[field.key] ?? null) : null);
  }

  protected cancel(): void {
    this.values.set({});
    this.cancelled.emit();
  }

  protected save(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (this.saving() || Object.keys(this.localErrors()).length > 0) {
      return;
    }
    const body = filledValues(this.fields(), this.values());
    // O segredo sai do estado (e do DOM) antes mesmo da resposta: se o envio falhar, é digitado de novo.
    this.values.set({});
    this.submitted.set(false);
    this.saving.set(true);
    this.problem.set(null);
    this.api.setCredential(this.connectionId(), this.spec().kind, body).subscribe({
      next: (connection) => {
        this.saving.set(false);
        this.toast.push(`${this.spec().label}: credencial registrada.`, 'ok');
        this.saved.emit(connection);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
      },
    });
  }
}
