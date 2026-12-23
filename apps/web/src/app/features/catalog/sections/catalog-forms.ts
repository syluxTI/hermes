import { ChangeDetectionStrategy, Component, computed, signal } from '@angular/core';

import { formatDate, formatMoney, sumDecimals } from '../../../core/format';
import { HxCell, HxColumn, HxDataTable, HxRowActions, HxSort } from '../../../ui/data-table';
import { HxBadge } from '../../../ui/display';
import {
  HxCheckbox,
  HxDateRange,
  HxField,
  HxMoneyInput,
  HxOption,
  HxSearch,
  HxSegmented,
  HxSelect,
  HxTaxIdInput,
  HxToggle,
} from '../../../ui/forms';
import { HxLoadMore, HxMenu, HxMenuItem } from '../../../ui/navigation';
import { HxCard, HxSection } from '../../../ui/structure';
import { AccentState, HxMoney } from '../../../ui/values';

interface SampleRow {
  id: string;
  occurred_on: string;
  description: string;
  amount: string | null;
  status: 'settled' | 'pending';
}

@Component({
  selector: 'app-catalog-forms',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxSection,
    HxCard,
    HxField,
    HxSelect,
    HxDateRange,
    HxMoneyInput,
    HxTaxIdInput,
    HxSearch,
    HxSegmented,
    HxCheckbox,
    HxToggle,
    HxDataTable,
    HxCell,
    HxRowActions,
    HxMenu,
    HxMoney,
    HxBadge,
    HxLoadMore,
  ],
  template: `
    <hx-section label="Formulário · componentes Hx (padrão Signals)">
      <hx-card>
        <div class="form-grid">
          <hx-field label="Razão social" [(value)]="name" [required]="true" hint="Como consta no cartão CNPJ." />
          <hx-field label="Campo com erro de API" [(value)]="broken" error="Texto longo demais." />
          <hx-field label="Desabilitado" value="somente leitura" [disabled]="true" />
          <hx-field label="Data de abertura" type="date" [(value)]="opened" />
          <hx-select label="Regime tributário" [options]="regimes" [(value)]="regime" placeholder="Não informado" />
          <hx-select label="Carregando opções" [options]="[]" [loading]="true" />
          <hx-select label="Sem opções" [options]="[]" emptyHint="Nenhuma empresa cadastrada para este cliente." />
          <hx-tax-id-input [(value)]="taxId" hint="Aceita CPF, CNPJ numérico e CNPJ alfanumérico." />
          <hx-money-input label="Valor bruto" [(value)]="amount" hint="Digite em pt-BR: 1.234,56" />
          <hx-money-input label="Saldo (aceita negativo)" [(value)]="balance" [allowNegative]="true" currency="USD" />
        </div>
        <div class="block">
          <hx-field label="Justificativa" [multiline]="true" [(value)]="note" [maxlength]="500" />
        </div>
        <p class="micro out">
          Valores produzidos · documento <span class="mono">{{ taxId() || '∅' }}</span> · bruto
          <span class="mono">{{ amount() ?? 'null' }}</span> · saldo <span class="mono">{{ balance() ?? 'null' }}</span>
        </p>
      </hx-card>
    </hx-section>

    <hx-section label="Filtros · busca, período, segmentos e alternadores">
      <hx-card>
        <div class="cluster">
          <hx-search [(value)]="term" placeholder="Buscar por descrição" />
          <hx-segmented [options]="directions" [(value)]="direction" label="Sentido" />
          <hx-segmented [options]="directions" value="inflow" [disabled]="true" label="Sentido (desabilitado)" />
        </div>
        <div class="block narrow">
          <hx-date-range [(from)]="from" [(to)]="to" #range />
        </div>
        <div class="cluster block">
          <hx-checkbox [(checked)]="onlyFees" label="Somente com taxa" />
          <hx-checkbox [checked]="false" [indeterminate]="true" label="Indeterminado" />
          <hx-checkbox [checked]="true" [disabled]="true" label="Desabilitado" />
          <hx-toggle [(checked)]="includeWarnings" label="Incluir avisos" />
          <hx-toggle [checked]="false" [disabled]="true" label="Desabilitado" />
        </div>
        <p class="micro out">
          Termo com debounce <span class="mono">"{{ term() }}"</span> · sentido <span class="mono">{{ direction() }}</span> ·
          período <span class="mono">{{ from() || '∅' }} → {{ to() || '∅' }}</span>
          {{ range.invalid() ? '· intervalo inválido' : '' }}
        </p>
      </hx-card>
    </hx-section>

    <hx-section label="Tabela · modo servidor, células ricas, ações, linha clicável e cabeçalho fixo">
      <hx-card>
        <p class="sample tag grid">amostra de catálogo</p>
        <hx-data-table
          [columns]="columns"
          [rows]="rows"
          [rowKey]="rowKey"
          [serverSide]="true"
          [sort]="sort()"
          [clickable]="true"
          [stickyHeader]="true"
          [maxHeight]="230"
          (sortChange)="sort.set($event)"
          (rowClick)="opened_.set($event.description)"
        >
          <ng-template hxCell="amount" [hxCellOf]="rows" let-row>
            <hx-money [value]="row.amount" />
          </ng-template>
          <ng-template hxCell="status" [hxCellOf]="rows" let-row>
            <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
          </ng-template>
          <ng-template hxRowActions [hxRowActionsOf]="rows" let-row>
            <hx-menu [items]="actions" label="Ações da linha" (picked)="opened_.set($event + ' · ' + row.description)" />
          </ng-template>
        </hx-data-table>
        <hx-load-more [count]="rows.length" [hasMore]="false" />
        <p class="micro out">
          Ordenação pedida ao servidor <span class="mono">{{ sortText() }}</span> · última interação
          <span class="mono">{{ opened_() ?? 'nenhuma' }}</span> · soma exata dos conhecidos na amostra
          <span class="mono">{{ total }}</span>
        </p>
      </hx-card>
    </hx-section>
  `,
  styles: `
    .block {
      margin-top: var(--s-4);
    }

    .narrow {
      max-width: 420px;
    }

    .out {
      margin-top: var(--s-4);
      max-width: none;
    }

    .sample {
      margin-bottom: var(--s-3);
      display: inline-flex;
    }

    hx-load-more {
      margin-top: var(--s-3);
    }
  `,
})
export class CatalogForms {
  protected readonly name = signal('');
  protected readonly broken = signal('valor recusado pela API');
  protected readonly opened = signal('');
  protected readonly regime = signal('');
  protected readonly taxId = signal('');
  protected readonly amount = signal<string | null>(null);
  protected readonly balance = signal<string | null>('-1250.5');
  protected readonly note = signal('');
  protected readonly term = signal('');
  protected readonly direction = signal('all');
  protected readonly from = signal('');
  protected readonly to = signal('');
  protected readonly onlyFees = signal(false);
  protected readonly includeWarnings = signal(true);
  protected readonly sort = signal<HxSort | null>({ key: 'occurred_on', dir: 'desc' });
  protected readonly opened_ = signal<string | null>(null);

