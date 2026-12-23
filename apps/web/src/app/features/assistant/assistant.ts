import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked, viewChild } from '@angular/core';

import { ApiProblem, apiResource, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCheckbox,
  HxColumn,
  HxCell,
  HxDataTable,
  HxDateRange,
  HxDrawer,
  HxEmpty,
  HxError,
  HxField,
  HxFilterBar,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxModal,
  HxOption,
  HxPageHeader,
  HxProgress,
  HxSegmented,
  HxSelect,
  HxSkeleton,
  HxTab,
  HxTabs,
  ToastService,
  formatDateTime,
  formatMonth,
  routeFilters,
} from '../../ui';
import { AiProposals } from './ai-proposals';
import { AssistantApi } from './assistant.api';
import {
  ENTITY_HINTS,
  ENTITY_LABELS,
  PROPOSAL_STATUS_OPTIONS,
  RUN_STATUS_OPTIONS,
  RequestErrors,
  budgetViews,
  consentRows,
  costLabel,
  hasOpenRuns,
  isMonth,
  justificationError,
  purposeOptions,
  requestBody,
  runStatus,
  tokensLabel,
  validateRequest,
} from './assistant.logic';
import { AiStatus, Consent, PurposeInfo, Run, RunDetail, Usage } from './assistant.model';

type TabKey = 'propostas' | 'solicitar' | 'consentimentos' | 'historico';

/**
 * Assistente (camada de IA). A IA é auxiliar: nada do que aparece aqui altera registro financeiro.
 * Sem provedor configurado a tela mostra exatamente isso e não consulta mais nada — nenhuma resposta
 * é simulada.
 */
