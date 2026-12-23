import { ChangeDetectionStrategy, Component, computed, effect, inject, input, output, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxBadge, HxCopy, HxEmpty, HxError, HxField, HxLoadMore, HxModal, HxSkeleton, ToastService, formatDateTime } from '../../ui';
import { AssistantApi } from './assistant.api';
import {
  BLOCK_LABELS,
  ENTITY_LABELS,
  OutputResult,
  costLabel,
  forwardedViews,
  justificationError,
  proposalStatus,
  readOutput,
  tokensLabel,
} from './assistant.logic';
import { Proposal } from './assistant.model';

interface ProposalCard {
  readonly proposal: Proposal;
  readonly output: OutputResult;
  readonly missing: string;
  readonly status: { label: string; state: 'neutral' | 'ok' | 'warn' | 'hot' | 'cold' };
  readonly entity: string;
  readonly createdAt: string;
  readonly decidedAt: string;
  readonly tokens: string;
  readonly cost: string;
  readonly forwarded: ReturnType<typeof forwardedViews>;
  /** Permissão do módulo de destino que falta a quem está vendo; `null` quando pode aceitar. */
  readonly lacking: string | null;
}

/**
 * Fila de propostas de IA, autocontida: lista, exibe sempre os cinco blocos (origem, evidências,
 * critérios, confiança e limitações) e registra a decisão humana com justificativa.
 *
 * Pode ser embutida em outra tela para mostrar as propostas de um registro:
 * `<app-ai-proposals entityType="transaction" [entityId]="id" status="all" />`.
 * Só consulta a API para quem tem `ai.read`; sem a permissão não exibe nada.
 */
