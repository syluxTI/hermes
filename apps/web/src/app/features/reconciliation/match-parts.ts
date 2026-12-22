import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { HxBadge, HxCopy, HxEmpty, HxStatus } from '../../ui';
import { DIFF_STATUS_LABELS, DiffRow, KIND_LABELS, criterionRows } from './reconciliation.logic';
import { RecordRef } from './reconciliation.model';

/** Contribuição de cada critério para a confiança: peso, resultado, contribuição, valores comparados e nota. */
@Component({
  selector: 'app-criteria-table',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxBadge, HxEmpty],
  template: `
    @if (rows().length === 0) {
      <hx-empty label="Sem pontuação por critério" [message]="emptyMessage()" />
    } @else {
      <div class="scroll">
        <table>
          <caption class="sr-only">Contribuição de cada critério para a confiança</caption>
          <thead>
            <tr>
              <th scope="col">Critério</th><th scope="col" class="num">Peso</th><th scope="col">Resultado</th>
              <th scope="col" class="num">Contribuição</th><th scope="col">Na transação</th><th scope="col">Na movimentação</th>
              <th scope="col">Nota</th>
            </tr>
          </thead>
          <tbody>
            @for (row of rows(); track row.key) {
              <tr [attr.data-criterion]="row.key" [attr.data-outcome]="row.outcome">
                <td>{{ row.label }}</td>
                <td class="num mono">{{ row.weight }}</td>
                <td><hx-badge [label]="row.outcomeLabel" [state]="row.state" /></td>
                <td class="num mono">{{ row.contribution }}</td>
                <td class="mono wrap">{{ row.transactionValue }}</td>
                <td class="mono wrap">{{ row.movementValue }}</td>
                <td class="wrap micro">{{ row.note || '—' }}</td>
              </tr>
            }
          </tbody>
        </table>
      </div>
    }
  `,
  styleUrl: './reconciliation.css',
})
export class CriteriaTable {
  /** `criteria` como a API devolve (JSON gravado pelo motor). */
  readonly criteria = input<unknown>(null);
  readonly emptyMessage = input('O motor não avaliou critérios para este resultado: ele não associa uma transação a uma movimentação.');

  protected readonly rows = computed(() => criterionRows(this.criteria()));
}

/** Visão lado a lado: uma linha por campo, com a comparação escrita (não só colorida). */
@Component({
  selector: 'app-side-by-side',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxStatus],
  template: `
    <div class="scroll">
      <table>
        <caption class="sr-only">Comparação campo a campo entre transação e movimentação</caption>
        <thead>
          <tr>
            <th scope="col">Campo</th><th scope="col">Transação (o que deveria acontecer)</th>
            <th scope="col">Movimentação (o que aconteceu no banco)</th><th scope="col">Comparação</th>
          </tr>
        </thead>
        <tbody>
          @for (row of rows(); track row.key) {
            <tr [class.different]="row.status === 'different'" [attr.data-field]="row.key" [attr.data-diff]="row.status">
              <th scope="row">{{ row.label }}</th>
              <td class="wrap">
                @for (value of row.transactions; track $index) {
                  <span class="block">{{ value }}</span>
                } @empty {
                  <span class="micro">Sem transação associada</span>
                }
              </td>
              <td class="wrap">
                @for (value of row.movements; track $index) {
                  <span class="block">{{ value }}</span>
                } @empty {
                  <span class="micro">Sem movimentação associada</span>
                }
              </td>
              <td>
                <hx-status [label]="labels[row.status]" [state]="row.status === 'different' ? 'warn' : row.status === 'equal' ? 'ok' : 'neutral'" />
                @if (row.note) {
                  <span class="micro block wrap">{{ row.note }}</span>
                }
              </td>
            </tr>
          }
        </tbody>
      </table>
    </div>
  `,
  styleUrl: './reconciliation.css',
})
export class SideBySide {
  readonly rows = input.required<readonly DiffRow[]>();
  protected readonly labels = DIFF_STATUS_LABELS;
}

/**
 * Caminho de um registro até a prova de origem. A transação abre `/transacoes/:id`, que mostra o
 * registro bruto e o hash; a importação de origem abre `/importacao/:id`. Movimentação não tem tela
 * de detalhe: fica o identificador do registro bruto para conferência.
 */
@Component({
  selector: 'app-record-links',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxCopy],
  template: `
    <span class="cluster">
      <span class="tag">{{ kindLabel() }}</span>
      @if (record().kind === 'transaction') {
        <a [routerLink]="['/transacoes', record().id]">Abrir transação e prova de origem</a>
      }
      @if (record().ingestion_id; as ingestion) {
        @if (canOpenIngestion) {
          <a [routerLink]="['/importacao', ingestion]">Importação de origem</a>
        }
      }
      <hx-copy [value]="record().raw_record_id" [truncate]="13" label="Copiar identificador do registro bruto" />
    </span>
  `,
})
export class RecordLinks {
  readonly record = input.required<RecordRef>();
  protected readonly canOpenIngestion = inject(AuthService).can('ingestion.read');
  protected readonly kindLabel = computed(() => KIND_LABELS[this.record().kind] ?? this.record().kind);
}
