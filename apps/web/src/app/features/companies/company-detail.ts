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
  HxModal,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSkeleton,
  ToastService,
  formatDateTime,
  formatTaxId,
} from '../../ui';
import { AccountForm } from '../accounts/account-form';
import { Account, accountKindLabel, accountStatusLabel, accountStatusState } from '../accounts/account.models';
import { Client } from '../clients/client.models';
import { explainBlocked } from '../clients/shared';
import { CompanyForm } from './company-form';
import {
  Company,
  REGIME_CHANGE_LOGGED,
  REGIME_NEVER_PRESUMED,
  UNDEFINED_REGIME,
  companyStatusLabel,
  companyStatusState,
  formatCnae,
  formatPostalCode,
  taxRegimeLabel,
} from './company.models';

@Component({
  selector: 'app-company-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxSection, HxKeyValue, HxBadge, HxDataTable, HxCell, HxLoadMore,
    HxEmpty, HxError, HxSkeleton, HxConfirm, HxModal, HxPermission, CompanyForm, AccountForm,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (company.value(); as c) {
      <hx-page-header eyebrow="Empresa" [title]="c.legal_name" [lead]="c.trade_name">
        <hx-badge [label]="statusLabel(c.status)" [state]="statusState(c.status)" />
        <ng-container *hxPermission="'companies.write'">
          <button type="button" class="ghost compact" (click)="editing.set(true)">Editar</button>
          <button type="button" class="ghost compact" [disabled]="busy()" (click)="deleting.set(true)">Excluir</button>
        </ng-container>
      </hx-page-header>

      <hx-section label="Dados cadastrais">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3" />
          @if (canReadClients) {
            <p class="link">
              <a class="btn ghost compact" [routerLink]="['/clientes', c.client_id]">Abrir cliente</a>
            </p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Regime tributário">
        <hx-card>
          <div class="cluster">
            <hx-badge [label]="regimeLabel(c.tax_regime)" [state]="c.tax_regime === undefinedRegime ? 'warn' : 'neutral'" />
          </div>
          <p class="note">{{ c.tax_regime === undefinedRegime ? neverPresumed : regimeLogged }}</p>
          <p class="note micro">Para alterar o regime, use "Editar": o motivo é obrigatório.</p>
        </hx-card>
      </hx-section>

      <hx-section label="Endereço">
        <hx-card>
          @if (hasAddress()) {
            <hx-key-value [items]="address()" [columns]="3" />
          } @else {
            <hx-empty label="Endereço não informado" message="Nenhum dado de endereço foi cadastrado para esta empresa." />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Contas financeiras">
        <hx-card>
          <div class="head">
            <a class="btn ghost compact" routerLink="/contas" [queryParams]="{ client_id: c.client_id, company_id: c.id }">
              Ver na lista de contas
            </a>
            <button *hxPermission="'accounts.write'" type="button" class="ghost compact" (click)="addingAccount.set(true)">
              Nova conta
            </button>
          </div>
          @if (canReadAccounts) {
            <hx-data-table
              [columns]="accountColumns" [rows]="accounts.items()" [rowKey]="accountKey" [serverSide]="true"
              [loading]="accounts.loading()" [error]="accounts.error()?.detail ?? null"
              [clickable]="true" (rowClick)="openAccount($event)"
              emptyLabel="Nenhuma conta"
              emptyMessage="Esta empresa ainda não tem conta financeira. A importação de extratos exige uma conta."
            >
              <ng-template hxCell="status" [hxCellOf]="accounts.items()" let-row>
                <hx-badge [label]="accountStatus(row.status)" [state]="accountState(row.status)" />
              </ng-template>
            </hx-data-table>
            <hx-load-more
              [count]="accounts.items().length" [hasMore]="accounts.hasMore()" [loading]="accounts.loadingMore()"
              [error]="accounts.moreError()?.detail ?? null" noun="conta(s)" (more)="accounts.loadMore()"
            />
          } @else {
            <p class="micro">Seu papel não tem permissão para listar contas financeiras (accounts.read).</p>
          }
        </hx-card>
      </hx-section>

      @if (editing()) {
        <app-company-form [company]="c" (closed)="editing.set(false)" (saved)="onSaved($event)" />
      }
      @if (addingAccount()) {
        <app-account-form [companyId]="c.id" [companyName]="c.legal_name"
                          (closed)="addingAccount.set(false)" (saved)="onAccountCreated($event)" />
      }
      @if (deleting()) {
        <hx-confirm
          title="Excluir empresa"
          [message]="'Excluir ' + c.legal_name + '? A exclusão só é aceita para empresa sem conta e sem dado financeiro; havendo histórico, o servidor recusa e o caminho é mudar a situação.'"
          confirmLabel="Excluir" [irreversible]="true" (confirmed)="remove(c)" (cancelled)="deleting.set(false)"
        />
      }
      @if (blocked(); as reason) {
        <hx-modal title="Exclusão recusada" (closed)="blocked.set(null)">
          <div class="stack">
            <p class="alert warn" role="alert">{{ reason }}</p>
            <p>O histórico financeiro não pode ficar sem empresa titular. Em "Editar", mude a situação para "Inativa" ou "Arquivada".</p>
            <div class="cluster">
              <button type="button" class="ghost" (click)="blocked.set(null)">Fechar</button>
              <button *hxPermission="'companies.write'" type="button" class="primary" (click)="blocked.set(null); editing.set(true)">
                Editar situação
              </button>
            </div>
          </div>
        </hx-modal>
      }
    } @else if (company.loading()) {
      <hx-skeleton [count]="8" />
    } @else if (notFound()) {
      <hx-empty label="Empresa não encontrada" message="O cadastro não existe ou pertence a um cliente fora da sua carteira.">
        <a class="btn ghost compact" routerLink="/empresas">Voltar às empresas</a>
      </hx-empty>
    } @else if (company.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="company.reload()">Tentar de novo</button>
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

    .note {
      margin: var(--s-3) 0 0;
      font-size: 13px;
      color: var(--fg-body);
      max-width: 72ch;
    }

    .link {
      margin: var(--s-4) 0 0;
    }
  `,
})
export class CompanyDetail {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly canReadAccounts = this.auth.can('accounts.read');
  protected readonly undefinedRegime = UNDEFINED_REGIME;
  protected readonly neverPresumed = REGIME_NEVER_PRESUMED;
  protected readonly regimeLogged = REGIME_CHANGE_LOGGED;

  protected readonly company = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Company>(`/companies/${id}`),
  });

  // Só para exibir o nome do cliente; a falha (ex.: sem clients.read) não derruba a tela.
  protected readonly client = apiResource({
    params: () => (this.canReadClients ? this.company.value()?.client_id : undefined),
    load: (clientId) => this.api.get<Client>(`/clients/${clientId}`, undefined, { silent: true }),
  });

  protected readonly accounts = cursorList<Account, string>((companyId, cursor) =>
    this.api.get<Collection<Account>>('/financial-accounts', { company_id: companyId, cursor, limit: 50 }),
  );

  protected readonly editing = signal(false);
  protected readonly addingAccount = signal(false);
  protected readonly deleting = signal(false);
  protected readonly blocked = signal<string | null>(null);
  protected readonly busy = signal(false);

  protected readonly notFound = computed(() => this.company.error()?.status === 404);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Empresas', route: '/empresas' },
    { label: this.company.value()?.legal_name ?? 'Empresa' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const c = this.company.value();
    if (!c) {
      return [];
    }
    return [
      { label: 'Razão social', value: c.legal_name },
      { label: 'Nome fantasia', value: c.trade_name },
      { label: 'CNPJ', value: formatTaxId(c.tax_id), mono: true, copy: true },
      { label: 'Cliente', value: this.client.value()?.legal_name ?? null, hint: this.canReadClients ? undefined : 'Seu papel não lê o cadastro de clientes.' },
      { label: 'CNAE principal', value: formatCnae(c.main_activity_cnae), mono: true },
      { label: 'Situação', value: companyStatusLabel(c.status) },
      { label: 'Cadastrada em', value: formatDateTime(c.created_at) },
      { label: 'Atualizada em', value: formatDateTime(c.updated_at) },
    ];
  });

  protected readonly hasAddress = computed(() =>
    Object.values(this.company.value()?.address ?? {}).some((part) => part !== null && part !== ''),
  );

  protected readonly address = computed<readonly HxKeyValueItem[]>(() => {
    const a = this.company.value()?.address;
    if (!a) {
      return [];
    }
    return [
      { label: 'Logradouro', value: a.street },
      { label: 'Número', value: a.number },
      { label: 'Complemento', value: a.complement },
      { label: 'Bairro', value: a.district },
      { label: 'Cidade', value: a.city },
      { label: 'UF', value: a.state },
      { label: 'CEP', value: formatPostalCode(a.postal_code), mono: true },
    ];
  });

  protected readonly accountColumns: readonly HxColumn<Account>[] = [
    { key: 'display_name', label: 'Nome', value: (a) => a.display_name },
    { key: 'institution_name', label: 'Instituição', value: (a) => a.institution_name },
    { key: 'kind', label: 'Tipo', value: (a) => accountKindLabel(a.kind) },
    { key: 'number', label: 'Número', mono: true, value: (a) => a.account_number_masked ?? '—' },
    { key: 'currency', label: 'Moeda', mono: true, value: (a) => a.currency },
    { key: 'status', label: 'Situação', value: (a) => accountStatusLabel(a.status) },
  ];

  protected readonly accountKey = (account: Account): string => account.id;
  protected readonly statusLabel = companyStatusLabel;
  protected readonly statusState = companyStatusState;
  protected readonly regimeLabel = taxRegimeLabel;
  protected readonly accountStatus = accountStatusLabel;
  protected readonly accountState = accountStatusState;

  constructor() {
    effect(() => {
      const id = this.id();
      if (this.canReadAccounts) {
        this.accounts.reload(id);
      }
    });
  }

  protected openAccount(account: Account): void {
    void this.router.navigate(['/contas', account.id]);
  }

  protected onSaved(company: Company): void {
    this.editing.set(false);
    this.company.set(company);
  }

  protected onAccountCreated(account: Account): void {
    this.addingAccount.set(false);
    void this.router.navigate(['/contas', account.id]);
  }

  protected remove(company: Company): void {
    this.deleting.set(false);
    if (this.busy()) {
      return;
    }
    this.busy.set(true);
    this.api.delete<void>(`/companies/${company.id}`).subscribe({
      next: () => {
        this.busy.set(false);
        this.toast.push('Empresa excluída.', 'ok');
        void this.router.navigate(['/empresas']);
      },
      error: (error: unknown) => {
        this.busy.set(false);
        const problem = problemOf(error);
        if (problem.status === 409) {
          this.blocked.set(explainBlocked(problem.detail));
        } else if (problem.status !== 403) {
          // 403 já gera o aviso global do interceptor.
          this.toast.push(problem.detail, 'hot');
        }
      },
    });
  }
}
