import { ChangeDetectionStrategy, Component, DestroyRef, computed, effect, inject, input, output, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Subscription } from 'rxjs';

import { apiResource, problemOf } from '../../core/api';
import { HxBadge, HxCard, HxDropzone, HxOption, HxProgress, HxSelect, formatBytes } from '../../ui';
import { ImportsApi } from './imports.api';
import {
  ACCEPT_ATTRIBUTE,
  MAX_FILES,
  MAX_FILE_BYTES,
  RefusedFile,
  ResultView,
  checkFiles,
  describeResult,
  resultFor,
  uploadBlocker,
} from './imports.logic';
import { IngestionTarget } from './imports.models';

interface UploadItem {
  readonly file: File;
  readonly state: 'queued' | 'sending' | 'done' | 'failed';
  /** Progresso real do envio (0–100); `null` enquanto o navegador não informa o total. */
  readonly percent: number | null;
  readonly view: ResultView | null;
  readonly error: string | null;
}

interface TargetChoice {
  readonly value: IngestionTarget;
  readonly title: string;
  readonly outcome: string;
  readonly help: string;
}

@Component({
  selector: 'app-import-upload',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxCard, HxSelect, HxDropzone, HxProgress, HxBadge],
  template: `
    <hx-card>
      <div class="stack">
        <header class="cluster head">
          <div>
            <p class="eyebrow">Novo envio</p>
            <h2>Importar arquivos</h2>
          </div>
          <button type="button" class="ghost compact" (click)="closed.emit()" [disabled]="sending()">Fechar</button>
        </header>

        @if (items().length === 0) {
          <div class="targets" role="radiogroup" aria-label="Destino dos arquivos">
            @for (choice of targets; track choice.value) {
              <button
                type="button"
                role="radio"
                class="target"
                [class.on]="target() === choice.value"
                [attr.aria-checked]="target() === choice.value"
                (click)="target.set(choice.value)"
              >
                <span class="eyebrow">{{ choice.title }}</span>
                <strong>{{ choice.outcome }}</strong>
                <span class="micro">{{ choice.help }}</span>
              </button>
            }
          </div>

          <div class="form-grid">
            <hx-select
              label="Empresa"
              [options]="companyOptions()"
              [(value)]="companyId"
              [required]="true"
              [loading]="companies.loading()"
              placeholder="Escolha a empresa"
              [error]="companies.error()?.detail"
              emptyHint="Nenhuma empresa cadastrada no seu escopo. Cadastre a empresa antes de importar."
              [hint]="companyHint()"
            />
            @if (target() === 'bank_statement') {
              <hx-select
                label="Conta financeira"
                [options]="accountOptions()"
                [(value)]="accountId"
                [required]="true"
                [disabled]="companyId() === ''"
                [loading]="accounts.loading()"
                placeholder="Escolha a conta do extrato"
                [error]="accounts.error()?.detail"
                [hint]="companyId() === '' ? 'Escolha a empresa para listar as contas.' : null"
                emptyHint="Esta empresa não tem conta financeira cadastrada. Cadastre a conta em Contas antes de importar o extrato."
              />
            }
          </div>

          <hx-dropzone
            [accept]="accept"
            [multiple]="true"
            [hint]="dropHint"
            (picked)="pick($event)"
          />

          @if (files().length > 0) {
            <p class="micro" aria-live="polite">
              {{ files().length }} arquivo(s) pronto(s) para envio · {{ totalSize() }}
            </p>
          }
          @if (refused().length > 0) {
            <div class="alert warn" role="alert">
              <p>Arquivos que não serão enviados:</p>
              <ul>
                @for (item of refused(); track $index) {
                  <li><span class="mono">{{ item.name }}</span> — {{ item.reason }}</li>
                }
              </ul>
            </div>
          }

          <div class="cluster">
            <button type="button" class="primary" [disabled]="blocker() !== null" (click)="send()">
              Enviar {{ files().length > 0 ? files().length + ' arquivo(s)' : '' }}
            </button>
            @if (blocker(); as reason) {
              <span class="micro">{{ reason }}</span>
            }
          </div>
          <p class="micro">
            O arquivo original é guardado sem alteração antes de qualquer leitura. Nada entra na base
            até você conferir as linhas e confirmar a importação, e cada linha importada aponta para a
            linha do arquivo que a originou.
          </p>
        } @else {
          <ul class="results" aria-live="polite">
            @for (item of items(); track $index) {
              <li>
                <div class="cluster line">
                  <span class="mono name">{{ item.file.name }}</span>
                  <span class="micro">{{ size(item.file.size) }}</span>
                  @if (item.state === 'queued') {
                    <hx-badge label="Na fila" />
                  } @else if (item.state === 'sending') {
                    <hx-badge label="Enviando" state="cold" />
                  } @else if (item.view; as view) {
                    <hx-badge [label]="view.title" [state]="view.accent" />
                  } @else {
                    <hx-badge label="Falha no envio" state="hot" />
                  }
                </div>
                @if (item.state === 'sending') {
                  @if (item.percent !== null) {
                    <hx-progress [value]="item.percent" label="Enviando" />
                  } @else {
                    <p class="micro">Enviando…</p>
                  }
                }
                @if (item.view; as view) {
                  <p class="detail">{{ view.detail }}</p>
                  @if (view.ingestionId) {
                    <a class="btn ghost compact" [routerLink]="['/importacao', view.ingestionId]">{{ view.linkLabel }}</a>
                  }
                }
                @if (item.error) {
                  <p class="detail" role="alert">{{ item.error }}</p>
                }
              </li>
            }
          </ul>
          <div class="cluster">
            @if (!sending() && failedCount() > 0) {
              <button type="button" class="primary" (click)="retryFailed()">
                Tentar de novo os {{ failedCount() }} que falharam
              </button>
            }
            <button type="button" class="ghost" [disabled]="sending()" (click)="reset()">Enviar outros arquivos</button>
          </div>
        }
      </div>
    </hx-card>
  `,
  styles: `
    :host {
      display: block;
      margin-bottom: var(--s-5);
    }

    .head {
      justify-content: space-between;
    }

    h2 {
      font-size: 20px;
    }

    .targets {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
      gap: var(--s-3);
    }

    .target {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 6px;
      padding: var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      background: transparent;
      color: var(--fg-body);
      text-align: left;
      height: auto;
      white-space: normal;
      transition: border-color var(--d-color) var(--ease), background var(--d-color) var(--ease);
    }

    .target strong {
      color: var(--fg);
      font-size: 14px;
      font-weight: 500;
    }

    .target.on {
      border-color: var(--fg);
      background: color-mix(in srgb, var(--fg) 6%, transparent);
    }

    ul {
      margin: var(--s-2) 0 0;
      padding-left: var(--s-4);
    }

    .results {
      list-style: none;
      padding: 0;
      margin: 0;
      display: flex;
      flex-direction: column;
    }

    .results li {
      padding: var(--s-3) 0;
      border-bottom: 1px solid var(--line);
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: var(--s-2);
    }

    .results hx-progress {
      align-self: stretch;
    }

    .name {
      overflow-wrap: anywhere;
      color: var(--fg);
      font-size: 12.5px;
    }

    .detail {
      font-size: 13px;
      color: var(--fg-body);
    }
  `,
})
export class ImportUpload {
  private readonly api = inject(ImportsApi);