@Component({
  selector: 'app-ai-proposals',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxBadge, HxCopy, HxEmpty, HxError, HxField, HxLoadMore, HxModal, HxSkeleton],
  styleUrl: './assistant.css',
  template: `
    @if (!canRead) {
      <!-- Sem ai.read a tela não consulta nem exibe propostas. -->
    } @else if (list.loading() && list.items().length === 0) {
      <hx-skeleton [count]="4" />
    } @else if (list.error(); as problem) {
      @if (problem.status === 503) {
        <hx-empty label="Assistente indisponível" [message]="problem.detail" />
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="list.reload()">Tentar de novo</button>
        </hx-error>
      }
    } @else if (cards().length === 0) {
      <hx-empty [label]="emptyLabel()" [message]="emptyMessage()" />
    } @else {
      <ul class="proposals">
        @for (card of cards(); track card.proposal.id) {
          <li class="proposal" [attr.data-proposal]="card.proposal.id">
            <header class="head">
              <div>
                <p class="eyebrow">{{ card.proposal.purpose_label }}</p>
                <p class="micro">
                  {{ card.proposal.client_name }} · {{ card.entity }}
                  <hx-copy [value]="card.proposal.entity_id" [truncate]="8" label="Copiar identificador do registro" />
                  · {{ card.createdAt }}
                </p>
              </div>
              <hx-badge [label]="card.status.label" [state]="card.status.state" />
            </header>

            @if (card.output.ok) {
              @let view = card.output.view;
              @if (view.summary) {
                <p class="summary">{{ view.summary }}</p>
              }

              <div class="blocks">
                <section class="block" aria-label="Origem">
                  <h4 class="eyebrow">Origem</h4>
                  <p>{{ view.origin.description }}</p>
                  <p class="micro">Registros analisados: {{ view.origin.sources.join(', ') }}</p>
                  <p class="micro">
                    Provedor {{ view.origin.provider || '—' }} · modelo <span class="mono">{{ view.origin.model || card.proposal.model }}</span> ·
                    prompt <span class="mono">{{ view.origin.promptVersion || card.proposal.prompt_version }}</span>
                  </p>
                  @if (view.origin.dataCategories.length > 0) {
                    <p class="micro">Dados enviados ao provedor: {{ view.origin.dataCategories.join('; ') }}.</p>
                  }
                </section>

                <section class="block" aria-label="Evidências">
                  <h4 class="eyebrow">Evidências</h4>
                  <ul class="plain">
                    @for (evidence of view.evidence; track $index) {
                      <li>
                        <span class="tag">{{ evidence.refLabel }}</span>
                        @if (evidence.excerpt) {
                          <q>{{ evidence.excerpt }}</q>
                        }
                        @if (evidence.note) {
                          <span>{{ evidence.note }}</span>
                        }
                      </li>
                    }
                  </ul>
                </section>

                <section class="block" aria-label="Critérios">
                  <h4 class="eyebrow">Critérios</h4>
                  <ul class="plain">
                    @for (criterion of view.criteria; track $index) {
                      <li>{{ criterion }}</li>
                    }
                  </ul>
                </section>

                <section class="block" aria-label="Confiança">
                  <h4 class="eyebrow">Confiança</h4>
                  <hx-badge [label]="view.confidence.label" [state]="view.confidence.state" />
                  <p>{{ view.confidence.rationale }}</p>
                  <p class="micro">Grau declarado pelo modelo; não é medida estatística.</p>
                </section>

                <section class="block" aria-label="Limitações">
                  <h4 class="eyebrow">Limitações</h4>
                  <ul class="plain">
                    @for (limitation of view.limitations; track $index) {
                      <li>{{ limitation }}</li>
                    }
                  </ul>
                </section>
              </div>

              <section class="items" aria-label="O que é proposto">
                <h4 class="eyebrow">O que é proposto</h4>
                @if (view.items.length === 0) {
                  <p class="micro">O modelo não propôs nenhum item: veja as limitações acima.</p>
                }
                @for (item of view.items; track $index) {
                  <div class="item">
                    <p class="item-title">{{ item.title }}</p>
                    <dl>
                      @for (line of item.lines; track line.label) {
                        <dt class="micro">{{ line.label }}</dt>
                        <dd>{{ line.value }}</dd>
                      }
                    </dl>
                  </div>
                }
                @if (view.discarded.length > 0) {
                  <details>
                    <summary class="micro">{{ view.discarded.length }} elemento(s) da resposta descartado(s) na conferência</summary>
                    <ul class="plain">
                      @for (entry of view.discarded; track $index) {
                        <li class="micro">{{ entry.what }}: {{ entry.reason }}{{ entry.detail ? ' — ' + entry.detail : '' }}</li>
                      }
                    </ul>
                  </details>
                }
              </section>

              <p class="alert" role="note">
                <strong>Proposta de IA, sujeita a revisão humana.</strong> {{ card.proposal.destination }}
              </p>
              <p class="micro">
                Tokens: {{ card.tokens }} · custo estimado: {{ card.cost }} · pedida por {{ card.proposal.requested_by?.full_name || '—' }}
              </p>

              @if (card.proposal.status === 'proposed') {
                @if (canReview) {
                  @if (card.lacking) {
                    <p class="micro" role="note">
                      Aceitar esta proposta encaminha o resultado a outro módulo e exige a permissão
                      <span class="mono">{{ card.lacking }}</span>, que o seu papel não tem. Você ainda pode rejeitá-la.
                    </p>
                  }
                  <div class="cluster">
                    <button type="button" class="primary compact" [disabled]="card.lacking !== null" (click)="open(card.proposal, true)">
                      Aceitar
                    </button>
                    <button type="button" class="ghost compact" (click)="open(card.proposal, false)">Rejeitar</button>
                  </div>
                } @else {
                  <p class="micro" role="note">Seu papel não decide propostas de IA (permissão <span class="mono">ai.review</span>).</p>
                }
              } @else {
                <div class="decision">
                  <p class="micro">
                    {{ card.status.label }} por {{ card.proposal.decided_by?.full_name || '—' }} em {{ card.decidedAt }}
                  </p>
                  <p>{{ card.proposal.decision_justification }}</p>
                  @for (target of card.forwarded; track target.id) {
                    <p class="micro">
                      {{ target.label }}:
                      @if (target.route) {
                        <a [routerLink]="target.route">abrir</a>
                      }
                      <hx-copy [value]="target.id" [truncate]="8" label="Copiar identificador" />
                    </p>
                  }
                </div>
              }
            } @else {
              <!-- BR-102: sem os cinco blocos a proposta não é exibida nem pode ser decidida. -->
              <hx-error
                title="Proposta não exibida"
                [detail]="'A saída gravada não tem os blocos obrigatórios (' + card.missing + '). Sem eles a proposta não é mostrada nem pode ser aceita.'"
              />
            }
          </li>
        }
      </ul>
      <hx-load-more
        [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null" noun="proposta(s)" (more)="list.loadMore()"
      />
    }

    @if (deciding(); as target) {
      <hx-modal [title]="accepting() ? 'Aceitar proposta' : 'Rejeitar proposta'" (closed)="close()">
        <form class="stack" (submit)="decide($event)" novalidate>
          <p>
            {{ target.purpose_label }} · {{ target.client_name }}.
            @if (accepting()) {
              {{ target.destination }}
            } @else {
              A rejeição só registra a sua decisão; nada é encaminhado.
            }
          </p>
          <hx-field
            label="Justificativa" [multiline]="true" [rows]="4" [required]="true" [maxlength]="2000" [(value)]="justification"
            [error]="justificationShown()" hint="Fica registrada na trilha de auditoria com o seu nome."
          />
          @if (problem(); as p) {
            @if (!p.fields['justification']) {
              <p class="alert" role="alert">{{ p.detail }}</p>
            }
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="close()">Cancelar</button>
            <button type="submit" class="primary" [disabled]="saving()">
              {{ saving() ? 'Registrando…' : accepting() ? 'Aceitar proposta' : 'Rejeitar proposta' }}
            </button>
          </div>
        </form>
      </hx-modal>
    }
  `,
})
export class AiProposals {
  private readonly api = inject(AssistantApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Filtros opcionais. `status` aceita `proposed` (padrão), `accepted`, `rejected` ou `all`. */
  readonly status = input('proposed');
  readonly purpose = input('');
  readonly clientId = input('');
  readonly entityType = input('');
  readonly entityId = input('');
  /** Emitido depois de uma decisão registrada, com a proposta atualizada. */
  readonly decided = output<Proposal>();

  protected readonly canRead = this.auth.can('ai.read');
  protected readonly canReview = this.auth.can('ai.review');

  protected readonly list = cursorList<Proposal, Record<string, string>>((params, cursor) =>
    this.api.proposals({ ...params, cursor, limit: 20 }),
  );

  protected readonly deciding = signal<Proposal | null>(null);
  protected readonly accepting = signal(true);
  protected readonly justification = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);

