import { Component, computed, effect, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, Collection, apiResource, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCell,
  HxColumn,
  HxConfirm,
  HxCrumb,
  HxDataTable,
  HxEmpty,
  HxError,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxMenu,
  HxMenuItem,
  HxModal,
  HxMoney,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSkeleton,
  ToastService,
  formatCount,
  formatDate,
  formatDateTime,
  formatMoney,
  formatTaxId,
} from '../../ui';
import { accountKindLabel } from '../accounts/account.models';
import { CompanyForm } from '../companies/company-form';
import { Company, companyStatusLabel, companyStatusState, taxRegimeLabel } from '../companies/company.models';
import { ClientForm } from './client-form';
import {
  CLIENT_DIMENSIONS,
  CLIENT_STATUS_OPTIONS,
  Client,
  ClientDimension,
  ClientOverview,
  RESTRICTED_SCOPE,
  TotalRow,
  clientDimensionParams,
  clientStatusLabel,
  clientStatusState,
  ingestionStatusLabel,
  movementTotalRows,
  transactionTotalRows,
} from './client.models';
import { explainBlocked } from './shared';

type Pending = { kind: 'status'; status: string } | { kind: 'delete' };

/** Itens do menu de ações: uma mudança de situação por situação diferente da atual, e a exclusão. */
export function clientActions(status: string): HxMenuItem[] {
  return [
    ...CLIENT_STATUS_OPTIONS.filter((o) => o.value !== status).map((o) => ({
      key: `status:${o.value}`,
      label: o.value === 'archived' ? 'Arquivar cliente' : `Mudar situação para ${o.label}`,
      permission: 'clients.write',
    })),
    { key: 'delete', label: 'Excluir cadastro', danger: true, permission: 'clients.delete' },
  ];
}

export function statusConfirmMessage(client: Client, status: string): string {
  if (status === 'archived') {
    return (
      `Arquivar ${client.legal_name}? O cadastro e todo o histórico financeiro são preservados; ` +
      'o cliente apenas deixa de ser tratado como relacionamento ativo. A situação pode ser alterada de novo depois.'
    );
  }
  return `Mudar a situação de ${client.legal_name} de "${clientStatusLabel(client.status)}" para "${clientStatusLabel(status)}"?`;
}