  /** Pré-seleção vinda de atalho de outra tela (`?company_id=…&financial_account_id=…`). */
  readonly presetCompanyId = input('');
  readonly presetAccountId = input('');
  readonly presetTarget = input('');
  readonly clientId = input('');

  readonly closed = output<void>();
  /** Emite a cada arquivo respondido pela API, para a lista se atualizar. */
  readonly uploaded = output<void>();

  protected readonly targets: readonly TargetChoice[] = [
    {
      value: 'bank_statement',
      title: 'Extrato bancário',
      outcome: 'Vira movimentações da conta',
      help: 'Arquivo do banco (OFX, CSV, planilha ou PDF) com os lançamentos de uma conta. Exige escolher a conta.',
    },
    {
      value: 'transactions',
      title: 'Relatório de vendas, cobranças ou gateway',
      outcome: 'Vira transações',
      help: 'Relatório de adquirente, gateway, ERP ou planilha de vendas e cobranças, com bruto, taxa e líquido quando houver. Não aceita OFX.',
    },
    {
      value: 'clients',
      title: 'Cadastro de clientes',
      outcome: 'Vira clientes da carteira',
      help: 'Planilha ou CSV com razão social, CNPJ e, se houver, nome fantasia, situação e contato. Exige acesso irrestrito à carteira, como a criação pela tela.',
    },
    {
      value: 'companies',
      title: 'Cadastro de empresas',
      outcome: 'Vira empresas do cliente',
      help: 'Planilha ou CSV com razão social, CNPJ e, se houver, endereço e CNAE. O regime tributário nunca é presumido: sem informação legível, a empresa nasce com o enquadramento indefinido.',
    },
    {
      value: 'financial_accounts',
      title: 'Cadastro de contas financeiras',
      outcome: 'Vira contas das empresas',
      help: 'Planilha ou CSV com nome da conta, instituição e, se houver, agência e número. O número da conta é cifrado antes de entrar no staging; só o mascarado é exibido.',
    },
  ];

