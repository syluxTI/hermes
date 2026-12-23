import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { Params, RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { IngestionTarget } from './imports.models';

@Component({
  selector: 'app-import-button',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    @if (allowed()) {
      @if (blocked()) {
        <button type="button" class="ghost compact" disabled [attr.title]="blockedReason()">
          {{ label() }}
        </button>
        <span class="sr-only" role="status">{{ blockedReason() }}</span>
      } @else {
        <a class="btn ghost compact" [routerLink]="['/importacao']" [queryParams]="params()" [attr.title]="help()">
          {{ label() }}
        </a>
      }
    }
  `,
  styles: `
    :host {
      display: inline-flex;
      align-items: center;
      gap: var(--s-2);
    }

    button[disabled] {
      cursor: not-allowed;
      opacity: 0.55;
    }
  `,
})
export class ImportButton {
  private readonly auth = inject(AuthService);

  readonly target = input.required<IngestionTarget>();
  readonly companyId = input('');
  readonly returnTo = input('');
  readonly label = input('Importar');
  readonly blockedReason = input('');

  protected readonly blocked = computed(() => this.blockedReason().trim() !== '');

  protected readonly allowed = computed(
    () => this.auth.can('ingestion.import') && this.auth.can(WRITE_PERMISSIONS[this.target()]),
  );

  protected readonly help = computed(
    () => `Enviar um arquivo para criar ${SUBJECTS[this.target()]} a partir de uma planilha, CSV ou PDF`,
  );

  protected readonly params = computed<Params>(() => {
    const params: Params = { abrir: '1', target: this.target() };
    if (this.companyId() !== '') {
      params['company_id'] = this.companyId();
    }
    if (this.returnTo() !== '') {
      params['voltar'] = this.returnTo();
    }
    return params;
  });
}

const WRITE_PERMISSIONS: Readonly<Record<IngestionTarget, string>> = {
  clients: 'clients.write',
  companies: 'companies.write',
  financial_accounts: 'accounts.write',
  bank_statement: 'transactions.write',
  transactions: 'transactions.write',
};

const SUBJECTS: Readonly<Record<IngestionTarget, string>> = {
  clients: 'clientes',
  companies: 'empresas',
  financial_accounts: 'contas financeiras',
  bank_statement: 'movimentações',
  transactions: 'transações',
};