@Component({
  selector: 'app-assistant',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxPageHeader, HxCard, HxTabs, HxSkeleton, HxError, HxEmpty, HxBadge, HxFilterBar, HxSegmented, HxSelect, HxField,
    HxDateRange, HxCheckbox, HxModal, HxDrawer, HxDataTable, HxCell, HxLoadMore, HxKeyValue, HxJsonView, HxProgress,
    AiProposals,
  ],
  styleUrl: './assistant.css',
  template: `
    <hx-page-header
      eyebrow="Inteligência" title="Assistente"
      lead="Análises de apoio feitas por IA. Toda saída é uma proposta com origem, evidências, critérios, confiança e limitações, e só vale depois da decisão de uma pessoa."
    />

    @if (status.loading()) {
      <hx-skeleton [count]="5" />
    } @else if (status.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="status.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (status.value(); as s) {
      <hx-card>
        <div class="head">
          <div>
            <p class="eyebrow">Provedor de IA</p>
            @if (s.available) {
              <p>
                {{ s.provider }} · modelo <span class="mono">{{ s.model }}</span>
              </p>
              <p class="micro">
                Dados de cliente só são enviados com consentimento vigente do cliente para a finalidade, e sempre mascarados.
              </p>
            } @else {
              <p>{{ s.reason }}</p>
            }
          </div>
          <hx-badge [label]="s.available ? 'Disponível' : 'Indisponível'" [state]="s.available ? 'ok' : 'warn'" />
        </div>
      </hx-card>

      @if (!s.available) {
        <hx-card>
          <hx-empty
            label="Assistente indisponível"
            [message]="unavailableMessage(s)"
          />
        </hx-card>
        <hx-card>
          <p class="eyebrow">O que o assistente faz quando habilitado</p>
          <ul class="purposes">
            @for (purpose of s.purposes; track purpose.key) {
              <li>
                <strong>{{ purpose.label }}</strong>
                <span>Serve para {{ purpose.description }}.</span>
                <span class="micro">{{ purpose.destination }}</span>
              </li>
            }
          </ul>
        </hx-card>
      } @else {
        <hx-tabs [tabs]="tabs" [value]="tab()" (valueChange)="go($event)" aria-label="Seções do assistente" />

        @switch (tab()) {
          @case ('propostas') {
            <hx-card>
              <hx-filter-bar [activeCount]="proposalFilterCount()" (cleared)="filters.set({ situacao: 'proposed', finalidade: '', cliente: '' })">
                <hx-segmented
                  label="Situação" [options]="proposalStatusOptions"
                  [value]="filters.value().situacao" (valueChange)="filters.set({ situacao: $event || 'proposed' })"
                />
                <hx-select
                  label="Finalidade" [options]="purposeOptions()" placeholder="Todas"
                  [value]="filters.value().finalidade" (valueChange)="filters.set({ finalidade: $event })"
                />
                @if (clientsAvailable()) {
                  <hx-select
                    label="Cliente" [options]="clientOptions()" placeholder="Todos" [loading]="clientsLoading()"
                    [value]="filters.value().cliente" (valueChange)="filters.set({ cliente: $event })"
                  />
                }
                <button type="button" class="ghost compact" (click)="proposals()?.refresh()">Atualizar</button>
              </hx-filter-bar>
              <app-ai-proposals
                [status]="filters.value().situacao" [purpose]="filters.value().finalidade" [clientId]="filters.value().cliente"
              />
            </hx-card>
          }

          @case ('solicitar') {
            <hx-card>
              @if (!canUse) {
                <hx-empty label="Sem permissão" message="Seu papel não solicita análises de IA (permissão ai.use)." />
              } @else {
                <form class="stack" (submit)="request($event)" novalidate>
                  <hx-select
                    label="Finalidade" [options]="purposeOptions()" [required]="true" [allowEmpty]="false" placeholder="Escolha"
                    [value]="filters.value().finalidade" (valueChange)="pickPurpose($event)"
                    [error]="requestShown('purpose')"
                  />

                  @if (purpose(); as p) {
                    <div class="block">
                      <p>Serve para {{ p.description }}.</p>
                      <p class="micro">Dados enviados ao provedor: {{ p.data_sent.join('; ') }}.</p>
                      <p class="micro">Mascarados antes do envio: {{ p.data_masked.join('; ') }}.</p>
                      <p class="micro">{{ p.destination }}</p>
                    </div>

                    @if (p.entity_type === 'company' && clientsAvailable()) {
                      <div class="form-grid">
                        <hx-select
                          label="Cliente" [options]="clientOptions()" [loading]="clientsLoading()" placeholder="Escolha"
                          [value]="filters.value().cliente" (valueChange)="pickClient($event)"
                        />
                        <hx-select
                          label="Empresa" [options]="companyOptions()" [loading]="companies.loading()" [required]="true"
                          placeholder="Escolha" [disabled]="filters.value().cliente === ''"
                          emptyHint="Nenhuma empresa disponível para o cliente escolhido."
                          [value]="filters.value().entidade" (valueChange)="filters.set({ entidade: $event })"
                          [error]="requestShown('entity_id')"
                        />
                      </div>
                    } @else {
                      <hx-field
                        [label]="'Identificador — ' + entityLabel()" [required]="true" [maxlength]="36"
                        [value]="filters.value().entidade" (valueChange)="filters.set({ entidade: $event.trim() })"
                        [error]="requestShown('entity_id')" [hint]="entityHint()"
                      />
                    }

                    @if (p.needs_period) {
                      <hx-date-range
                        label="Período analisado" [(from)]="periodStart" [(to)]="periodEnd"
                        [error]="requestShown('period_start') ?? requestShown('period_end')"
                      />
                    }
                    @if (p.accepts_pages) {
                      <div class="form-grid">
                        <hx-field
                          label="Página inicial" inputmode="numeric" [(value)]="pageStart" [error]="requestShown('page_start')"
                          hint="Opcional. Em branco, o documento inteiro é analisado."
                        />
                        <hx-field label="Página final" inputmode="numeric" [(value)]="pageEnd" [error]="requestShown('page_end')" />
                      </div>
                    }
                  }

                  @if (requestProblem(); as problem) {
                    <p class="alert" role="alert">{{ problem.detail }}</p>
                    @if (problem.status === 409 && canConsent) {
                      <div class="cluster">
                        <button type="button" class="ghost compact" (click)="go('consentimentos')">Ver consentimentos</button>
                      </div>
                    }
                  }

                  <div class="cluster">
                    <button type="submit" class="primary" [disabled]="requesting()">
                      {{ requesting() ? 'Enviando pedido…' : 'Solicitar análise' }}
                    </button>
                  </div>
                  <p class="micro">
                    O pedido entra na fila. A chamada ao provedor só acontece se o cliente tiver consentimento vigente para a
                    finalidade e houver orçamento de tokens no mês.
                  </p>
                </form>
              }
            </hx-card>

            @if (lastRun(); as run) {
              <hx-card>
                <div class="head">
                  <div>
                    <p class="eyebrow">Último pedido desta sessão</p>
                    <p>{{ run.purpose_label }} · {{ run.client_name }}</p>
                    @if (run.failure_reason) {
                      <p role="status">{{ run.failure_reason }}</p>
                    }
                  </div>
                  <hx-badge [label]="lastRunStatus().label" [state]="lastRunStatus().state" />
                </div>
                <div class="cluster">
                  @if (run.status === 'queued' || run.status === 'running') {
                    <button type="button" class="ghost compact" [disabled]="refreshingRun()" (click)="refreshRun()">
                      {{ refreshingRun() ? 'Consultando…' : 'Atualizar situação' }}
                    </button>
                  }
                  @if (run.proposal_id) {
                    <button type="button" class="primary compact" (click)="go('propostas')">Ver proposta</button>
                  }
                </div>
              </hx-card>
            }
          }

          @case ('consentimentos') {
            <hx-card>
              <p class="micro">
                O consentimento é do cliente, por finalidade. Quem registra declara onde está a autorização do cliente; o texto do
                termo, a versão, o autor e a data ficam guardados. Revogar vale para os envios seguintes.
              </p>
              @if (clientsAvailable()) {
                <hx-select
                  label="Cliente" [options]="clientOptions()" [loading]="clientsLoading()" placeholder="Escolha um cliente"
                  [value]="filters.value().cliente" (valueChange)="filters.set({ cliente: $event })"
                />
              } @else if (!clientsLoading()) {
                <p class="alert" role="note">
                  Seu papel não lista clientes: os consentimentos visíveis aparecem abaixo, mas o registro de um novo consentimento
                  exige escolher o cliente.
                </p>
              }
            </hx-card>

            <hx-card>
              @if (consents.loading()) {
                <hx-skeleton [count]="6" />
              } @else if (consents.error(); as problem) {
                <hx-error [title]="problem.title" [detail]="problem.detail">
                  <button type="button" class="ghost compact" (click)="consents.reload()">Tentar de novo</button>
                </hx-error>
              } @else if (filters.value().cliente === '') {
                @if (allConsents().length === 0) {
                  <hx-empty
                    label="Nenhum consentimento registrado"
                    message="Escolha um cliente para ver as finalidades e registrar o consentimento dele. Sem consentimento vigente nenhum dado é enviado ao provedor."
                  />
                } @else {
                  <p class="eyebrow">Consentimentos registrados</p>
                  <div class="scroll">
                    <table>
                      <thead>
                        <tr><th>Cliente</th><th>Finalidade</th><th>Situação</th><th>Registrado</th><th>Revogado</th></tr>
                      </thead>
                      <tbody>
                        @for (consent of allConsents(); track consent.id) {
                          <tr>
                            <td>{{ consent.client_name }}</td>
                            <td>{{ consent.purpose_label }}</td>
                            <td><hx-badge [label]="consent.active ? 'Vigente' : 'Revogado'" [state]="consent.active ? 'ok' : 'neutral'" /></td>
                            <td>{{ when(consent.granted_at) }} · {{ consent.granted_by?.full_name || '—' }}</td>
                            <td>{{ consent.revoked_at ? when(consent.revoked_at) + ' · ' + (consent.revoked_by?.full_name || '—') : '—' }}</td>
                          </tr>
                        }
                      </tbody>
                    </table>
                  </div>
                }
              } @else {
                <ul class="purposes">
                  @for (row of consentRows(); track row.purpose.key) {
                    <li [attr.data-purpose]="row.purpose.key">
                      <div class="head">
                        <strong>{{ row.purpose.label }}</strong>
                        <hx-badge [label]="row.active ? 'Consentimento vigente' : 'Sem consentimento'" [state]="row.active ? 'ok' : 'neutral'" />
                      </div>
                      <span>Serve para {{ row.purpose.description }}.</span>
                      <span class="micro">Dados enviados: {{ row.purpose.data_sent.join('; ') }}.</span>
                      <span class="micro">Mascarados antes do envio: {{ row.purpose.data_masked.join('; ') }}.</span>
                      @if (row.active; as active) {
                        <span class="micro">
                          Registrado em {{ when(active.granted_at) }} por {{ active.granted_by?.full_name || '—' }} · termo
                          <span class="mono">{{ active.term_version }}</span>
                        </span>
                        <span class="micro">Evidência: {{ active.evidence_note }}</span>
                      } @else if (row.lastRevoked; as revoked) {
                        <span class="micro">
                          Revogado em {{ revoked.revoked_at ? when(revoked.revoked_at) : '—' }} por {{ revoked.revoked_by?.full_name || '—' }}:
                          {{ revoked.revoke_reason }}
                        </span>
                      }
                      @if (canConsent) {
                        <div class="cluster">
                          @if (row.active; as active) {
                            <button type="button" class="ghost compact" (click)="openRevoke(active)">Revogar</button>
                          } @else {
                            <button type="button" class="primary compact" (click)="openGrant(row.purpose)">Registrar consentimento</button>
                          }
                        </div>
                      }
                    </li>
                  }
                </ul>
                @if (!canConsent) {
                  <p class="micro" role="note">Seu papel não registra nem revoga consentimentos (permissão ai.consent).</p>
                }
              }
            </hx-card>
          }

          @case ('historico') {
            <hx-card>
              <p class="eyebrow">Uso e custo estimado</p>
              <div class="form-grid">
                <hx-field
                  label="Mês (AAAA-MM)" [maxlength]="7" [value]="filters.value().mes" (valueChange)="filters.set({ mes: $event.trim() })"
                  [error]="monthError()" hint="Em branco, o mês corrente."
                />
              </div>
              @if (usage.loading()) {
                <hx-skeleton [count]="3" />
              } @else if (usage.error(); as problem) {
                <hx-error [title]="problem.title" [detail]="problem.detail">
                  <button type="button" class="ghost compact" (click)="usage.reload()">Tentar de novo</button>
                </hx-error>
              } @else if (usage.value(); as u) {
                @if (u.rows.length === 0) {
                  <hx-empty label="Sem uso no mês" [message]="'Nenhuma análise de IA foi pedida em ' + monthLabel(u) + '.'" />
                } @else {
                  <p class="micro">
                    {{ monthLabel(u) }} · custo estimado em dólares pelos preços configurados na instância; não é a fatura do provedor.
                  </p>
                  @for (budget of budgets(); track budget.clientId) {
                    @if (budget.percent !== null) {
                      <hx-progress
                        [value]="budget.percent"
                        [label]="budget.clientName + ': ' + budget.used + ' de ' + budget.budget + ' tokens do orçamento mensal' + (budget.exceeded ? ' — orçamento esgotado' : '')"
                      />
                    } @else {
                      <p class="micro">{{ budget.clientName }}: {{ budget.used }} tokens (orçamento mensal desligado).</p>
                    }
                  }
                  <div class="scroll">
                    <table>
                      <thead>
                        <tr>
                          <th>Cliente</th><th>Finalidade</th><th class="num">Análises</th><th class="num">Com proposta</th>
                          <th class="num">Chamadas</th><th class="num">Tokens de entrada</th><th class="num">Tokens de saída</th>
                          <th class="num">Custo estimado</th>
                        </tr>
                      </thead>
                      <tbody>
                        @for (row of u.rows; track row.client_id + row.purpose) {
                          <tr>
                            <td>{{ row.client_name }}</td>
                            <td>{{ row.purpose_label }}</td>
                            <td class="num mono">{{ tokens(row.analyses) }}</td>
                            <td class="num mono">{{ tokens(row.succeeded) }}</td>
                            <td class="num mono">{{ tokens(row.provider_calls) }}</td>
                            <td class="num mono">{{ tokens(row.input_tokens) }}</td>
                            <td class="num mono">{{ tokens(row.output_tokens) }}</td>
                            <td class="num mono">{{ cost(row.estimated_cost_usd) }}</td>
                          </tr>
                        }
                      </tbody>
                    </table>
                  </div>
                }
              }
            </hx-card>

            <hx-card>
              <p class="eyebrow">Histórico de análises</p>
              <hx-filter-bar [activeCount]="runFilterCount()" [busy]="runs.loading()" (cleared)="filters.set({ execucao: '', finalidade: '', cliente: '' })">
                <hx-select
                  label="Situação" [options]="runStatusOptions" placeholder="Todas"
                  [value]="filters.value().execucao" (valueChange)="filters.set({ execucao: $event })"
                />
                <hx-select
                  label="Finalidade" [options]="purposeOptions()" placeholder="Todas"
                  [value]="filters.value().finalidade" (valueChange)="filters.set({ finalidade: $event })"
                />
                @if (clientsAvailable()) {
                  <hx-select
                    label="Cliente" [options]="clientOptions()" placeholder="Todos" [loading]="clientsLoading()"
                    [value]="filters.value().cliente" (valueChange)="filters.set({ cliente: $event })"
                  />
                }
                <button type="button" class="ghost compact" (click)="runs.reload()">Atualizar</button>
              </hx-filter-bar>
              @if (openRuns()) {
                <p class="micro" role="status">Há análise na fila ou em execução: use “Atualizar” para ver o desfecho.</p>
              }
              <hx-data-table
                [columns]="runColumns" [rows]="runs.items()" [rowKey]="runKey" [serverSide]="true"
                [loading]="runs.loading()" [error]="runs.error()?.detail ?? null" [clickable]="true" (rowClick)="openRun($event)"
                emptyLabel="Nenhuma análise" emptyMessage="Nenhuma análise de IA corresponde aos filtros aplicados."
              >
                <ng-template hxCell="status" [hxCellOf]="runs.items()" let-row>
                  <hx-badge [label]="statusOf(row).label" [state]="statusOf(row).state" />
                </ng-template>
              </hx-data-table>
              <hx-load-more
                [count]="runs.items().length" [hasMore]="runs.hasMore()" [loading]="runs.loadingMore()"
                [error]="runs.moreError()?.detail ?? null" noun="análise(s)" (more)="runs.loadMore()"
              />
            </hx-card>
          }
        }
      }
    }

    @if (granting(); as target) {
      <hx-modal [title]="'Registrar consentimento — ' + target.label" (closed)="closeConsent()">
        <form class="stack" (submit)="grant($event)" novalidate>
          <p class="micro">Cliente: {{ clientName() }} · versão do termo <span class="mono">{{ termVersion() }}</span></p>
          <p class="term" tabindex="0" aria-label="Texto do termo de consentimento">{{ target.consent_term }}</p>
          <hx-checkbox [(checked)]="termRead" label="Confirmo que o cliente autorizou este termo, nesta versão." />
          @if (consentSubmitted() && !termRead()) {
            <p class="field-error" role="alert">Confirme a autorização do cliente para registrar.</p>
          }
          <hx-field
            label="Onde está a autorização do cliente" [multiline]="true" [rows]="3" [required]="true" [maxlength]="2000"
            [(value)]="consentNote" [error]="consentNoteShown()"
            hint="Ex.: contrato, aditivo ou e-mail, com data e quem autorizou. Não cole dados pessoais além do necessário."
          />
          @if (consentProblem(); as problem) {
            @if (!problem.fields['evidence_note']) {
              <p class="alert" role="alert">{{ problem.detail }}</p>
            }
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="closeConsent()">Cancelar</button>
            <button type="submit" class="primary" [disabled]="consentSaving()">
              {{ consentSaving() ? 'Registrando…' : 'Registrar consentimento' }}
            </button>
          </div>
        </form>
      </hx-modal>
    }

    @if (revoking(); as target) {
      <hx-modal [title]="'Revogar consentimento — ' + target.purpose_label" (closed)="closeConsent()">
        <form class="stack" (submit)="revoke($event)" novalidate>
          <p>
            {{ target.client_name }}. A partir da revogação nenhum dado deste cliente é enviado ao provedor para esta finalidade;
            análises na fila são bloqueadas. O registro do consentimento é preservado.
          </p>
          <hx-field
            label="Motivo da revogação" [multiline]="true" [rows]="3" [required]="true" [maxlength]="2000"
            [(value)]="consentNote" [error]="revokeReasonShown()"
          />
          @if (consentProblem(); as problem) {
            @if (!problem.fields['reason']) {
              <p class="alert" role="alert">{{ problem.detail }}</p>
            }
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="closeConsent()">Cancelar</button>
            <button type="submit" class="primary" [disabled]="consentSaving()">
              {{ consentSaving() ? 'Revogando…' : 'Revogar consentimento' }}
            </button>
          </div>
        </form>
      </hx-modal>
    }

    @if (selectedRun(); as id) {
      <hx-drawer title="Análise de IA" (closed)="selectedRun.set(null)">
        @if (runDetail.loading()) {
          <hx-skeleton [count]="6" />
        } @else if (runDetail.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="runDetail.reload()">Tentar de novo</button>
          </hx-error>
        } @else if (runDetail.value(); as run) {
          <div class="stack">
            <hx-badge [label]="statusOf(run).label" [state]="statusOf(run).state" />
            @if (run.failure_reason) {
              <p class="alert" role="note">{{ run.failure_reason }}</p>
            }
            <hx-key-value [items]="runFacts()" [columns]="2" />
            @if (run.sent_payload) {
              <hx-json-view [value]="run.sent_payload" label="Corpo enviado ao provedor (dados já mascarados, sem credencial)" [expandDepth]="1" />
            } @else {
              <p class="micro">Nada foi enviado ao provedor nesta análise.</p>
            }
          </div>
        }
      </hx-drawer>
    }
  `,
})
export class Assistant {
  private readonly api = inject(AssistantApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly canUse = this.auth.can('ai.use');
  protected readonly canConsent = this.auth.can('ai.consent');

  /** A URL é a fonte da verdade: `/assistente?aba=solicitar&finalidade=…&entidade=…` abre o pedido preenchido. */
  protected readonly filters = routeFilters({
    aba: 'propostas', situacao: 'proposed', finalidade: '', cliente: '', entidade: '', execucao: '', mes: '',
  });

  protected readonly status = apiResource({ params: () => true, load: () => this.api.status() });
  protected readonly available = computed(() => this.status.value()?.available === true);

  protected readonly tabs: readonly HxTab[] = [
    { label: 'Propostas', value: 'propostas' },
    { label: 'Solicitar análise', value: 'solicitar', permission: 'ai.use' },
    { label: 'Consentimentos', value: 'consentimentos' },
    { label: 'Histórico e uso', value: 'historico' },
  ];
  protected readonly tab = computed<TabKey>(() => {
    const raw = this.filters.value().aba;
    return raw === 'solicitar' || raw === 'consentimentos' || raw === 'historico' ? raw : 'propostas';
  });

  protected readonly proposalStatusOptions = PROPOSAL_STATUS_OPTIONS;
  protected readonly runStatusOptions = RUN_STATUS_OPTIONS;
  protected readonly purposes = computed<readonly PurposeInfo[]>(() => this.status.value()?.purposes ?? []);
  protected readonly purposeOptions = computed(() => purposeOptions(this.purposes()));
  protected readonly purpose = computed(() => this.purposes().find((p) => p.key === this.filters.value().finalidade) ?? null);
  protected readonly termVersion = computed(() => this.status.value()?.consent_term_version ?? '');
  protected readonly entityLabel = computed(() => this.purpose()?.entity_label ?? '');
  protected readonly entityHint = computed(() => ENTITY_HINTS[this.purpose()?.entity_type ?? ''] ?? null);

  protected readonly proposals = viewChild(AiProposals);

  protected unavailableMessage(status: AiStatus): string {
    const base =
      'O provedor de IA não está configurado nesta instância. Nenhuma análise é feita e nenhuma resposta é simulada.';
    const reason = status.reason?.trim();
    return reason ? `${base} ${reason}` : base;
  }

  /* clientes e empresas (seletores acessórios) */
  protected readonly clientOptions = signal<readonly HxOption[]>([]);
  protected readonly clientsLoading = signal(false);
  protected readonly clientsAvailable = signal(false);
  protected readonly clientName = computed(
    () => this.clientOptions().find((option) => option.value === this.filters.value().cliente)?.label ?? '—',
  );
  protected readonly companies = apiResource({
    params: () => {
      const client = this.filters.value().cliente;
      return this.available() && this.tab() === 'solicitar' && this.purpose()?.entity_type === 'company' && client !== '' ? client : undefined;
    },
    load: (client) => this.api.companies(client),
  });
  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.data ?? []).map((company) => ({ value: company.id, label: company.trade_name || company.legal_name })),
  );

  /* pedido de análise */
  protected readonly periodStart = signal('');
  protected readonly periodEnd = signal('');
  protected readonly pageStart = signal('');
  protected readonly pageEnd = signal('');
  protected readonly requestSubmitted = signal(false);
  protected readonly requesting = signal(false);
  protected readonly requestProblem = signal<ApiProblem | null>(null);
  protected readonly lastRun = signal<Run | null>(null);
  protected readonly refreshingRun = signal(false);
  protected readonly lastRunStatus = computed(() => runStatus(this.lastRun()?.status ?? ''));
  private readonly requestForm = computed(() => ({
    purpose: this.purpose(),
    entityId: this.filters.value().entidade,
    periodStart: this.periodStart(),
    periodEnd: this.periodEnd(),
    pageStart: this.pageStart(),
    pageEnd: this.pageEnd(),
  }));
  private readonly requestErrors = computed<RequestErrors>(() => validateRequest(this.requestForm()));

  /* consentimentos */
  protected readonly consents = apiResource({
    params: () => (this.available() && this.tab() === 'consentimentos' ? { client: this.filters.value().cliente } : undefined),
    load: ({ client }) => this.api.consents(client),
  });
  protected readonly allConsents = computed<readonly Consent[]>(() => this.consents.value()?.data ?? []);
  protected readonly consentRows = computed(() => consentRows(this.purposes(), this.allConsents()));
  protected readonly granting = signal<PurposeInfo | null>(null);
  protected readonly revoking = signal<Consent | null>(null);
  protected readonly termRead = signal(false);
  protected readonly consentNote = signal('');
  protected readonly consentSubmitted = signal(false);
  protected readonly consentSaving = signal(false);
  protected readonly consentProblem = signal<ApiProblem | null>(null);
  protected readonly consentNoteShown = computed(
    () =>
      this.consentProblem()?.fields['evidence_note'] ??
      (this.consentSubmitted() ? justificationError(this.consentNote(), 'onde está a autorização do cliente') : null),
  );
  protected readonly revokeReasonShown = computed(
    () => this.consentProblem()?.fields['reason'] ?? (this.consentSubmitted() ? justificationError(this.consentNote(), 'o motivo') : null),
  );

  /* histórico e uso */
  protected readonly runs = cursorList<Run, Record<string, string>>((params, cursor) => this.api.runs({ ...params, cursor, limit: 50 }));
  protected readonly openRuns = computed(() => hasOpenRuns(this.runs.items()));
  protected readonly monthError = computed(() => {
    const month = this.filters.value().mes;
    return month === '' || isMonth(month) ? null : 'Use o formato AAAA-MM.';
  });
  protected readonly usage = apiResource({
    params: () => {
      const month = this.filters.value().mes;
      return this.available() && this.tab() === 'historico' && (month === '' || isMonth(month))
        ? { month, client: this.filters.value().cliente }
        : undefined;
    },
    load: ({ month, client }) => this.api.usage({ month, client_id: client }),
  });
  protected readonly budgets = computed(() => {
    const usage = this.usage.value();
    return usage ? budgetViews(usage) : [];
  });
  protected readonly selectedRun = signal<string | null>(null);
  protected readonly runDetail = apiResource({
    params: () => this.selectedRun() ?? undefined,
    load: (id) => this.api.run(id),
  });
  protected readonly runFacts = computed<readonly HxKeyValueItem[]>(() => {
    const run: RunDetail | undefined = this.runDetail.value();
    if (!run) {
      return [];
    }
    return [
      { label: 'Finalidade', value: run.purpose_label },
      { label: 'Cliente', value: run.client_name },
      { label: ENTITY_LABELS[run.entity_type] ?? run.entity_type, value: run.entity_id, mono: true, copy: true },
      { label: 'Pedida por', value: run.requested_by?.full_name },
      { label: 'Pedida em', value: formatDateTime(run.requested_at) },
      { label: 'Encerrada em', value: run.finished_at ? formatDateTime(run.finished_at) : null },
      { label: 'Modelo', value: run.model, mono: true },
      { label: 'Versão do prompt', value: run.prompt_version, mono: true },
      { label: 'Chamadas ao provedor', value: tokensLabel(run.provider_calls) },
      { label: 'Tokens de entrada', value: run.input_tokens === null ? null : tokensLabel(run.input_tokens), hint: 'Sem valor enquanto não há resposta do provedor.' },
      { label: 'Tokens de saída', value: run.output_tokens === null ? null : tokensLabel(run.output_tokens) },
      { label: 'Custo estimado', value: run.estimated_cost_usd === null ? null : costLabel(run.estimated_cost_usd) },
      { label: 'Identificador da análise', value: run.id, mono: true, copy: true },
    ];
  });

  protected readonly runColumns: readonly HxColumn<Run>[] = [
    { key: 'requested_at', label: 'Pedida em', mono: true, value: (run) => formatDateTime(run.requested_at) },
    { key: 'purpose', label: 'Finalidade', value: (run) => run.purpose_label },
    { key: 'client', label: 'Cliente', value: (run) => run.client_name },
    { key: 'status', label: 'Situação', value: (run) => runStatus(run.status).label },
    { key: 'tokens', label: 'Tokens (entrada / saída)', align: 'right', value: (run) => `${tokensLabel(run.input_tokens)} / ${tokensLabel(run.output_tokens)}` },
    { key: 'cost', label: 'Custo estimado', align: 'right', value: (run) => costLabel(run.estimated_cost_usd) },
    { key: 'reason', label: 'Motivo', value: (run) => run.failure_reason ?? '' },
  ];
  protected readonly runKey = (run: Run): string => run.id;

  protected readonly proposalFilterCount = computed(() => {
    const f = this.filters.value();
    return (f.situacao !== 'proposed' ? 1 : 0) + (f.finalidade !== '' ? 1 : 0) + (f.cliente !== '' ? 1 : 0);
  });
  protected readonly runFilterCount = computed(() => {
    const f = this.filters.value();
    return (f.execucao !== '' ? 1 : 0) + (f.finalidade !== '' ? 1 : 0) + (f.cliente !== '' ? 1 : 0);
  });

  constructor() {
    // Nada além do estado é consultado enquanto o provedor não estiver disponível.
    effect(() => {
      if (!this.available()) {
        return;
      }
      untracked(() => this.loadClients());
    });
    effect(() => {
      if (!this.available() || this.tab() !== 'historico') {
        return;
      }
      const f = this.filters.value();
      const params: Record<string, string> = {};
      if (f.execucao !== '') {
        params['status'] = f.execucao;
      }
      if (f.finalidade !== '') {
        params['purpose'] = f.finalidade;
      }
      if (f.cliente !== '') {
        params['client_id'] = f.cliente;
      }
      untracked(() => this.runs.reload(params));
    });
  }

  private loadClients(): void {
    if (!this.auth.can('clients.read') || this.clientsLoading() || this.clientsAvailable()) {
      return;
    }
    this.clientsLoading.set(true);
    this.api.clients().subscribe({
      next: (response) => {
        this.clientOptions.set((response.data ?? []).map((client) => ({ value: client.id, label: client.trade_name || client.legal_name })));
        this.clientsAvailable.set(true);
        this.clientsLoading.set(false);
      },
      error: () => this.clientsLoading.set(false),
    });
  }

  protected go(tab: string | undefined): void {
    this.filters.set({ aba: tab ?? 'propostas' });
  }

  protected when(value: string): string {
    return formatDateTime(value);
  }

  protected tokens(value: number): string {
    return tokensLabel(value);
  }

  protected cost(value: string | null): string {
    return costLabel(value);
  }

  protected monthLabel(usage: Usage): string {
    return formatMonth(usage.month);
  }

  protected statusOf(run: Run): ReturnType<typeof runStatus> {
    return runStatus(run.status);
  }

  /* ---------------------------------------------------------------- pedido */

  protected pickPurpose(key: string): void {
    const previous = this.purpose();
    const next = this.purposes().find((p) => p.key === key) ?? null;
    // O registro escolhido só vale para o mesmo tipo de entidade.
    this.filters.set({ finalidade: key, entidade: previous && next && previous.entity_type === next.entity_type ? this.filters.value().entidade : '' });
    this.requestSubmitted.set(false);
    this.requestProblem.set(null);
  }

  protected pickClient(client: string): void {
    this.filters.set({ cliente: client, entidade: '' });
  }

  protected requestShown(field: keyof RequestErrors): string | null {
    const apiField = field === 'purpose' ? 'purpose' : field;
    return this.requestProblem()?.fields[apiField] ?? (this.requestSubmitted() ? (this.requestErrors()[field] ?? null) : null);
  }

  protected request(event: Event): void {
    event.preventDefault();
    this.requestSubmitted.set(true);
    if (this.requesting() || Object.keys(this.requestErrors()).length > 0) {
      return;
    }
    this.requesting.set(true);
    this.requestProblem.set(null);
    this.api.requestAnalysis(requestBody(this.requestForm())).subscribe({
      next: (run) => {
        this.requesting.set(false);
        this.requestSubmitted.set(false);
        this.lastRun.set(run);
        this.toast.push('Análise na fila. Acompanhe a situação abaixo ou no histórico.', 'ok');
      },
      error: (error: unknown) => {
        this.requesting.set(false);
        this.requestProblem.set(problemOf(error));
      },
    });
  }

  protected refreshRun(): void {
    const run = this.lastRun();
    if (!run || this.refreshingRun()) {
      return;
    }
    this.refreshingRun.set(true);
    this.api.run(run.id).subscribe({
      next: (fresh) => {
        this.refreshingRun.set(false);
        this.lastRun.set(fresh);
      },
      error: (error: unknown) => {
        this.refreshingRun.set(false);
        this.toast.push(problemOf(error).detail, 'hot');
      },
    });
  }

  protected openRun(run: Run): void {
    this.selectedRun.set(run.id);
  }

  /* ---------------------------------------------------------------- consentimentos */

  protected openGrant(purpose: PurposeInfo): void {
    this.resetConsentForm();
    this.granting.set(purpose);
  }

  protected openRevoke(consent: Consent): void {
    this.resetConsentForm();
    this.revoking.set(consent);
  }

  private resetConsentForm(): void {
    this.termRead.set(false);
    this.consentNote.set('');
    this.consentSubmitted.set(false);
    this.consentProblem.set(null);
  }

  protected closeConsent(): void {
    if (!this.consentSaving()) {
      this.granting.set(null);
      this.revoking.set(null);
    }
  }

  protected grant(event: Event): void {
    event.preventDefault();
    const purpose = this.granting();
    const client = this.filters.value().cliente;
    this.consentSubmitted.set(true);
    if (!purpose || client === '' || this.consentSaving() || !this.termRead() || justificationError(this.consentNote()) !== null) {
      return;
    }
    this.consentSaving.set(true);
    this.consentProblem.set(null);
    this.api
      .grantConsent({ client_id: client, purpose: purpose.key, term_version: this.termVersion(), evidence_note: this.consentNote().trim() })
      .subscribe({
        next: () => this.consentDone('Consentimento registrado.'),
        error: (error: unknown) => this.consentFailed(error),
      });
  }

  protected revoke(event: Event): void {
    event.preventDefault();
    const consent = this.revoking();
    this.consentSubmitted.set(true);
    if (!consent || this.consentSaving() || justificationError(this.consentNote()) !== null) {
      return;
    }
    this.consentSaving.set(true);
    this.consentProblem.set(null);
    this.api.revokeConsent(consent.id, this.consentNote().trim()).subscribe({
      next: () => this.consentDone('Consentimento revogado.'),
      error: (error: unknown) => this.consentFailed(error),
    });
  }

  private consentDone(message: string): void {
    this.consentSaving.set(false);
    this.granting.set(null);
    this.revoking.set(null);
    this.toast.push(message, 'ok');
    this.consents.reload();
  }

  private consentFailed(error: unknown): void {
    this.consentSaving.set(false);
    this.consentProblem.set(problemOf(error));
  }
}