@Component({
  selector: 'app-client-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxSection, HxKeyValue, HxBadge, HxMenu, HxDataTable, HxCell,
    HxMoney, HxLoadMore, HxEmpty, HxError, HxSkeleton, HxConfirm, HxModal, HxPermission, ClientForm, CompanyForm,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (overview.value(); as o) {
      <hx-page-header eyebrow="Cliente" [title]="o.client.legal_name" [lead]="o.client.trade_name">
        <hx-badge [label]="statusLabel(o.client.status)" [state]="statusState(o.client.status)" />
        <button *hxPermission="'clients.write'" type="button" class="ghost compact" (click)="editing.set(true)">Editar</button>
        <hx-menu [items]="actions()" label="Ações do cliente" [disabled]="busy()" (picked)="onAction($event)" />
      </hx-page-header>

      <hx-section label="Dados cadastrais">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3" />
        </hx-card>
      </hx-section>

      <hx-section label="Contatos">
        <hx-card>
          @if (o.client.contacts.length === 0) {
            <hx-empty label="Nenhum contato" message="Nenhum contato foi cadastrado para este cliente." />
          } @else {
            <ul class="contacts">
              @for (contact of o.client.contacts; track $index) {
                <li>
                  <strong>{{ contact.name }}</strong>
                  <span class="micro">{{ contact.role ?? 'função não informada' }}</span>
                  <span>{{ contact.email ?? '—' }}</span>
                  <span class="mono">{{ contact.phone ?? '—' }}</span>
                </li>
              }
            </ul>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Empresas">
        <hx-card>
          <div class="head">
            <div class="cluster">
              <span class="figure">{{ count(o.companies.total) }}</span>
              @for (item of o.companies.by_status; track item.key) {
                <a class="tag" routerLink="/empresas" [queryParams]="{ client_id: o.client.id, status: item.key }">
                  {{ companyStatus(item.key) }} · {{ count(item.count) }}
                </a>
              }
            </div>
            <div class="cluster">
              <a class="btn ghost compact" routerLink="/empresas" [queryParams]="{ client_id: o.client.id }">Ver empresas</a>
              <button *hxPermission="'companies.write'" type="button" class="ghost compact" (click)="addingCompany.set(true)">
                Nova empresa
              </button>
            </div>
          </div>
          @if (canReadCompanies) {
            <hx-data-table
              [columns]="companyColumns" [rows]="companies.items()" [rowKey]="companyKey" [serverSide]="true"
              [loading]="companies.loading()" [error]="companies.error()?.detail ?? null"
              [clickable]="true" (rowClick)="openCompany($event)"
              emptyLabel="Nenhuma empresa"
              emptyMessage="Este cliente ainda não tem empresa cadastrada. Contas e importações dependem de uma empresa."
            >
              <ng-template hxCell="status" [hxCellOf]="companies.items()" let-row>
                <hx-badge [label]="companyStatus(row.status)" [state]="companyState(row.status)" />
              </ng-template>
            </hx-data-table>
            <hx-load-more
              [count]="companies.items().length" [hasMore]="companies.hasMore()" [loading]="companies.loadingMore()"
              [error]="companies.moreError()?.detail ?? null" noun="empresa(s)" (more)="companies.loadMore()"
            />
          } @else {
            <p class="micro">Seu papel não tem permissão para listar empresas (companies.read).</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Contas financeiras">
        <hx-card>
          <div class="head">
            <span class="figure">{{ count(o.financial_accounts.total) }}</span>
            <a class="btn ghost compact" routerLink="/contas" [queryParams]="{ client_id: o.client.id }">Ver contas</a>
          </div>
          @if (o.financial_accounts.total === 0) {
            <hx-empty label="Nenhuma conta" message="Nenhuma conta financeira cadastrada para as empresas deste cliente." />
          } @else {
            <ul class="counts">
              @for (item of o.financial_accounts.by_kind; track item.key) {
                <li>
                  <a routerLink="/contas" [queryParams]="{ client_id: o.client.id, kind: item.key }">{{ accountKind(item.key) }}</a>
                  <span class="mono">{{ count(item.count) }}</span>
                </li>
              }
            </ul>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Importações">
        <hx-card>
          <div class="head">
            <span class="figure">{{ count(o.ingestions.total) }}</span>
            <a class="btn ghost compact" routerLink="/importacao" [queryParams]="{ client_id: o.client.id }">Ver importações</a>
          </div>
          @if (o.ingestions.total === 0) {
            <hx-empty label="Nenhuma importação" message="Nenhum arquivo foi enviado para este cliente ainda." />
          } @else {
            <ul class="counts">
              @for (item of o.ingestions.by_status; track item.key) {
                <li>
                  <a routerLink="/importacao" [queryParams]="{ client_id: o.client.id, status: item.key }">{{ ingestionStatus(item.key) }}</a>
                  <span class="mono">{{ count(item.count) }}</span>
                </li>
              }
            </ul>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Transações">
        <hx-card>
          <div class="head">
            <span class="figure">{{ count(o.transactions.count) }}</span>
            <a class="btn ghost compact" routerLink="/transacoes" [queryParams]="{ client_id: o.client.id }">Ver transações</a>
          </div>
          @if (o.transactions.count === 0) {
            <hx-empty label="Nenhuma transação" message="Nenhuma transação registrada para este cliente. Sem registros não há total a exibir." />
          } @else {
            <p class="micro">
              Primeira em {{ dateTime(o.transactions.first_occurred_at) }} · última em {{ dateTime(o.transactions.last_occurred_at) }}
            </p>
            <hx-data-table [columns]="transactionColumns" [rows]="transactionRows()" [rowKey]="totalKey" [serverSide]="true">
              <ng-template hxCell="amount" [hxCellOf]="transactionRows()" let-row>
                <hx-money [value]="row.amount" [currency]="row.currency" />
              </ng-template>
            </hx-data-table>
            <p class="micro">Valor bruto por moeda, sentido e situação. As linhas não são somadas entre si.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Movimentações">
        <hx-card>
          <div class="head">
            <span class="figure">{{ count(o.movements.count) }}</span>
            <a class="btn ghost compact" routerLink="/movimentacoes" [queryParams]="{ client_id: o.client.id }">Ver movimentações</a>
          </div>
          @if (o.movements.count === 0) {
            <hx-empty label="Nenhuma movimentação" message="Nenhuma movimentação de extrato registrada para este cliente." />
          } @else {
            <p class="micro">
              Primeira em {{ dateTime(o.movements.first_occurred_at) }} · última em {{ dateTime(o.movements.last_occurred_at) }}
            </p>
            <hx-data-table [columns]="movementColumns" [rows]="movementRows()" [rowKey]="totalKey" [serverSide]="true">
              <ng-template hxCell="amount" [hxCellOf]="movementRows()" let-row>
                <hx-money [value]="row.amount" [currency]="row.currency" />
              </ng-template>
            </hx-data-table>
            <p class="micro">Valor por moeda e sentido. Entradas e saídas não são compensadas e moedas não são somadas.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Outras dimensões">
        <hx-card>
          <p class="micro">
            Estas dimensões têm tela própria e os atalhos abaixo as abrem já recortadas por este cliente.
            Nenhuma contagem aparece aqui: o resumo do cliente não apura esses números, e um zero afirmaria
            o que não foi apurado.
          </p>
          <ul class="counts" data-test="dimensions">
            @for (item of dimensions; track item.linkLabel) {
              <li>
                <span class="dimension">
                  <span>{{ item.label }}</span>
                  <span class="micro">{{ item.note }}</span>
                  @if (item.caveat; as caveat) {
                    <span class="micro">{{ caveat }}</span>
                  }
                  @if (!can(item.permission)) {
                    <span class="micro">Seu papel não tem a permissão {{ item.permission }}.</span>
                  }
                </span>
                @if (can(item.permission)) {
                  <a class="btn ghost compact" [routerLink]="item.route" [queryParams]="dimensionParams(item, o.client.id)">
                    {{ item.linkLabel }}
                  </a>
                } @else {
                  <span class="tag grid">sem permissão</span>
                }
              </li>
            }
          </ul>
        </hx-card>
      </hx-section>

      @if (editing()) {
        <app-client-form [client]="o.client" (closed)="editing.set(false)" (saved)="onSaved()" />
      }
      @if (addingCompany()) {
        <app-company-form [clientId]="o.client.id" [clientName]="o.client.legal_name"
                          (closed)="addingCompany.set(false)" (saved)="onCompanyCreated($event)" />
      }
      @if (pending(); as action) {
        @if (action.kind === 'delete') {
          <hx-confirm
            title="Excluir cadastro"
            [message]="'Excluir o cadastro de ' + o.client.legal_name + '? A exclusão só é aceita para cliente sem empresa, conta ou dado financeiro; havendo histórico, o servidor recusa e o caminho é arquivar.'"
            confirmLabel="Excluir" [irreversible]="true" (confirmed)="confirm()" (cancelled)="pending.set(null)"
          />
        } @else {
          <hx-confirm
            [title]="action.status === 'archived' ? 'Arquivar cliente' : 'Mudar situação'"
            [message]="statusMessage(o.client, action.status)"
            [confirmLabel]="action.status === 'archived' ? 'Arquivar' : 'Alterar'"
            (confirmed)="confirm()" (cancelled)="pending.set(null)"
          />
        }
      }
      @if (blocked(); as reason) {
        <hx-modal title="Exclusão recusada" (closed)="blocked.set(null)">
          <div class="stack">
            <p class="alert warn" role="alert">{{ reason }}</p>
            <p>
              O histórico financeiro não pode ficar sem titular, por isso um cliente com empresas, contas ou dados
              financeiros não é excluído. Arquivar encerra o relacionamento e preserva tudo.
            </p>
            <div class="cluster">
              <button type="button" class="ghost" (click)="blocked.set(null)">Fechar</button>
              @if (o.client.status !== 'archived') {
                <button *hxPermission="'clients.write'" type="button" class="primary" (click)="archiveInstead()">Arquivar cliente</button>
              }
            </div>
          </div>
        </hx-modal>
      }
    } @else if (overview.loading()) {
      <hx-skeleton [count]="8" />
    } @else if (notFound()) {
      <hx-empty label="Cliente não encontrado" message="O cadastro não existe ou está fora da sua carteira.">
        <a class="btn ghost compact" routerLink="/clientes">Voltar à carteira</a>
      </hx-empty>
    } @else if (overview.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="overview.reload()">Tentar de novo</button>
      </hx-error>
    }
  `,
  styles: `
    .head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: var(--s-3);
      margin-bottom: var(--s-4);
    }

    .figure {
      font-size: 30px;
      font-weight: 200;
      letter-spacing: -0.03em;
      color: var(--fg);
      font-variant-numeric: tabular-nums;
    }

    ul {
      list-style: none;
      margin: 0;
      padding: 0;
    }

    li {
      display: flex;
      align-items: baseline;
      justify-content: space-between;
      gap: var(--s-4);
      padding: var(--s-3) 0;
      border-bottom: 1px solid var(--line);
      font-size: 13.5px;
    }

    li:last-child {
      border-bottom: 0;
    }

    .contacts li {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
    }

    .dimension {
      display: flex;
      flex-direction: column;
      gap: var(--s-1);
      max-width: 62ch;
    }

    .dimension .micro {
      line-height: 1.6;
    }

    a.tag,
    li a {
      color: var(--fg-body);
    }

    p.micro {
      margin: var(--s-3) 0;
    }
  `,
})
export class ClientDetail {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canReadCompanies = this.auth.can('companies.read');
  protected readonly dimensions = CLIENT_DIMENSIONS;
  protected readonly can = (permission: string): boolean => this.auth.can(permission);
  protected readonly dimensionParams = (dimension: ClientDimension, clientId: string): Record<string, string> =>
    clientDimensionParams(dimension, clientId);

  protected readonly overview = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<ClientOverview>(`/clients/${id}/overview`),
  });

  protected readonly companies = cursorList<Company, string>((id, cursor) =>
    this.api.get<Collection<Company>>(`/clients/${id}/companies`, { cursor, limit: 50 }),
  );

  protected readonly editing = signal(false);
  protected readonly addingCompany = signal(false);
  protected readonly pending = signal<Pending | null>(null);
  protected readonly blocked = signal<string | null>(null);
  protected readonly busy = signal(false);

  protected readonly notFound = computed(() => this.overview.error()?.status === 404);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Clientes', route: '/clientes' },
    { label: this.overview.value()?.client.legal_name ?? 'Cliente' },
  ]);

  protected readonly actions = computed(() => clientActions(this.overview.value()?.client.status ?? ''));

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const client = this.overview.value()?.client;
    if (!client) {
      return [];
    }
    return [
      { label: 'Razão social', value: client.legal_name },
      { label: 'Nome fantasia', value: client.trade_name },
      { label: 'CNPJ', value: formatTaxId(client.tax_id), mono: true, copy: true },
      { label: 'Situação', value: clientStatusLabel(client.status) },
      {
        label: 'Implantação concluída em',
        value: client.onboarded_at ? formatDateTime(client.onboarded_at) : null,
        hint: client.onboarded_at ? undefined : 'Registrada quando o cliente sai de "Em implantação" para "Ativo".',
      },
      { label: 'Cadastrado em', value: formatDateTime(client.created_at) },
      { label: 'Atualizado em', value: formatDateTime(client.updated_at) },
      { label: 'Observações', value: client.notes },
    ];
  });

  protected readonly transactionRows = computed(() => transactionTotalRows(this.overview.value()?.transactions.totals ?? []));
  protected readonly movementRows = computed(() => movementTotalRows(this.overview.value()?.movements.totals ?? []));

  protected readonly transactionColumns: readonly HxColumn<TotalRow>[] = [
    { key: 'currency', label: 'Moeda', mono: true, value: (r) => r.currency },
    { key: 'direction', label: 'Sentido', value: (r) => r.directionLabel },
    { key: 'status', label: 'Situação', value: (r) => r.statusLabel ?? '—' },
    { key: 'count', label: 'Quantidade', align: 'right', value: (r) => formatCount(r.count) },
    { key: 'amount', label: 'Valor bruto', align: 'right', value: (r) => formatMoney(r.amount, { currency: r.currency }) },
  ];

  protected readonly movementColumns: readonly HxColumn<TotalRow>[] = [
    { key: 'currency', label: 'Moeda', mono: true, value: (r) => r.currency },
    { key: 'direction', label: 'Sentido', value: (r) => r.directionLabel },
    { key: 'count', label: 'Quantidade', align: 'right', value: (r) => formatCount(r.count) },
    { key: 'amount', label: 'Valor', align: 'right', value: (r) => formatMoney(r.amount, { currency: r.currency }) },
  ];

  protected readonly companyColumns: readonly HxColumn<Company>[] = [
    { key: 'legal_name', label: 'Razão social', value: (c) => c.legal_name },
    { key: 'tax_id', label: 'CNPJ', mono: true, value: (c) => formatTaxId(c.tax_id) },
    { key: 'tax_regime', label: 'Regime tributário', value: (c) => taxRegimeLabel(c.tax_regime) },
    { key: 'status', label: 'Situação', value: (c) => companyStatusLabel(c.status) },
  ];

  protected readonly totalKey = (row: TotalRow): string => row.key;
  protected readonly companyKey = (company: Company): string => company.id;
  protected readonly statusLabel = clientStatusLabel;
  protected readonly statusState = clientStatusState;
  protected readonly companyStatus = companyStatusLabel;
  protected readonly companyState = companyStatusState;
  protected readonly accountKind = accountKindLabel;
  protected readonly ingestionStatus = ingestionStatusLabel;
  protected readonly statusMessage = statusConfirmMessage;
  protected readonly count = (value: number): string => formatCount(value);
  protected readonly dateTime = (value: string | null): string => formatDate(value);

  constructor() {
    effect(() => {
      const id = this.id();
      if (this.canReadCompanies) {
        this.companies.reload(id);
      }
    });
  }

  protected onAction(key: string): void {
    this.pending.set(key === 'delete' ? { kind: 'delete' } : { kind: 'status', status: key.replace('status:', '') });
  }

  protected openCompany(company: Company): void {
    void this.router.navigate(['/empresas', company.id]);
  }

  protected onSaved(): void {
    this.editing.set(false);
    this.overview.reload();
  }

  protected onCompanyCreated(company: Company): void {
    this.addingCompany.set(false);
    void this.router.navigate(['/empresas', company.id]);
  }

  protected archiveInstead(): void {
    this.blocked.set(null);
    this.pending.set({ kind: 'status', status: 'archived' });
  }

  protected confirm(): void {
    const action = this.pending();
    const client = this.overview.value()?.client;
    this.pending.set(null);
    if (!action || !client || this.busy()) {
      return;
    }
    this.busy.set(true);
    if (action.kind === 'delete') {
      this.api.delete<void>(`/clients/${client.id}`, { silent: true }).subscribe({
        next: () => {
          this.busy.set(false);
          this.toast.push('Cadastro excluído.', 'ok');
          void this.router.navigate(['/clientes']);
        },
        error: (error: unknown) => this.onWriteError(error),
      });
      return;
    }
    this.api.patch<Client>(`/clients/${client.id}`, { status: action.status }, { silent: true }).subscribe({
      next: (updated) => {
        this.busy.set(false);
        this.toast.push(`Situação alterada para ${clientStatusLabel(updated.status)}.`, 'ok');
        this.overview.reload();
      },
      error: (error: unknown) => this.onWriteError(error),
    });
  }

  private onWriteError(error: unknown): void {
    this.busy.set(false);
    const problem = problemOf(error);
    if (problem.status === 409) {
      this.blocked.set(explainBlocked(problem.detail));
    } else if (problem.status === 403 && !(this.auth.principal()?.unrestricted_scope ?? false)) {
      this.toast.push(RESTRICTED_SCOPE, 'hot', 9000);
    } else {
      this.toast.push(problem.detail, 'hot');
    }
  }
}
