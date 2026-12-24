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
    <main class="page" id="aceite-legal">
      <header class="head">
        <p class="eyebrow">Aceite obrigatório</p>
        <h1>Leia e aceite antes de continuar.</h1>
        <p class="lead">
          Enquanto houver documento pendente, nenhuma alteração é aceita pelo sistema: a leitura segue liberada, a
          escrita não. O botão de aceite só é habilitado depois que o texto for rolado até o fim.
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
            <article class="doc">
              <div class="about">
                <p class="eyebrow">{{ item.kind_label }} · versão {{ item.version }}</p>
                <h2>{{ item.title }}</h2>
                <p class="summary">{{ item.summary }}</p>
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
                <hx-skeleton [count]="10" />
              } @else if (document.error(); as problem) {
                <hx-error [title]="problem.title" [detail]="problem.detail">
                  <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
                </hx-error>
              } @else if (text(); as body) {
                <div
                  #box
                  class="scroll"
                  tabindex="0"
                  role="region"
                  [attr.aria-label]="'Texto integral de ' + item.kind_label"
                  (scroll)="track($event)"
                >
                  <hx-markdown [source]="body" />
                </div>

                <p class="micro" aria-live="polite">
                  {{ read() ? 'Texto lido até o fim.' : 'Role o texto até o fim para habilitar o aceite.' }}
                </p>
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
            </article>
          </hx-card>
        }
      }
    </main>
  `,
  styles: `
    .page {
      display: flex;
      flex-direction: column;
      gap: var(--s-5);
      padding: clamp(28px, 6vw, 64px) var(--gutter) var(--s-7);
      max-width: 1000px;
      margin: 0 auto;
    }

    .head,
    .about {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    .doc {
      display: flex;
      flex-direction: column;
      gap: var(--s-4);
    }

    h2 {
      font-size: clamp(22px, 3vw, 32px);
    }

    .summary {
      font-size: 13.5px;
      max-width: 72ch;
    }

    .reason {
      font-size: 12.5px;
      color: var(--fg);
    }

    .scroll {
      max-height: 54svh;
      overflow-y: auto;
      padding: var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
    }

    .actions {
      display: flex;
      gap: var(--s-2);
      flex-wrap: wrap;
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