  protected readonly accept = ACCEPT_ATTRIBUTE;
  protected readonly dropHint = `OFX, CSV, XLSX, XLS ou PDF · até ${MAX_FILES} arquivos · máximo de ${MAX_FILE_BYTES / (1024 * 1024)} MB por arquivo`;

  protected readonly target = signal<IngestionTarget | ''>('');
  protected readonly companyId = signal('');
  protected readonly accountId = signal('');
  protected readonly files = signal<readonly File[]>([]);
  protected readonly refused = signal<readonly RefusedFile[]>([]);
  protected readonly items = signal<readonly UploadItem[]>([]);
  protected readonly sending = signal(false);

  private pending: Subscription | null = null;

  protected readonly companies = apiResource({
    params: () => ({ client_id: this.clientId() }),
    load: (params) => this.api.companies(params.client_id ? { client_id: params.client_id } : {}),
  });

  protected readonly accounts = apiResource({
    params: () => (this.companyId() === '' ? undefined : this.companyId()),
    load: (companyId) => this.api.accounts({ company_id: companyId }),
  });

  private readonly presetAccount = apiResource({
    params: () => (this.presetAccountId() === '' ? undefined : this.presetAccountId()),
    load: (id) => this.api.account(id),
  });

  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.data ?? []).map((company) => ({
      value: company.id,
      label: company.trade_name?.trim() || company.legal_name,
    })),
  );
  protected readonly companiesTruncated = computed(() => this.companies.value()?.page?.has_more ?? false);

  protected readonly companyHint = computed(() => {
    if (this.target() === 'clients') {
      return 'A empresa diz em que carteira a importação fica registrada; os clientes do arquivo entram como cadastros novos.';
    }
    if (this.companiesTruncated()) {
      return 'Mostrando as 200 primeiras empresas.';
    }
    return null;
  });

  protected readonly accountOptions = computed<readonly HxOption[]>(() =>
    (this.accounts.value()?.data ?? []).map((account) => ({
      value: account.id,
      label: [account.display_name, account.institution_name, account.account_number_masked, account.currency]
        .filter((part) => !!part)
        .join(' · '),
    })),
  );

  protected readonly totalSize = computed(() => formatBytes(this.files().reduce((sum, file) => sum + file.size, 0)));

  protected readonly blocker = computed(() =>
    uploadBlocker({
      target: this.target(),
      companyId: this.companyId(),
      accountId: this.accountId(),
      fileCount: this.files().length,
      fileNames: this.files().map((file) => file.name),
    }),
  );

  protected readonly failedCount = computed(() => this.items().filter((item) => item.state === 'failed').length);

  constructor() {
    inject(DestroyRef).onDestroy(() => this.pending?.unsubscribe());

    effect(() => {
      const preset = this.presetCompanyId();
      if (preset !== '') {
        untracked(() => this.companyId.set(preset));
      }
    });
    effect(() => {
      const preset = this.presetTarget();
      if (preset !== '' && this.targets.some((choice) => choice.value === preset)) {
        untracked(() => this.target.set(preset as IngestionTarget));
      }
    });
    // Atalho a partir de uma conta: destino extrato, com a empresa e a conta já escolhidas.
    effect(() => {
      const account = this.presetAccount.value();
      if (account) {
        untracked(() => {
          this.target.set('bank_statement');
          this.companyId.set(account.company_id);
          this.accountId.set(account.id);
        });
      }
    });
    // Trocar de empresa invalida a conta escolhida, que pertence a outra empresa.
    effect(() => {
      const options = this.accounts.value()?.data;
      const chosen = untracked(() => this.accountId());
      if (options && chosen !== '' && !options.some((account) => account.id === chosen)) {
        untracked(() => this.accountId.set(''));
      }
    });
  }

  protected size(bytes: number): string {
    return formatBytes(bytes);
  }

  protected pick(picked: readonly File[]): void {
    const check = checkFiles(picked);
    this.files.set(check.accepted);
    this.refused.set(check.refused);
  }

  protected send(): void {
    if (this.blocker() !== null || this.sending()) {
      return;
    }
    this.items.set(this.files().map((file) => ({ file, state: 'queued', percent: null, view: null, error: null })));
    this.sending.set(true);
    this.sendFrom(0);
  }

  protected retryFailed(): void {
    if (this.sending()) {
      return;
    }
    this.items.update((list) =>
      list.map((item) => (item.state === 'failed' ? { ...item, state: 'queued', error: null, percent: null } : item)),
    );
    this.sending.set(true);
    this.sendFrom(0);
  }

  protected reset(): void {
    this.items.set([]);
    this.files.set([]);
    this.refused.set([]);
  }

  private patch(index: number, change: Partial<UploadItem>): void {
    this.items.update((list) => list.map((item, i) => (i === index ? { ...item, ...change } : item)));
  }

  /**
   * Um arquivo por requisição, em sequência: o progresso e o resultado são de cada arquivo, e a
   * falha de um envio não derruba os demais. Reenviar é seguro: a API reconhece o mesmo arquivo.
   */
  private sendFrom(start: number): void {
    const list = this.items();
    const index = list.findIndex((item, i) => i >= start && item.state === 'queued');
    if (index < 0) {
      this.sending.set(false);
      return;
    }
    const target = this.target();
    if (target === '') {
      this.sending.set(false);
      return;
    }
    const file = list[index].file;
    this.patch(index, { state: 'sending', percent: null });
    this.pending = this.api
      .upload({ target, companyId: this.companyId(), accountId: target === 'bank_statement' ? this.accountId() : null, files: [file] })
      .subscribe({
        next: (event) => {
          if (event.kind === 'progress') {
            this.patch(index, { percent: event.percent });
            return;
          }
          const result = resultFor(file.name, event.body);
          if (result) {
            this.patch(index, { state: 'done', percent: 100, view: describeResult(result) });
          } else {
            this.patch(index, {
              state: 'failed',
              error: 'A API respondeu sem o resultado deste arquivo. Confira o histórico antes de reenviar.',
            });
          }
          this.uploaded.emit();
        },
        error: (error: unknown) => {
          this.patch(index, { state: 'failed', error: problemOf(error).detail });
          this.sendFrom(index + 1);
        },
        complete: () => this.sendFrom(index + 1),
      });
  }
}