  protected readonly cards = computed<readonly ProposalCard[]>(() =>
    this.list.items().map((proposal) => {
      const output = readOutput(proposal.output, proposal.purpose);
      return {
        proposal,
        output,
        missing: output.ok ? '' : output.missing.map((block) => BLOCK_LABELS[block] ?? block).join(', '),
        status: proposalStatus(proposal.status),
        entity: ENTITY_LABELS[proposal.entity_type] ?? proposal.entity_type,
        createdAt: formatDateTime(proposal.created_at),
        decidedAt: proposal.decided_at ? formatDateTime(proposal.decided_at) : '',
        tokens: `${tokensLabel(proposal.input_tokens)} de entrada, ${tokensLabel(proposal.output_tokens)} de saída`,
        cost: costLabel(proposal.estimated_cost_usd),
        forwarded: forwardedViews(proposal),
        lacking: proposal.forward_permission && !this.auth.can(proposal.forward_permission) ? proposal.forward_permission : null,
      };
    }),
  );

  protected readonly emptyLabel = computed(() => (this.status() === 'proposed' ? 'Nenhuma proposta aguardando decisão' : 'Nenhuma proposta'));
  protected readonly emptyMessage = computed(() =>
    this.entityId() !== ''
      ? 'Nenhuma proposta de IA foi gerada para este registro com os filtros aplicados.'
      : 'Propostas aparecem aqui quando uma análise solicitada termina. Nada é gerado sem pedido e sem consentimento do cliente.',
  );

  protected readonly justificationShown = computed(
    () => this.problem()?.fields['justification'] ?? (this.submitted() ? justificationError(this.justification()) : null),
  );

  constructor() {
    effect(() => {
      const status = this.status();
      const params: Record<string, string> = {};
      const add = (key: string, value: string): void => {
        if (value !== '') {
          params[key] = value;
        }
      };
      add('status', status === 'all' ? '' : status);
      add('purpose', this.purpose());
      add('client_id', this.clientId());
      add('entity_type', this.entityType());
      add('entity_id', this.entityId());
      if (this.canRead) {
        this.list.reload(params);
      }
    });
  }

  /** Recarrega a fila (por exemplo, depois que uma análise termina). */
  refresh(): void {
    if (this.canRead) {
      this.list.reload();
    }
  }

  protected open(proposal: Proposal, accept: boolean): void {
    this.deciding.set(proposal);
    this.accepting.set(accept);
    this.justification.set('');
    this.submitted.set(false);
    this.problem.set(null);
  }

  protected close(): void {
    if (!this.saving()) {
      this.deciding.set(null);
    }
  }

  protected decide(event: Event): void {
    event.preventDefault();
    const target = this.deciding();
    this.submitted.set(true);
    if (!target || this.saving() || justificationError(this.justification()) !== null) {
      return;
    }
    const accept = this.accepting();
    this.saving.set(true);
    this.problem.set(null);
    this.api.decide(target.id, accept, this.justification().trim()).subscribe({
      next: (updated) => {
        this.saving.set(false);
        this.deciding.set(null);
        // Na fila de pendentes a proposta decidida sai; nas demais visões ela é atualizada no lugar.
        if (this.status() === 'proposed') {
          this.list.remove(updated.id);
        } else {
          this.list.replace(updated);
        }
        this.toast.push(accept ? 'Proposta aceita. A decisão foi registrada.' : 'Proposta rejeitada. A decisão foi registrada.', 'ok');
        this.decided.emit(updated);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
      },
    });
  }
}
