import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiProblem, ApiService, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { LegalDocument, LegalPending, reasonLabel } from '../../core/legal/legal.models';
import { LegalService } from '../../core/legal/legal.service';
import { HxMarkdown } from '../../core/legal/markdown-view';
import { formatDate } from '../../core/format';
import { HxStepper } from '../../ui/flow';
import { HxEmpty, HxError, HxSkeleton } from '../../ui/states';
import { HxCard } from '../../ui/structure';
import { ToastService } from '../../ui/toast';
import { contextFor, reachedEnd, withoutAccepted } from './acceptance.logic';

@Component({
  selector: 'app-acceptance-gate',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxCard, HxEmpty, HxError, HxSkeleton, HxStepper, HxMarkdown],
  template: `
    <main class="page" [class.lendo]="reading()" id="aceite-legal">
      <header class="head">
        <p class="eyebrow">Aceite obrigatório</p>
        <h1>Leia e aceite antes de continuar.</h1>
        <p class="lead">
          Enquanto houver documento pendente a escrita fica bloqueada. O aceite libera depois que o texto for
          rolado até o fim.
        </p>
      </header>

      @if (!ready()) {
        <hx-skeleton [count]="6" />
      } @else if (queue().length === 0) {
        <hx-empty label="Nada pendente" message="Não há documento legal aguardando o seu aceite.">
          <a class="btn ghost compact" routerLink="/visao-geral">Ir para a visão geral</a>
        </hx-empty>
      } @else {
        @if (queue().length > 1) {
          <hx-stepper [steps]="steps()" [current]="0" />
        }

        @if (current(); as item) {
          <hx-card>
            <article class="doc" [class.reading]="reading()">
              @if (reading()) {
                <p class="eyebrow">{{ item.kind_label }} · versão {{ item.version }}</p>

                <div
                  class="scroll"
                  tabindex="0"
                  role="region"
                  [attr.aria-label]="'Texto integral de ' + item.kind_label"
                  (scroll)="track($event)"
                >
                  <hx-markdown [source]="text() ?? ''" />
                </div>

                <p class="micro" aria-live="polite">
                  {{ read() ? 'Texto lido até o fim.' : 'Role o texto até o fim para habilitar o aceite.' }}
                </p>

                @if (problem(); as failure) {
                  <p class="alert" role="alert">{{ failure.detail }}</p>
                }

                <div class="actions">
                  <button type="button" class="ghost" [disabled]="saving()" (click)="closeReader()">Voltar</button>
                  <button
                    type="button"
                    class="primary"
                    [disabled]="!read() || saving() || !document.value()"
                    (click)="accept()"
                  >
                    {{ saving() ? 'Registrando…' : 'Li e aceito' }}
                  </button>
                </div>
              } @else {
                <div class="about">
                  <p class="eyebrow">{{ item.kind_label }} · versão {{ item.version }}</p>
                  <h2>{{ item.title }}</h2>
                  <p class="reason">{{ reason(item) }}</p>
                  @if (document.value(); as doc) {
                    <p class="micro">
                      Vigente desde {{ effectiveFrom(doc) }} · hash {{ doc.content_sha256 }}
                    </p>
                  }
                </div>

                @if (stale(); as message) {
                  <hx-error title="O texto mudou enquanto você lia" [detail]="message" role="alert" />
                }

                @if (document.loading() && !document.value()) {
                  <hx-skeleton [count]="4" />
                } @else if (document.error(); as problem) {
                  <hx-error [title]="problem.title" [detail]="problem.detail">
                    <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
                  </hx-error>
                } @else if (text()) {
                  <button type="button" class="opener" (click)="openReader()">
                    <span class="opener-main">
                      <svg viewBox="0 0 24 24" width="17" height="17" aria-hidden="true">
                        <path d="M4 5.5h7v14H4zM20 5.5h-7v14h7z" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" />
                      </svg>
                      Ler o documento
                    </span>
                    <span class="opener-state">{{ read() ? 'lido até o fim' : 'é preciso rolar até o fim' }}</span>
                  </button>
                } @else {
                  <hx-empty
                    label="Texto não devolvido"
                    message="A API respondeu sem o corpo deste documento. Sem o texto não há o que aceitar."
                  />
                }

                @if (problem(); as failure) {
                  <p class="alert" role="alert">{{ failure.detail }}</p>
                }

                <div class="actions">
                  <button
                    type="button"
                    class="primary"
                    [disabled]="!read() || saving() || !document.value()"
                    (click)="accept()"
                  >
                    {{ saving() ? 'Registrando…' : 'Li e aceito' }}
                  </button>
                  <button type="button" class="ghost" [disabled]="saving()" (click)="leave()">Sair da conta</button>
                </div>
              }
            </article>
          </hx-card>
        }
      }
    </main>
  `,
  styles: `
    :host {
      position: fixed;
      inset: auto 0 0 0;
      z-index: var(--z-modal);
      display: flex;
      justify-content: center;
      padding: 0 var(--s-4) clamp(14px, 3vw, 26px);
      pointer-events: none;
    }

    .page.lendo {
      max-height: min(78svh, 616px);
    }

    .page.lendo > .head,
    .page.lendo > hx-stepper {
      display: none;
    }

    .page {
      pointer-events: auto;
      width: min(100%, 560px);
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
      padding: var(--s-5);
      border-radius: var(--r-modal);
      background-color: color-mix(in srgb, var(--bg) 92%, transparent);
      background-image: var(--glass);
      border: 1px solid var(--line);
      box-shadow: inset 0 1px 0 var(--glass-edge), var(--shadow);
      backdrop-filter: var(--glass-blur);
      -webkit-backdrop-filter: var(--glass-blur);
      max-height: min(74svh, 548px);
      transition: max-height var(--d-transform) var(--ease);
      overflow: hidden;
      animation: sheet-in var(--d-page) var(--pe) both;
    }

    @keyframes sheet-in {
      from {
        opacity: 0;
        transform: translateY(22px);
      }
      to {
        opacity: 1;
        transform: translateY(0);
      }
    }

    .head,
    .about {
      display: flex;
      flex-direction: column;
      gap: 5px;
    }

    hx-card {
      display: flex;
      flex-direction: column;
      min-height: 0;
      flex: 1 1 auto;
      overflow: hidden;
    }

    .doc {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
      min-height: 0;
      flex: 1;
    }

    h1 {
      font-size: 17px;
      line-height: 1.35;
    }

    h2 {
      font-size: 15px;
    }

    .lead {
      font-size: 12.5px;
      line-height: 1.55;
      color: var(--fg-body);
    }

    .reason {
      font-size: 12px;
      color: var(--fg);
    }

    .micro {
      font-size: 11px;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .about {
      flex: none;
    }

    .opener {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-3);
      width: 100%;
      padding: 13px 15px;
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      background: color-mix(in srgb, var(--fg) 4%, transparent);
      color: var(--fg);
      font-size: 13.5px;
      cursor: pointer;
      transition: border-color var(--d-color) var(--ease), background var(--d-color) var(--ease);
    }

    .opener:hover {
      border-color: var(--fg-body);
      background: color-mix(in srgb, var(--fg) 8%, transparent);
    }

    .opener-main {
      display: inline-flex;
      align-items: center;
      gap: 9px;
    }

    .opener-state {
      font-size: 11.5px;
      color: var(--fg-label);
    }

    .doc.reading {
      gap: var(--s-2);
    }

    .scroll {
      flex: 1 1 auto;
      min-height: 84px;
      overflow-y: auto;
      padding: var(--s-3);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      font-size: 12.5px;
    }

    .actions {
      display: flex;
      gap: var(--s-2);
      flex-wrap: wrap;
      flex: none;
    }

    .actions button {
      flex: 1;
      min-width: 140px;
    }

    @media (prefers-reduced-motion: reduce) {
      .page {
        animation: none;
      }
    }
  `,
})
export class AcceptanceGate {
  private readonly api = inject(ApiService);
  private readonly legal = inject(LegalService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  readonly read = signal(false);
  protected readonly reading = signal(false);
  protected readonly saving = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  protected readonly stale = signal<string | null>(null);
  protected readonly ready = signal(false);

  protected readonly queue = this.legal.pendingAcceptances;
  protected readonly current = computed<LegalPending | null>(() => this.queue()[0] ?? null);
  protected readonly steps = computed<readonly string[]>(() => this.queue().map((item) => item.kind_label));

  protected readonly document = apiResource({
    params: () => this.current()?.slug,
    load: (slug) => this.api.get<LegalDocument>(`/legal/documents/${slug}`, undefined, { silent: true }),
  });

  constructor() {
    void this.legal.ensurePending().finally(() => this.ready.set(true));
    effect(() => {
      this.document.value();
      this.read.set(false);
      this.reading.set(false);
    });
  }

  protected reason(item: LegalPending): string {
    return reasonLabel(item.reason);
  }

  protected effectiveFrom(doc: LegalDocument): string {
    return formatDate(doc.effective_from);
  }

  protected text(): string | null {
    const body = this.document.value()?.body ?? '';
    return body.trim() === '' ? null : body;
  }

  track(event: Event): void {
    const target = event.target as HTMLElement | null;
    if (!target) {
      return;
    }
    if (reachedEnd(target)) {
      this.read.set(true);
    }
  }

  protected openReader(): void {
    this.reading.set(true);
  }

  protected closeReader(): void {
    this.reading.set(false);
  }

  protected reload(): void {
    this.problem.set(null);
    this.read.set(false);
    this.document.reload();
  }

  protected leave(): void {
    this.auth.logout();
  }

  accept(): void {
    const item = this.current();
    const doc = this.document.value();
    if (!item || !doc || this.saving() || !this.read()) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.stale.set(null);
    this.legal.accept(doc, contextFor(item.reason)).subscribe({
      next: () => {
        this.saving.set(false);
        const rest = withoutAccepted(this.queue(), doc.kind);
        this.legal.setPending(rest);
        this.toast.push(`${doc.kind_label} aceita na versão ${doc.version}.`, 'ok');
        if (rest.length === 0) {
          void this.router.navigate(['/visao-geral']);
        }
      },
      error: (error: unknown) => {
        this.saving.set(false);
        const failure = problemOf(error);
        if (failure.status === 409) {
          this.stale.set(
            `${failure.detail} O texto foi recarregado: leia a versão vigente até o fim antes de aceitar de novo.`,
          );
          this.read.set(false);
          this.document.reload();
          return;
        }
        this.problem.set(failure);
      },
    });
  }
}