  protected readonly regimes: readonly HxOption[] = [
    { value: 'simples', label: 'Simples Nacional' },
    { value: 'presumido', label: 'Lucro presumido' },
    { value: 'real', label: 'Lucro real' },
  ];

  protected readonly directions: readonly HxOption[] = [
    { value: 'all', label: 'Todos' },
    { value: 'inflow', label: 'Entradas' },
    { value: 'outflow', label: 'Saídas' },
  ];

  protected readonly actions: readonly HxMenuItem[] = [
    { key: 'origem', label: 'Ver origem' },
    { key: 'editar', label: 'Editar' },
    { key: 'descartar', label: 'Descartar', danger: true },
  ];

  protected readonly rows: readonly SampleRow[] = [
    { id: '1', occurred_on: '2026-11-03', description: 'Liquidação de cartão', amount: '18420.500000', status: 'settled' },
    { id: '2', occurred_on: '2026-11-04', description: 'PIX recebido', amount: '912.335000', status: 'settled' },
    { id: '3', occurred_on: '2026-11-04', description: 'Boleto em compensação', amount: null, status: 'pending' },
    { id: '4', occurred_on: '2026-11-05', description: 'Tarifa de manutenção', amount: '38.900000', status: 'settled' },
    { id: '5', occurred_on: '2026-11-06', description: 'Antecipação de recebíveis', amount: '9731.056000', status: 'pending' },
    { id: '6', occurred_on: '2026-11-07', description: 'Estorno', amount: '412.000000', status: 'settled' },
  ];

  protected readonly columns: readonly HxColumn<SampleRow>[] = [
    { key: 'occurred_on', label: 'Data', sortable: true, width: '120px', mono: true, value: (r) => formatDate(r.occurred_on) },
    { key: 'description', label: 'Descrição', value: (r) => r.description },
    { key: 'amount', label: 'Valor', align: 'right', sortable: true, value: (r) => formatMoney(r.amount) },
    { key: 'status', label: 'Situação', value: (r) => this.statusLabel(r.status) },
  ];

  protected readonly total = formatMoney(sumDecimals(this.rows.filter((r) => r.amount !== null).map((r) => r.amount)));

  protected readonly sortText = computed(() => {
    const sort = this.sort();
    return sort ? `${sort.dir === 'desc' ? '-' : ''}${sort.key}` : 'padrão';
  });

  protected readonly rowKey = (row: SampleRow): string => row.id;

  protected statusLabel(status: SampleRow['status']): string {
    return status === 'settled' ? 'liquidado' : 'pendente';
  }

  protected statusState(status: SampleRow['status']): AccentState {
    return status === 'settled' ? 'ok' : 'neutral';
  }
}
