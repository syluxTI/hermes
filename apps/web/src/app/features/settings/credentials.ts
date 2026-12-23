import { HttpErrorResponse } from '@angular/common/http';
import { Component, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, ApiService, Collection, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { SETTINGS_TABS } from '../../core/modules/modules.registry';
import {
  HxBadge,
  HxCard,
  HxCopy,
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
  Credential,
  credentialApiErrors,
  expiryLabel,
  expiryToRFC3339,
  groupCredentials,
  lastChangeLabel,
  originLabel,
  rotationLabel,
  statusLabel,
  statusState,
  validateExpiry,
  validateSecret,
} from './credentials.model';

type Mode = 'store' | 'revoke';

@Component({
  selector: 'app-credentials',
  imports: [RouterLink, HxPageHeader, HxTabs, HxCard, HxBadge, HxCopy, HxField, HxModal, HxEmpty, HxError, HxSkeleton],
  template: `
    <hx-page-header
      eyebrow="Administração"
      title="Credenciais da instância"
      lead="Chaves das dependências externas, cifradas em repouso com AES-256-GCM. O segredo nunca volta pela API: a tela mostra apenas a situação, a impressão digital, quem registrou e quando."
    >
      @if (!canWrite) {
        <span class="tag grid">somente leitura</span>
      }
      <button type="button" class="ghost compact" [disabled]="credentials.loading() || saving()" (click)="reload()">
        Recarregar
      </button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Configurações" />

    @if (credentials.loading() && !credentials.value()) {
      <hx-skeleton [count]="4" />
    } @else if (credentials.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="credentials.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (items().length === 0) {
      <hx-empty label="Nenhuma credencial" message="A API não devolveu nenhuma chave no catálogo do cofre." />
    } @else {
      @if (!canWrite) {
        <p class="alert cold note">
          Seu papel pode consultar o cofre, mas não registrar nem revogar credenciais (falta a permissão credentials.write).
        </p>
      }

      @for (group of groups(); track group.group) {
        <hx-card>
          <section class="stack" [attr.aria-label]="group.label">
            <h2>{{ group.label }}</h2>
            @for (item of group.items; track item.key) {
              <article class="item">
                <div class="text">
                  <div class="cluster">
                    <h3>{{ item.label }}</h3>
                    <hx-badge [label]="status(item)" [state]="state(item)" />
                    @if (item.source === 'env') {
                      <hx-badge label="variável de ambiente" state="cold" />
                    }
                  </div>
                  <p class="desc">{{ item.description }}</p>
                  <p class="mono micro">{{ item.key }}</p>
                  <p class="micro">{{ origin(item) }}</p>
                  @if (item.fingerprint; as fingerprint) {
                    <p class="micro fp">
                      <span class="label">Impressão digital</span>
                      <hx-copy [value]="fingerprint" label="Copiar impressão digital" [mono]="true" />
                    </p>
                  }
                  <p class="micro">{{ lastChange(item) }}</p>
                  @if (expiry(item); as text) {
                    <p class="micro">{{ text }}</p>
                  }
                  @if (rotations(item); as text) {
                    <p class="micro">{{ text }}</p>
                  }
                  @if (canSeeLogs) {
                    <a class="micro link" routerLink="/logs" [queryParams]="{ entity_type: 'instance_credential', entity_id: item.key }">
                      Ver histórico de registros e revogações
                    </a>
                  }
                </div>
                <div class="control">
                  @if (canWrite) {
                    <button type="button" class="primary compact" [disabled]="saving()" (click)="open(item, 'store')">
                      {{ item.fingerprint ? 'Rotacionar' : 'Registrar' }}
                    </button>
                    <button
                      type="button"
                      class="ghost compact"
                      [disabled]="saving() || !item.fingerprint"
                      (click)="open(item, 'revoke')"
                    >
                      Revogar
                    </button>
                    @if (!item.fingerprint) {
                      <p class="micro">Nada a revogar: não há credencial ativa no cofre.</p>
                    }
                  } @else {
                    <p class="micro">Sem permissão para alterar esta credencial.</p>
                  }
                </div>
              </article>
            }
          </section>
        </hx-card>
      }
    }

    @if (target(); as item) {
      <hx-modal [title]="mode() === 'revoke' ? 'Revogar credencial' : item.fingerprint ? 'Rotacionar credencial' : 'Registrar credencial'" (closed)="close()">
        <p class="stack-text">{{ item.label }}<span class="mono micro key">{{ item.key }}</span></p>

        @if (mode() === 'store') {
          <p class="micro">
            O segredo vai cifrado para o cofre e nunca mais volta pela API. O campo começa sempre vazio, mesmo quando já
            há credencial registrada.
          </p>
          <hx-field
            label="Segredo"
            type="password"
            name="secret"
            [required]="true"
            [(value)]="secret"
            [disabled]="saving()"
            [error]="secretError()"
            [hint]="item.hint"
            autocomplete="off"
          />
          <hx-field
            label="Validade (opcional)"
            type="date"
            name="expires_at"
            [(value)]="expires"
            [disabled]="saving()"
            [error]="expiryError()"
            hint="Depois desta data a credencial deixa de ser usada e a tela passa a mostrar vencida."
          />
          @if (item.fingerprint) {
            <p class="micro">
              A credencial atual ({{ item.fingerprint }}) é revogada na mesma transação e o segredo dela é apagado do banco.
            </p>
          }
        } @else {
          <p class="micro">
            Revogar apaga o segredo do banco e mantém a linha como histórico, sem valor. A dependência deixa de funcionar
            @if (item.env_present) {
              a menos que a variável de ambiente {{ item.env_var }} continue definida, que volta a valer.
            } @else {
              até que outra credencial seja registrada.
            }
          </p>
        }

        <hx-field
          label="Motivo"
          [multiline]="true"
          [rows]="3"
          [maxlength]="500"
          [required]="true"
          [(value)]="reason"
          [disabled]="saving()"
          [error]="reasonError()"
          hint="Obrigatório. Fica gravado na trilha de auditoria junto da impressão digital, nunca do valor."
        />
        @if (problem(); as p) {
          <p class="alert" role="alert">{{ p.detail }}</p>
        }

        <div slot="actions" class="cluster">
          <button type="button" class="ghost" [disabled]="saving()" (click)="close()">Cancelar</button>
          <button type="button" class="primary" [disabled]="saving()" (click)="submit()">
            {{ saving() ? 'Salvando…' : mode() === 'revoke' ? 'Revogar' : 'Salvar credencial' }}
          </button>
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
      grid-template-columns: minmax(0, 1.4fr) minmax(200px, 0.6fr);
      gap: var(--s-5);
      padding: var(--s-4) 0 var(--s-4) var(--s-3);
      border-top: 1px solid var(--line);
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
      align-items: stretch;
    }

    .desc {
      font-size: 13px;
      color: var(--fg-body);
    }

    .fp {
      display: flex;
      align-items: center;
      gap: var(--s-2);
      flex-wrap: wrap;
    }

    .fp .label {
      font-size: 9.5px;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
    }

    .link {
      color: var(--fg-body);
      text-decoration: underline;
      text-underline-offset: 3px;
      align-self: flex-start;
    }

    .stack-text {
      margin-bottom: var(--s-4);
      color: var(--fg);
    }

    .key {
      display: block;
    }

    hx-field {
      display: block;
      margin-bottom: var(--s-4);
    }
  `,
})
export class Credentials {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly tabs = SETTINGS_TABS;
  protected readonly canWrite = this.auth.can('credentials.write');
  protected readonly canSeeLogs = this.auth.can('logs.read');

  protected readonly credentials = apiResource({
    params: () => true,
    load: () => this.api.get<Collection<Credential>>('/credentials'),
  });

  protected readonly items = computed<readonly Credential[]>(() => this.credentials.value()?.data ?? []);
  protected readonly groups = computed(() => groupCredentials(this.items()));

  protected readonly target = signal<Credential | null>(null);
  protected readonly mode = signal<Mode>('store');
  protected readonly secret = signal('');
  protected readonly expires = signal('');
  protected readonly reason = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly apiErrors = signal<Record<string, string>>({});

  protected readonly secretError = computed(() => {
    const item = this.target();
    if (!item || this.mode() !== 'store') {
      return null;
    }
    return this.apiErrors()['secret'] ?? (this.submitted() ? validateSecret(item, this.secret()) : null);
  });

  protected readonly expiryError = computed(() => {
    if (this.mode() !== 'store') {
      return null;
    }
    return this.apiErrors()['expires_at'] ?? validateExpiry(this.expires(), new Date());
  });

  protected readonly reasonError = computed(() => {
    if (this.apiErrors()['reason']) {
      return 'Informe o motivo.';
    }
    return this.submitted() && this.reason().trim() === '' ? 'Informe o motivo.' : null;
  });

  protected status = statusLabel;
  protected state = statusState;
  protected origin = originLabel;

  protected lastChange(item: Credential): string {
    return lastChangeLabel(item, (value) => formatDateTime(value));
  }

  protected expiry(item: Credential): string | null {
    return expiryLabel(item, (value) => formatDateTime(value));
  }

  protected rotations = rotationLabel;

  protected reload(): void {
    this.apiErrors.set({});
    this.problem.set(null);
    this.credentials.reload();
  }

  protected open(item: Credential, mode: Mode): void {
    this.target.set(item);
    this.mode.set(mode);
    this.secret.set('');
    this.expires.set('');
    this.reason.set('');
    this.submitted.set(false);
    this.apiErrors.set({});
    this.problem.set(null);
  }

  protected close(): void {
    if (this.saving()) {
      return;
    }
    this.target.set(null);
    this.secret.set('');
    this.reason.set('');
    this.expires.set('');
  }

  protected submit(): void {
    const item = this.target();
    if (!item || this.saving() || !this.canWrite) {
      return;
    }
    this.submitted.set(true);
    this.problem.set(null);
    if (this.reason().trim() === '') {
      return;
    }
    if (this.mode() === 'store' && (validateSecret(item, this.secret()) !== null || this.expiryError() !== null)) {
      return;
    }
    this.saving.set(true);
    this.apiErrors.set({});
    const path = `/credentials/${encodeURIComponent(item.key)}`;
    const request =
      this.mode() === 'revoke'
        ? this.api.delete<Collection<Credential>>(path, { query: { reason: this.reason().trim() } })
        : this.api.put<Collection<Credential>>(path, {
            secret: this.secret(),
            reason: this.reason().trim(),
            expires_at: expiryToRFC3339(this.expires()),
          });
    request.subscribe({
      next: (response) => {
        this.saving.set(false);
        this.credentials.set(response);
        this.secret.set('');
        this.expires.set('');
        this.reason.set('');
        this.submitted.set(false);
        this.target.set(null);
        this.toast.push(this.mode() === 'revoke' ? 'Credencial revogada.' : 'Credencial salva no cofre.', 'ok');
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.secret.set('');
        this.problem.set(problemOf(error));
        this.apiErrors.set(credentialApiErrors(error instanceof HttpErrorResponse ? error.error : null));
      },
    });
  }
}
