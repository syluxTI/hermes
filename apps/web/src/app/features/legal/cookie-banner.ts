import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, problemOf } from '../../core/api';
import { CookieCategory, PREFERENCES_CATEGORY, storageLabel } from '../../core/legal/legal.models';
import { LegalService } from '../../core/legal/legal.service';
import { HxToggle } from '../../ui/forms';

@Component({
  selector: 'app-cookie-banner',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxToggle],
  template: `
    @if (visible()) {
      <section class="banner" role="region" aria-label="Aviso de cookies">
        <div class="head">
          <p class="eyebrow">Cookies e armazenamento local · versão {{ policyVersion() }}</p>
          <h2>Antes de continuar, decida sobre os cookies.</h2>
          @if (itemCount() > 0) {
            <p class="lead">
              O Hermes grava {{ itemCount() }} itens no seu navegador. Nenhum deles é de publicidade, rede social,
              rastreamento entre sites ou medição de audiência. Só a categoria Preferências é opcional, e recusá-la tem
              efeito observável.
            </p>
          } @else {
            <p class="lead">
              A relação de itens ainda não chegou do servidor. Você pode ler a política completa antes de decidir.
            </p>
          }
          <p class="links">
            <a routerLink="/cookies">Política de Cookies</a>
            <a routerLink="/privacidade">Política de Privacidade</a>
            <a routerLink="/termos">Termos de Uso</a>
          </p>
        </div>

        @if (detail()) {
          <div class="detail">
            @for (category of categories(); track category.key) {
              <article class="category">
                <div class="switch">
                  @if (category.optional) {
                    <hx-toggle
                      [checked]="chosen(category.key)"
                      (checkedChange)="choose(category.key, $event)"
                      [disabled]="saving()"
                      [label]="category.label"
                      [name]="'cookie-' + category.key"
                    />
                  } @else {
                    <hx-toggle
                      [checked]="true"
                      [disabled]="true"
                      [label]="category.label"
                      [name]="'cookie-' + category.key"
                    />
                    <span class="tag grid">sempre ativa</span>
                  }
                </div>
                <p class="desc">{{ category.description }}</p>
                <p class="effect">{{ category.effect }}</p>

                <div class="scroll">
                  <table>
                    <caption class="sr-only">Itens da categoria {{ category.label }}</caption>
                    <thead>
                      <tr>
                        <th scope="col">Item</th>
                        <th scope="col">Onde</th>
                        <th scope="col">Para que serve</th>
                        <th scope="col">Duração</th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (item of category.items; track item.name) {
                        <tr>
                          <th scope="row" class="mono">{{ item.name }}</th>
                          <td>{{ storage(item.storage) }}</td>
                          <td>
                            {{ item.purpose }}
                            @if (item.why) {
                              <span class="why">{{ item.why }}</span>
                            }
                          </td>
                          <td>{{ item.duration }}</td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </div>
              </article>
            }
          </div>
        }

        @if (problem(); as failure) {
          <p class="alert" role="alert">{{ failure.detail }}</p>
        }

        <div class="actions">
          @if (detail()) {
            <button type="button" class="primary" [disabled]="saving()" (click)="saveChoices()">
              {{ saving() ? 'Registrando…' : 'Salvar minha escolha' }}
            </button>
            <button type="button" class="ghost" [disabled]="saving()" (click)="detail.set(false)">Voltar</button>
          } @else {
            <button type="button" class="primary" [disabled]="saving()" (click)="acceptAll()">
              {{ saving() ? 'Registrando…' : 'Aceitar tudo' }}
            </button>
            <button type="button" class="ghost" [disabled]="saving()" (click)="rejectOptional()">
              Recusar o que é opcional
            </button>
            <button type="button" class="ghost" [disabled]="saving()" (click)="openDetail()">
              Escolher categoria por categoria
            </button>
          }
        </div>

        <p class="micro">
          Este aviso só sai daqui por decisão sua. Ele não impede a leitura das páginas legais e pode ser revisto depois
          em Configurações · Privacidade e cookies.
        </p>
      </section>
    }
  `,
  styles: `
    :host {
      position: fixed;
      inset: auto 0 0 0;
      z-index: var(--z-nav);
      display: block;
      pointer-events: none;
      padding: var(--s-4);
    }

    .banner {
      pointer-events: auto;
      margin: 0 auto;
      width: min(100%, 860px);
      max-height: 86svh;
      overflow: auto;
      display: flex;
      flex-direction: column;
      gap: var(--s-4);
      padding: var(--s-5);
      background: var(--bg);
      border: 1px solid var(--line);
      border-radius: var(--r-card);
      box-shadow: inset 0 1px 0 var(--glass-edge), var(--shadow);
    }

    h2 {
      font-size: clamp(20px, 2.6vw, 26px);
      margin-bottom: var(--s-3);
    }

    .head {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
    }

    .links {
      display: flex;
      gap: var(--s-4);
      flex-wrap: wrap;
      font-size: 12.5px;
    }

    .links a {
      text-decoration: underline;
      text-underline-offset: 3px;
    }

    .detail {
      display: flex;
      flex-direction: column;
      gap: var(--s-5);
      border-top: 1px solid var(--line);
      padding-top: var(--s-4);
    }

    .category {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
    }

    .switch {
      display: flex;
      align-items: center;
      gap: var(--s-3);
      flex-wrap: wrap;
    }

    .desc {
      font-size: 13px;
      max-width: 72ch;
    }

    .effect {
      font-size: 12.5px;
      color: var(--fg);
      max-width: 72ch;
    }

    .scroll {
      overflow-x: auto;
    }

    table {
      border-collapse: collapse;
      width: 100%;
      font-size: 12px;
    }

    th,
    td {
      text-align: left;
      vertical-align: top;
      padding: var(--s-2) var(--s-3);
      border-bottom: 1px solid var(--line);
      color: var(--fg-body);
      font-weight: 400;
    }

    thead th {
      color: var(--fg-label);
      letter-spacing: 0.08em;
      text-transform: uppercase;
      font-size: 10px;
      white-space: nowrap;
    }

    tbody th {
      color: var(--fg);
      white-space: nowrap;
    }

    .why {
      display: block;
      color: var(--fg-label);
    }

    .actions {
      display: flex;
      gap: var(--s-2);
      flex-wrap: wrap;
    }

    @media (max-width: 620px) {
      .actions button {
        width: 100%;
      }
    }
  `,
})
export class CookieBanner {
  private readonly legal = inject(LegalService);

