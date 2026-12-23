import { Component, DestroyRef, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Router, RouterLink } from '@angular/router';
import { Observable, forkJoin } from 'rxjs';

import { apiResource, cursorList, problemOf } from '../../core/api';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCell,
  HxColumn,
  HxConfirm,
  HxCopy,
  HxCrumb,
  HxDataTable,
  HxDrawer,
  HxEmpty,
  HxError,
  HxField,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxModal,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSegmented,
  HxSelect,
  HxSkeleton,
  HxStatus,
  ToastService,
  formatBytes,
  formatCount,
  formatDateTime,
  todayCivil,
} from '../../ui';
import { IntegrationAuthPanel } from './auth-panel';
import { IntegrationCapabilities } from './capabilities';
import { IntegrationCredentialForm } from './credential-form';
import { BrowserLocation, IntegrationsApi } from './integrations.api';
import {
  ConfirmableAction,
  EVENT_STATUS_OPTIONS,
  RECORD_STATUS_OPTIONS,
  authTypeLabel,
  can,
  confirmText,
  credentialSummary,
  eventStatusLabel,
  eventStatusState,
  implementationLabel,
  intervalLabel,
  isTransient,
  lastSyncLabel,
  recordStatusLabel,
  recordStatusState,
  runStatusLabel,
  runStatusState,
  settingsSummary,
  skippedEntries,
  statusLabel,
  statusState,
  syncCountsText,
  syncError,
  syncTypeLabel,
  syncWindow,
  triggerLabel,
  webhookUnavailableReason,
  webhookUrl,
} from './integrations.logic';
import {
  Connection,
  ConnectionAction,
  CredentialInfo,
  CredentialSpec,
  IntegrationRecord,
  ResourceState,
  SyncMode,
  SyncRun,
  WebhookEvent,
} from './integrations.models';

/** Intervalo de recarga enquanto a conexão está conectando ou sincronizando. */
export const POLL_INTERVAL_MS = 5000;

