import { Component, computed, inject, input, output, signal } from '@angular/core';

import { problemOf } from '../../core/api';
import { HxConfirm, HxCopy, HxPermission, formatDateTime } from '../../ui';
import { BrowserLocation, IntegrationsApi } from './integrations.api';
import { can, confirmText, missingCredentials, oauthRedirectUri, statusLabel } from './integrations.logic';
import { Connection, TestResult } from './integrations.models';

/**
 * Autenticação de uma conexão: consentimento no provedor (OAuth) e teste real de conexão.
 * O resultado exibido é sempre o devolvido pela API, inclusive quando o teste falha.
 */
@Component({
  selector: 'app-integration-auth-panel',
  imports: [HxConfirm, HxCopy, HxPermission],
  template: `
    @let c = connection();
    <div class="stack">
      @if (missing().length > 0) {
        <p class="alert warn" role="note">Falta registrar: {{ missingLabels() }}.</p>
      }

      @if (c.auth_type === 'oauth2') {
        <div>
          <p class="micro">
            Endereço de retorno a cadastrar na aplicação do provedor (precisa ser exatamente este):
          </p>
          <hx-copy [value]="redirectUri" label="Copiar endereço de retorno" />
        </div>
      }

      <div class="cluster" *hxPermission="'integrations.connect'">
        @if (c.auth_type === 'oauth2') {
          <button
            type="button" class="primary compact" data-action="authorize"
            [disabled]="busy() || !canAuthorize()" (click)="confirmingAuthorize.set(true)"
          >
            {{ authorizing() ? 'Abrindo o provedor…' : tokenConfigured() ? 'Reautorizar no provedor' : 'Autorizar no provedor' }}
          </button>
        }
        <button
          type="button" data-action="test" [class]="c.auth_type === 'oauth2' ? 'ghost compact' : 'primary compact'"
          [disabled]="busy() || !canTest()" (click)="test()"
        >
          {{ testing() ? 'Testando…' : 'Testar conexão' }}
        </button>
      </div>

      @if (!canTest() && !testing()) {
        <p class="micro">{{ testHint() }}</p>
      }

      @if (error(); as message) {
        <p class="alert" role="alert">{{ message }}</p>
      }

      @if (result(); as r) {
        <div class="alert" [class.ok]="r.ok" role="status" data-testid="test-result">
          <strong>{{ r.ok ? 'Comunicação confirmada com o provedor.' : 'O teste de conexão falhou.' }}</strong>
          <p>{{ r.message }}</p>
          @if (r.report; as report) {
            <p class="micro">
              {{ report.detail }}
              @if (report.account_label) {
                · conta: {{ report.account_label }}
              }
              @if (report.account_id) {
                · identificador no provedor: <span class="mono">{{ report.account_id }}</span>
              }
            </p>
          }
          <p class="micro">Testado em {{ dateTime(r.tested_at) }} · estado resultante: {{ label(r.status) }}</p>
        </div>
      } @else if (c.last_test_at) {
        <p class="micro">Último teste em {{ dateTime(c.last_test_at) }}. Execute um novo teste para ver o resultado atual.</p>
      } @else {
        <p class="micro">Nenhum teste de conexão foi executado ainda.</p>
      }
    </div>

    @if (confirmingAuthorize()) {
      <hx-confirm
        [title]="authorizeText().title" [message]="authorizeText().message" [confirmLabel]="authorizeText().confirmLabel"
        (confirmed)="authorize()" (cancelled)="confirmingAuthorize.set(false)"
      />
    }
  `,
  styles: `
    .alert p {
      margin-top: 4px;
    }
  `,
})
export class IntegrationAuthPanel {
  private readonly api = inject(IntegrationsApi);
  private readonly location = inject(BrowserLocation);

  readonly connection = input.required<Connection>();
  /** Conexão atualizada pelo teste (o estado pode ter mudado para conectada ou erro). */
  readonly changed = output<Connection>();

  protected readonly redirectUri = oauthRedirectUri(this.location.origin());

  protected readonly testing = signal(false);
  protected readonly authorizing = signal(false);
  protected readonly confirmingAuthorize = signal(false);
  protected readonly result = signal<TestResult | null>(null);
  protected readonly error = signal<string | null>(null);

  protected readonly busy = computed(() => this.testing() || this.authorizing());
  protected readonly missing = computed(() => missingCredentials(this.connection()));
  protected readonly missingLabels = computed(() =>
    this.missing()
      .map((credential) => credential.label)
      .join(', '),
  );
  protected readonly tokenConfigured = computed(() =>
    (this.connection().credentials ?? []).some((credential) => credential.managed && credential.configured),
  );
  protected readonly canAuthorize = computed(() => can(this.connection(), 'authorize') && this.missing().length === 0);
  protected readonly canTest = computed(() => {
    const c = this.connection();
    if (!can(c, 'test') || this.missing().length > 0) {
      return false;
    }
    return c.auth_type !== 'oauth2' || this.tokenConfigured();
  });
  protected readonly testHint = computed(() => {
    const c = this.connection();
    if (this.missing().length > 0) {
      return 'O teste fica disponível depois que as credenciais obrigatórias forem registradas.';
    }
    if (!can(c, 'test')) {
      return `O teste não está disponível com a conexão no estado "${statusLabel(c.status)}".`;
    }
    return 'O teste fica disponível depois de concluir a autorização no provedor.';
  });
  protected readonly authorizeText = computed(() => confirmText('authorize', this.connection()));

  protected readonly dateTime = (value: string | null): string => formatDateTime(value);
  protected readonly label = statusLabel;

  protected test(): void {
    if (this.busy() || !this.canTest()) {
      return;
    }
    this.testing.set(true);
    this.error.set(null);
    this.api.test(this.connection().id).subscribe({
      next: (result) => {
        this.testing.set(false);
        this.result.set(result);
        if (result.connection) {
          this.changed.emit(result.connection);
        }
      },
      error: (error: unknown) => {
        this.testing.set(false);
        this.result.set(null);
        this.error.set(problemOf(error).detail);
      },
    });
  }

  protected authorize(): void {
    this.confirmingAuthorize.set(false);
    if (this.busy() || !this.canAuthorize()) {
      return;
    }
    this.authorizing.set(true);
    this.error.set(null);
    this.api.authorize(this.connection().id, this.redirectUri).subscribe({
      next: (result) => this.location.assign(result.authorization_url),
      error: (error: unknown) => {
        this.authorizing.set(false);
        this.error.set(problemOf(error).detail);
      },
    });
  }
}