  protected readonly detail = signal(false);
  protected readonly saving = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly choices = signal<Readonly<Record<string, boolean>>>({});

  protected readonly visible = this.legal.needsCookieDecision;
  protected readonly categories = computed<readonly CookieCategory[]>(() => this.legal.cookieState()?.categories ?? []);
  protected readonly policyVersion = computed(() => this.legal.cookieState()?.policy_version ?? '—');
  protected readonly itemCount = computed(() =>
    this.categories().reduce((total, category) => total + category.items.length, 0),
  );

  protected storage = storageLabel;

  protected chosen(key: string): boolean {
    return this.choices()[key] ?? false;
  }

  protected choose(key: string, value: boolean): void {
    this.choices.update((current) => ({ ...current, [key]: value }));
  }

  protected openDetail(): void {
    const consent = this.legal.consent();
    const start: Record<string, boolean> = {};
    for (const category of this.categories()) {
      if (!category.optional) {
        start[category.key] = true;
        continue;
      }
      start[category.key] =
        category.key === PREFERENCES_CATEGORY && consent !== null ? consent.preferences : false;
    }
    this.choices.set(start);
    this.problem.set(null);
    this.detail.set(true);
  }

  protected acceptAll(): void {
    this.send('accepted_all', true);
  }

  protected rejectOptional(): void {
    this.send('rejected_optional', false);
  }

  protected saveChoices(): void {
    this.send('custom', this.chosen(PREFERENCES_CATEGORY));
  }

  private send(decision: 'accepted_all' | 'rejected_optional' | 'custom', preferences: boolean): void {
    if (this.saving()) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.legal.recordConsent(decision, preferences).subscribe({
      next: () => {
        this.saving.set(false);
        this.detail.set(false);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
      },
    });
  }
}