@Component({
  selector: 'app-integration-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxBadge, HxStatus, HxDataTable, HxCell,
    HxLoadMore, HxEmpty, HxError, HxSkeleton, HxConfirm, HxModal, HxDrawer, HxField, HxSelect, HxSegmented, HxCopy,
    HxJsonView, HxPermission, IntegrationCapabilities, IntegrationCredentialForm, IntegrationAuthPanel,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (connection.value(); as c) {
      <hx-page-header eyebrow="Integração" [title]="c.display_name" [lead]="c.provider_name + ' · ' + c.company_name">
        <hx-badge [label]="status(c.status)" [state]="state(c.status)" />
        <ng-container *hxPermission="'integrations.connect'">
          <button type="button" class="ghost compact" data-action="suspend" [disabled]="busy() || !allowed('suspend')" (click)="askReason('suspend')">Suspender</button>
          <button type="button" class="ghost compact" data-action="resume" [disabled]="busy() || !allowed('resume')" (click)="confirming.set('resume')">Reativar</button>
          <button type="button" class="ghost compact" data-action="disconnect" [disabled]="busy() || !allowed('disconnect')" (click)="askReason('disconnect')">Desconectar</button>
          <button type="button" class="ghost compact" data-action="delete" [disabled]="busy() || !allowed('delete')" (click)="confirming.set('delete')">Excluir</button>
        </ng-container>
      </hx-page-header>

      <p class="alert warn" role="note" data-testid="implementation-note">
        <strong>{{ implementation(c) }}.</strong> {{ c.implementation_note }}
      </p>
      @if (c.status_reason) {
        <p class="alert cold" role="status"><strong>{{ status(c.status) }}:</strong> {{ c.status_reason }}</p>
      }
      @if (c.last_error) {
        <p class="alert" role="alert">
          <strong>Último erro ({{ dateTime(c.last_error_at) }}):</strong> {{ c.last_error }}
        </p>
      }
      @if (polling()) {
        <p class="micro live" role="status">Atualizando automaticamente enquanto a conexão estiver {{ status(c.status).toLowerCase() }}.</p>
      }

      <hx-section label="Conexão">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3" />
          <p class="micro foot">
            <a *hxPermission="'logs.read'" class="btn ghost compact" routerLink="/logs"
               [queryParams]="{ entity_type: 'integration', entity_id: c.id }">Ver trilha de auditoria</a>
          </p>
        </hx-card>
      </hx-section>

      <hx-section label="Credenciais">
        <hx-card>
          <p class="micro">Só os metadados são exibidos. O valor de uma credencial nunca é devolvido pela API nem mostrado aqui.</p>
          <ul class="rows">
            @for (credential of c.credentials ?? []; track credential.kind) {
              <li [attr.data-credential]="credential.kind">
                @if (editing() === credential.kind && specOf(credential); as spec) {
                  <app-integration-credential-form
                    [connectionId]="c.id" [spec]="spec" [info]="credential" [cancellable]="true"
                    (saved)="onCredentialSaved($event)" (cancelled)="editing.set(null)"
                  />
                } @else {
                  <div class="row">
                    <div>
                      <p class="title">{{ credential.label }}{{ credential.required ? '' : ' (opcional)' }}</p>
                      <p class="micro">{{ summary(credential) }}</p>
                      @if (credential.managed) {
                        <p class="micro">Obtida pelo Hermes na autorização; não é digitada.</p>
                      }
                    </div>
                    @if (!credential.managed) {
                      <div class="cluster" *hxPermission="'integrations.connect'">
                        <button type="button" class="ghost compact" data-action="set-credential"
                                [disabled]="busy() || !canSetCredential(credential)" (click)="editing.set(credential.kind)">
                          {{ credential.configured ? 'Rotacionar' : 'Registrar' }}
                        </button>
                        @if (credential.kind === 'webhook_secret' && credential.configured) {
                          <button type="button" class="ghost compact" data-action="revoke-webhook" [disabled]="busy()"
                                  (click)="confirming.set('revoke_webhook')">Revogar</button>
                        }
                      </div>
                    }
                  </div>
                }
              </li>
            } @empty {
              <li><p class="micro">Este provedor não declara credenciais.</p></li>
            }
          </ul>
        </hx-card>
      </hx-section>

      <hx-section label="Autenticação e teste de conexão">
        <hx-card>
          <app-integration-auth-panel [connection]="c" (changed)="apply($event)" />
        </hx-card>
      </hx-section>

      <hx-section label="Capacidades">
        <hx-card>
          <app-integration-capabilities [capabilities]="c.capabilities" />
        </hx-card>
      </hx-section>

      <hx-section label="Recursos sincronizados">
        <hx-card>
          <hx-data-table
            [columns]="resourceColumns" [rows]="c.resources ?? []" [rowKey]="resourceKey" [serverSide]="true"
            emptyLabel="Nenhum recurso" emptyMessage="O adaptador deste provedor não lê nenhum recurso."
          >
            <ng-template hxCell="available" [hxCellOf]="c.resources ?? []" let-row>
              <hx-status [label]="row.available ? 'Será sincronizado' : 'Não será sincronizado'" [state]="row.available ? 'ok' : 'warn'" />
              @if (row.reason) {
                <span class="micro block">{{ row.reason }}</span>
              }
            </ng-template>
          </hx-data-table>
        </hx-card>
      </hx-section>

      <hx-section label="Conta financeira vinculada">
        <hx-card>
          <div class="stack">
            <p class="micro">Conta do Hermes que recebe o extrato lido deste provedor. Recursos que dependem de conta só são sincronizados com uma conta vinculada.</p>
            @if (c.financial_account; as account) {
              <p class="cluster">
                <a class="btn ghost compact" [routerLink]="['/contas', account.id]">{{ account.display_name }}</a>
                <button *hxPermission="'integrations.connect'" type="button" class="ghost compact" data-action="unlink-account"
                        [disabled]="busy()" (click)="confirming.set('unlink_account')">Desvincular</button>
              </p>
            } @else {
              <p>Nenhuma conta vinculada.</p>
            }
            <ng-container *hxPermission="'integrations.connect'">
              @if (accounts.error(); as problem) {
                <hx-error [title]="problem.title" [detail]="problem.detail">
                  <button type="button" class="ghost compact" (click)="accounts.reload()">Tentar de novo</button>
                </hx-error>
              } @else if (!accounts.loading() && accountOptions().length === 0) {
                <p class="micro">
                  A empresa {{ c.company_name }} não tem conta financeira ativa disponível para vincular.
                  <a routerLink="/contas" [queryParams]="{ company_id: c.company_id }">Abrir contas</a>
                </p>
              } @else {
                <div class="cluster controls">
                  <hx-select
                    [label]="c.financial_account ? 'Trocar para a conta' : 'Conta a vincular'" [options]="accountOptions()"
                    placeholder="Escolha a conta" [loading]="accounts.loading()" [(value)]="accountChoice" [disabled]="busy()"
                  />
                  <button type="button" class="primary compact" data-action="link-account"
                          [disabled]="busy() || accountChoice() === ''" (click)="linkAccount()">Vincular</button>
                </div>
              }
            </ng-container>
          </div>
        </hx-card>
      </hx-section>

      <hx-section label="Webhook">
        <hx-card>
          @if (c.webhook.supported) {
            <div class="stack">
              @if (hookUrl(); as url) {
                <div>
                  <p class="eyebrow">URL de entrega</p>
                  <hx-copy [value]="url" label="Copiar URL de entrega" />
                </div>
              }
              @if (c.webhook.scheme) {
                <p><span class="micro">Autenticação dos eventos:</span> <span class="mono">{{ c.webhook.scheme }}</span></p>
              }
              @if (c.webhook.help) {
                <p class="micro">{{ c.webhook.help }}</p>
              }
              <hx-status
                [label]="c.webhook.configured ? 'Segredo do webhook configurado' : 'Segredo do webhook não configurado: os eventos recebidos são rejeitados'"
                [state]="c.webhook.configured ? 'ok' : 'warn'"
              />
            </div>
          } @else {
            <hx-empty label="Webhook indisponível"
                      [message]="webhookReason() ?? (c.provider_name + ' não oferece webhooks; a atualização é por sincronização.')" />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Sincronizações">
        <hx-card>
          <div class="cluster controls" *hxPermission="'integrations.sync'">
            <hx-segmented label="Tipo de sincronização" [options]="modeOptions()" [(value)]="syncMode" [disabled]="busy()" />
            @if (syncMode() === 'full') {
              <hx-field label="A partir de (opcional)" type="date" [(value)]="syncFrom" [max]="today" [disabled]="busy()" />
            }
            <button type="button" class="primary compact" data-action="sync" [disabled]="busy() || !allowed('sync')"
                    (click)="confirming.set('sync')">Sincronizar agora</button>
          </div>
          @if (backfillReason(); as reason) {
            <p class="micro">Sincronização completa indisponível: {{ reason }}</p>
          }
          @if (!allowed('sync')) {
            <p class="micro">A sincronização só pode ser iniciada com a conexão no estado "{{ status('connected') }}" (estado atual: {{ status(c.status) }}).</p>
          }

          <hx-data-table
            [columns]="syncColumns" [rows]="syncs.items()" [rowKey]="syncKey" [serverSide]="true"
            [loading]="syncs.loading()" [error]="syncs.error()?.detail ?? null"
            [clickable]="true" (rowClick)="openRecords($event)"
            emptyLabel="Nenhuma sincronização" emptyMessage="Esta conexão nunca foi sincronizada."
          >
            <ng-template hxCell="status" [hxCellOf]="syncs.items()" let-row>
              <hx-status [label]="runStatus(row.status)" [state]="runState(row.status)" [pulse]="row.status === 'running'" />
            </ng-template>
            <ng-template hxCell="counts" [hxCellOf]="syncs.items()" let-row>
              <span class="micro">{{ counts(row) }}</span>
            </ng-template>
            <ng-template hxCell="detail" [hxCellOf]="syncs.items()" let-row>
              @if (runError(row); as message) {
                <span class="block error">{{ message }}</span>
              }
              @for (skip of skipped(row); track skip.resource) {
                <span class="micro block">{{ skip.resource }} não sincronizado: {{ skip.reason }}</span>
              }
              @if (!runError(row) && skipped(row).length === 0) {
                <span class="micro">—</span>
              }
            </ng-template>
          </hx-data-table>
          <hx-load-more
            [count]="syncs.items().length" [hasMore]="syncs.hasMore()" [loading]="syncs.loadingMore()"
            [error]="syncs.moreError()?.detail ?? null" noun="execução(ões)" (more)="syncs.loadMore()"
          />
          @if (syncs.items().length > 0) {
            <p class="micro">Clique em uma execução para ver os registros coletados e o destino de cada um.</p>
          }
        </hx-card>
      </hx-section>

      @if (c.webhook.supported) {
        <hx-section label="Eventos de webhook">
          <hx-card>
            <div class="cluster controls">
              <hx-select label="Estado do evento" [options]="eventStatusOptions" placeholder="Todos" [(value)]="eventStatus" />
            </div>
            <hx-data-table
              [columns]="eventColumns" [rows]="events.items()" [rowKey]="eventKey" [serverSide]="true"
              [loading]="events.loading()" [error]="events.error()?.detail ?? null"
              [clickable]="true" (rowClick)="eventId.set($event.id)"
              emptyLabel="Nenhum evento" [emptyMessage]="eventStatus() ? 'Nenhum evento neste estado.' : 'Nenhum evento de webhook foi recebido por esta conexão.'"
            >
              <ng-template hxCell="status" [hxCellOf]="events.items()" let-row>
                <hx-status [label]="eventLabel(row.status)" [state]="eventState(row.status)" />
                @if (row.reason) {
                  <span class="micro block">{{ row.reason }}</span>
                }
              </ng-template>
              <ng-template hxCell="signature" [hxCellOf]="events.items()" let-row>
                <hx-status [label]="row.signature_valid ? 'Válida' : 'Inválida ou ausente'" [state]="row.signature_valid ? 'ok' : 'hot'" />
              </ng-template>
            </hx-data-table>
            <hx-load-more
              [count]="events.items().length" [hasMore]="events.hasMore()" [loading]="events.loadingMore()"
              [error]="events.moreError()?.detail ?? null" noun="evento(s)" (more)="events.loadMore()"
            />
          </hx-card>
        </hx-section>
      }

      @if (reasonFor(); as action) {
        <hx-modal [title]="action === 'suspend' ? 'Suspender integração' : 'Desconectar integração'" (closed)="reasonFor.set(null)">
          <form class="stack" (submit)="submitReason($event)" novalidate>
            <hx-field
              [label]="action === 'suspend' ? 'Motivo da suspensão' : 'Motivo (opcional)'" [(value)]="reason" [multiline]="true"
              [rows]="3" [maxlength]="300" [required]="action === 'suspend'" [error]="reasonError()"
              hint="Fica registrado na trilha de auditoria."
            />
            <div class="cluster">
              <button type="button" class="ghost" (click)="reasonFor.set(null)">Cancelar</button>
              <button type="submit" class="primary">Continuar</button>
            </div>
          </form>
        </hx-modal>
      }

      @if (confirmation(); as text) {
        <hx-confirm
          [title]="text.title" [message]="text.message" [confirmLabel]="text.confirmLabel" [irreversible]="text.irreversible"
          (confirmed)="run()" (cancelled)="confirming.set(null)"
        />
      }

      @if (recordsOf(); as run) {
        <hx-drawer [title]="'Registros · ' + syncType(run.sync_type) + ' de ' + dateTime(run.created_at)" (closed)="recordsOf.set(null)">
          <div class="stack">
            <hx-select label="Destino do registro" [options]="recordStatusOptions" placeholder="Todos" [(value)]="recordStatus" />
            @if (records.loading()) {
              <hx-skeleton [count]="5" />
            } @else if (records.error(); as problem) {
              <hx-error [title]="problem.title" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="records.reload()">Tentar de novo</button>
              </hx-error>
            } @else if (records.isEmpty()) {
              <hx-empty label="Nenhum registro" [message]="recordStatus() ? 'Nenhum registro com este destino nesta execução.' : 'Esta execução não coletou registros.'" />
            } @else {
              <ul class="rows">
                @for (record of records.items(); track record.id) {
                  <li>
                    <p class="cluster">
                      <hx-badge [label]="recordLabel(record.status)" [state]="recordState(record.status)" />
                      <span class="mono">{{ record.external_id }}</span>
                    </p>
                    <p class="micro">{{ record.resource }} · {{ record.record_type }} · coletado em {{ dateTime(record.fetched_at) }}</p>
                    @if (record.reason) {
                      <p class="micro">{{ record.reason }}</p>
                    }
                    @if (record.transaction_id) {
                      <a class="btn ghost compact" [routerLink]="['/transacoes', record.transaction_id]">Abrir transação</a>
                    }
                  </li>
                }
              </ul>
              <hx-load-more
                [count]="records.items().length" [hasMore]="records.hasMore()" [loading]="records.loadingMore()"
                [error]="records.moreError()?.detail ?? null" noun="registro(s)" (more)="records.loadMore()"
              />
            }
          </div>
        </hx-drawer>
      }

      @if (eventId()) {
        <hx-drawer title="Evento de webhook" (closed)="eventId.set(null)">
          @if (eventDetail.value(); as event) {
            <div class="stack">
              <hx-key-value [items]="eventFacts()" [columns]="1" />
              @if (event.payload !== null && event.payload !== undefined) {
                <hx-json-view [value]="event.payload" label="Corpo recebido" [expandDepth]="2" />
              } @else {
                <p class="micro">O corpo deste evento não foi guardado (evento rejeitado não tem o conteúdo armazenado).</p>
              }
            </div>
          } @else if (eventDetail.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="eventDetail.reload()">Tentar de novo</button>
            </hx-error>
          } @else {
            <hx-skeleton [count]="5" />
          }
        </hx-drawer>
      }
    } @else if (connection.loading()) {
      <hx-skeleton [count]="8" />
    } @else if (notFound()) {
      <hx-empty label="Integração não encontrada" message="A conexão não existe, foi excluída ou pertence a um cliente fora da sua carteira.">
        <a class="btn ghost compact" routerLink="/integracoes">Voltar à central</a>
      </hx-empty>
    } @else if (connection.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="connection.reload()">Tentar de novo</button>
      </hx-error>
    }
  `,
  styles: `
    p.alert,
    .live {
      margin-bottom: var(--s-4);
    }

    .rows {
      list-style: none;
      margin: var(--s-3) 0 0;
      padding: 0;
    }

    .rows li {
      padding: var(--s-4) 0;
      border-top: 1px solid var(--line);
    }

    .row {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-3);
    }

    .title,
    .error {
      color: var(--fg);
      font-size: 13.5px;
    }

    .block {
      display: block;
      max-width: 60ch;
    }

    .controls {
      align-items: flex-end;
      margin-bottom: var(--s-4);
    }

    .foot {
      margin-top: var(--s-4);
    }
  `,
})
export class IntegrationDetail {
  private readonly api = inject(IntegrationsApi);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);
  private readonly location = inject(BrowserLocation);
  private readonly destroyRef = inject(DestroyRef);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly today = todayCivil();

  protected readonly connection = apiResource({ params: () => this.id(), load: (id) => this.api.get(id) });
  // O catálogo dá os campos de cada credencial e os rótulos das opções; a conexão só traz os metadados.
  private readonly catalog = apiResource({ params: () => true, load: () => this.api.catalog() });
  protected readonly accounts = apiResource({
    params: () => this.connection.value()?.company_id,
    load: (companyId) => this.api.accounts(companyId),
  });

  protected readonly syncs = cursorList<SyncRun, string>((id, cursor) => this.api.syncs(id, cursor));
  protected readonly events = cursorList<WebhookEvent, { id: string; status: string }>((params, cursor) =>
    this.api.webhookEvents(params.id, { status: params.status }, cursor),
  );
  protected readonly records = cursorList<IntegrationRecord, { id: string; sync: string; status: string }>((params, cursor) =>
    this.api.records(params.id, { integration_sync_id: params.sync, status: params.status }, cursor),
  );

  protected readonly busy = signal(false);
  protected readonly editing = signal<string | null>(null);
  protected readonly confirming = signal<ConfirmableAction | null>(null);
  protected readonly reasonFor = signal<'suspend' | 'disconnect' | null>(null);
  protected readonly reason = signal('');
  protected readonly reasonSubmitted = signal(false);
  protected readonly syncMode = signal<string>('incremental');
  protected readonly syncFrom = signal('');
  protected readonly accountChoice = signal('');
  protected readonly eventStatus = signal('');
  protected readonly eventId = signal<string | null>(null);
  protected readonly recordsOf = signal<SyncRun | null>(null);
  protected readonly recordStatus = signal('');

  protected readonly eventDetail = apiResource({
    params: () => {
      const eventId = this.eventId();
      return eventId ? { id: this.id(), eventId } : undefined;
    },
    load: ({ id, eventId }) => this.api.webhookEvent(id, eventId),
  });

  private readonly descriptor = computed(() => {
    const key = this.connection.value()?.provider_key;
    return (this.catalog.value()?.data ?? []).find((item) => item.key === key) ?? null;
  });

  protected readonly notFound = computed(() => this.connection.error()?.status === 404);
  protected readonly polling = computed(() => isTransient(this.connection.value()?.status ?? ''));
  private readonly webhookSupported = computed(() => this.connection.value()?.webhook.supported ?? false);
  protected readonly webhookReason = computed(() => webhookUnavailableReason(this.connection.value()?.capabilities));
  protected readonly hookUrl = computed(() => webhookUrl(this.location.origin(), this.connection.value()?.webhook.path));
  protected readonly backfillReason = computed(() => {
    const capability = (this.connection.value()?.capabilities ?? []).find((c) => c.key === 'historical_backfill');
    return capability && !capability.supported ? (capability.reason ?? 'o provedor não oferece carga histórica.') : null;
  });

  protected readonly modeOptions = computed<readonly HxOption[]>(() => [
    { value: 'incremental', label: 'Incremental' },
    { value: 'full', label: 'Completa', disabled: this.backfillReason() !== null },
  ]);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Integrações', route: '/integracoes' },
    { label: this.connection.value()?.display_name ?? 'Conexão' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const c = this.connection.value();
    if (!c) {
      return [];
    }
    return [
      { label: 'Provedor', value: c.provider_name },
      { label: 'Empresa', value: c.company_name },
      { label: 'Estado', value: statusLabel(c.status), hint: c.status_reason ?? undefined },
      {
        label: 'Conta no provedor',
        value: c.external_account,
        hint: c.external_account ? undefined : 'Informada pelo provedor no teste de conexão, quando ele a identifica.',
      },
      { label: 'Autenticação', value: authTypeLabel(c.auth_type) },
      ...settingsSummary(this.descriptor()?.settings, c.settings),
      { label: 'Última sincronização', value: lastSyncLabel(c.last_sync_at) },
      { label: 'Próxima sincronização', value: c.next_sync_at ? formatDateTime(c.next_sync_at) : 'não agendada' },
      { label: 'Intervalo de sincronização', value: intervalLabel(c.sync_interval_seconds) },
      { label: 'Último teste', value: c.last_test_at ? formatDateTime(c.last_test_at) : 'nunca' },
      { label: 'Última comunicação confirmada', value: c.last_verified_at ? formatDateTime(c.last_verified_at) : 'nunca' },
      { label: 'Registros coletados', value: formatCount(c.record_count) },
      { label: 'Erros registrados', value: formatCount(c.error_count) },
      { label: 'Conectada em', value: c.connected_at ? formatDateTime(c.connected_at) : null },
      { label: 'Desconectada em', value: c.disconnected_at ? formatDateTime(c.disconnected_at) : null },
      { label: 'Criada em', value: formatDateTime(c.created_at) },
      { label: 'Identificador', value: c.id, mono: true, copy: true },
    ];
  });

  protected readonly accountOptions = computed<readonly HxOption[]>(() => {
    const c = this.connection.value();
    return (this.accounts.value()?.data ?? [])
      .filter((account) => account.status !== 'closed' && account.id !== c?.financial_account?.id)
      .map((account) => ({
        value: account.id,
        label:
          `${account.display_name} · ${account.institution_name}` +
          (account.integration_id && account.integration_id !== c?.id ? ' (vinculada a outra integração)' : ''),
        disabled: Boolean(account.integration_id && account.integration_id !== c?.id),
      }));
  });

  protected readonly confirmation = computed(() => {
    const action = this.confirming();
    const c = this.connection.value();
    if (!action || !c) {
      return null;
    }
    return confirmText(action, c, { mode: this.mode(), from: this.syncFrom(), reason: this.reason() });
  });

  protected readonly reasonError = computed(() =>
    this.reasonSubmitted() && this.reasonFor() === 'suspend' && this.reason().trim() === '' ? 'Informe o motivo da suspensão.' : null,
  );

  protected readonly eventFacts = computed<readonly HxKeyValueItem[]>(() => {
    const event = this.eventDetail.value();
    if (!event) {
      return [];
    }
    return [
      { label: 'Estado', value: eventStatusLabel(event.status), hint: event.reason ?? undefined },
      { label: 'Assinatura', value: event.signature_valid ? 'Válida' : 'Inválida ou ausente' },
      { label: 'Tipo do evento', value: event.event_type },
      { label: 'Identificador no provedor', value: event.provider_event_id, mono: true },
      { label: 'Recebido em', value: formatDateTime(event.received_at) },
      { label: 'Processado em', value: event.processed_at ? formatDateTime(event.processed_at) : null },
      { label: 'Tamanho', value: formatBytes(event.payload_size) },
      { label: 'Hash do corpo', value: event.payload_hash, mono: true, copy: true },
    ];
  });

  protected readonly resourceColumns: readonly HxColumn<ResourceState>[] = [
    { key: 'label', label: 'Recurso', value: (r) => r.label },
    { key: 'available', label: 'Situação', value: (r) => (r.available ? 'Será sincronizado' : `Não será sincronizado: ${r.reason ?? ''}`) },
    { key: 'synced_until', label: 'Sincronizado até', value: (r) => (r.synced_until ? formatDateTime(r.synced_until) : 'nunca') },
  ];

  protected readonly syncColumns: readonly HxColumn<SyncRun>[] = [
    { key: 'created_at', label: 'Pedida em', mono: true, value: (r) => formatDateTime(r.created_at) },
    { key: 'sync_type', label: 'Tipo', value: (r) => syncTypeLabel(r.sync_type) },
    { key: 'trigger', label: 'Gatilho', value: (r) => triggerLabel(r.trigger) },
    { key: 'status', label: 'Estado', value: (r) => runStatusLabel(r.status) },
    { key: 'window', label: 'Janela', value: (r) => syncWindow(r) },
    { key: 'attempt', label: 'Tentativas', align: 'right', value: (r) => formatCount(r.attempt) },
    { key: 'counts', label: 'Registros', value: (r) => syncCountsText(r) },
    { key: 'detail', label: 'Erro e recursos pulados', value: (r) => syncError(r) ?? '—' },
  ];

  protected readonly eventColumns: readonly HxColumn<WebhookEvent>[] = [
    { key: 'received_at', label: 'Recebido em', mono: true, value: (e) => formatDateTime(e.received_at) },
    { key: 'event_type', label: 'Tipo', value: (e) => e.event_type ?? '—' },
    { key: 'provider_event_id', label: 'Identificador no provedor', mono: true, value: (e) => e.provider_event_id ?? '—' },
    { key: 'signature', label: 'Assinatura', value: (e) => (e.signature_valid ? 'Válida' : 'Inválida ou ausente') },
    { key: 'status', label: 'Estado', value: (e) => (e.reason ? `${eventStatusLabel(e.status)}: ${e.reason}` : eventStatusLabel(e.status)) },
    { key: 'payload_size', label: 'Tamanho', align: 'right', value: (e) => formatBytes(e.payload_size) },
  ];

  protected readonly eventStatusOptions = EVENT_STATUS_OPTIONS;
  protected readonly recordStatusOptions = RECORD_STATUS_OPTIONS;

  protected readonly resourceKey = (resource: ResourceState): string => resource.resource;
  protected readonly syncKey = (run: SyncRun): string => run.id;
  protected readonly eventKey = (event: WebhookEvent): string => event.id;
  protected readonly status = statusLabel;
  protected readonly state = statusState;
  protected readonly implementation = implementationLabel;
  protected readonly summary = credentialSummary;
  protected readonly runStatus = runStatusLabel;
  protected readonly runState = runStatusState;
  protected readonly runError = syncError;
  protected readonly counts = syncCountsText;
  protected readonly syncType = syncTypeLabel;
  protected readonly eventLabel = eventStatusLabel;
  protected readonly eventState = eventStatusState;
  protected readonly recordLabel = recordStatusLabel;
  protected readonly recordState = recordStatusState;
  protected readonly dateTime = (value: string | null): string => formatDateTime(value);

  private refreshing = false;

  constructor() {
    effect(() => {
      const id = this.id();
      untracked(() => this.syncs.reload(id));
    });

    effect(() => {
      const params = { id: this.id(), status: this.eventStatus() };
      if (this.webhookSupported()) {
        untracked(() => this.events.reload(params));
      }
    });

    effect(() => {
      const run = this.recordsOf();
      const params = { id: this.id(), sync: run?.id ?? '', status: this.recordStatus() };
      if (run) {
        untracked(() => this.records.reload(params));
      }
    });

    // Intervalo simples enquanto o estado é passageiro; o cleanup do effect o remove ao mudar e no destroy.
    effect((onCleanup) => {
      if (!this.polling()) {
        return;
      }
      const timer = setInterval(() => this.refresh(), POLL_INTERVAL_MS);
      onCleanup(() => clearInterval(timer));
    });
  }

  protected allowed(action: ConnectionAction): boolean {
    return can(this.connection.value(), action);
  }

  /** O segredo do webhook pode ser trocado em qualquer estado ativo; as credenciais de acesso seguem `allowed_actions`. */
  protected canSetCredential(credential: CredentialInfo): boolean {
    if (!this.specOf(credential)) {
      return false;
    }
    const status = this.connection.value()?.status ?? '';
    return credential.kind === 'webhook_secret'
      ? status !== 'disconnected' && status !== 'suspended'
      : this.allowed('set_credentials');
  }

  protected specOf(credential: CredentialInfo): CredentialSpec | null {
    return (this.descriptor()?.credentials ?? []).find((spec) => spec.kind === credential.kind) ?? null;
  }

  protected skipped(run: SyncRun): { resource: string; reason: string }[] {
    const labels: Record<string, string> = {};
    for (const resource of this.connection.value()?.resources ?? []) {
      labels[resource.resource] = resource.label;
    }
    return skippedEntries(run, labels);
  }

  protected apply(connection: Connection): void {
    const before = this.connection.value()?.status;
    this.connection.set(connection);
    if (before !== connection.status && isTransient(before ?? '')) {
      this.syncs.reload();
    }
  }

  protected onCredentialSaved(connection: Connection): void {
    this.editing.set(null);
    this.apply(connection);
  }

  protected askReason(action: 'suspend' | 'disconnect'): void {
    this.reason.set('');
    this.reasonSubmitted.set(false);
    this.reasonFor.set(action);
  }

  protected submitReason(event: Event): void {
    event.preventDefault();
    this.reasonSubmitted.set(true);
    const action = this.reasonFor();
    if (!action || this.reasonError() !== null) {
      return;
    }
    this.reasonFor.set(null);
    this.confirming.set(action);
  }

  protected openRecords(run: SyncRun): void {
    this.recordStatus.set('');
    this.recordsOf.set(run);
  }

  protected linkAccount(): void {
    const accountId = this.accountChoice();
    if (accountId === '') {
      return;
    }
    this.call(this.api.setAccount(this.id(), accountId), 'Conta vinculada.', () => this.accountChoice.set(''));
  }

  protected run(): void {
    const action = this.confirming();
    const id = this.id();
    this.confirming.set(null);
    if (!action || this.busy()) {
      return;
    }
    switch (action) {
      case 'sync':
        this.startSync(id);
        return;
      case 'disconnect':
        this.call(this.api.disconnect(id, this.reason()), 'Integração desconectada. As credenciais foram apagadas.');
        return;
      case 'suspend':
        this.call(this.api.suspend(id, this.reason()), 'Integração suspensa.');
        return;
      case 'resume':
        this.call(this.api.resume(id), 'Integração reativada.');
        return;
      case 'revoke_webhook':
        this.call(this.api.revokeWebhookSecret(id), 'Segredo do webhook revogado.');
        return;
      case 'unlink_account':
        this.call(this.api.setAccount(id, null), 'Conta desvinculada.');
        return;
      case 'delete':
        this.remove(id);
        return;
      case 'authorize':
        return;
    }
  }

  private mode(): SyncMode {
    return this.syncMode() === 'full' ? 'full' : 'incremental';
  }

  private call(request: Observable<Connection>, done: string, after?: () => void): void {
    this.busy.set(true);
    request.subscribe({
      next: (connection) => {
        this.busy.set(false);
        this.apply(connection);
        this.toast.push(done, 'ok');
        after?.();
      },
      error: (error: unknown) => this.fail(error),
    });
  }

  private startSync(id: string): void {
    const mode = this.mode();
    this.busy.set(true);
    this.api.sync(id, mode, mode === 'full' ? this.syncFrom() : null).subscribe({
      next: () => {
        this.busy.set(false);
        this.toast.push('Sincronização pedida. O andamento aparece no histórico.', 'ok');
        this.connection.reload();
        this.syncs.reload();
      },
      error: (error: unknown) => this.fail(error),
    });
  }

  private remove(id: string): void {
    this.busy.set(true);
    this.api.remove(id).subscribe({
      next: () => {
        this.busy.set(false);
        this.toast.push('Integração excluída.', 'ok');
        void this.router.navigate(['/integracoes']);
      },
      error: (error: unknown) => this.fail(error),
    });
  }

  private fail(error: unknown): void {
    this.busy.set(false);
    const problem = problemOf(error);
    // O 403 já gera aviso global.
    if (problem.status !== 403) {
      this.toast.push(problem.detail, 'hot', 8000);
    }
    // 409: o estado mudou por fora (worker, outra pessoa); a tela volta a refletir o estado real.
    if (problem.status === 409) {
      this.connection.reload();
    }
  }

  /** Recarga silenciosa da conexão e da primeira página do histórico, sem piscar a tela. */
  private refresh(): void {
    if (this.refreshing || this.busy()) {
      return;
    }
    const id = this.id();
    this.refreshing = true;
    forkJoin({ connection: this.api.get(id, { silent: true }), runs: this.api.syncs(id, null, { silent: true }) })
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe({
        next: ({ connection, runs }) => {
          this.refreshing = false;
          if (id !== this.id()) {
            return;
          }
          this.connection.set(connection);
          const shown = new Set(this.syncs.items().map((run) => run.id));
          const fresh = runs.data ?? [];
          if (fresh.some((run) => !shown.has(run.id))) {
            this.syncs.reload();
          } else {
            fresh.forEach((run) => this.syncs.replace(run));
          }
        },
        error: () => {
          this.refreshing = false;
        },
      });
  }
}
