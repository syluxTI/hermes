import { ChangeDetectionStrategy, Component, input, output } from '@angular/core';
import { RouterLink } from '@angular/router';

import { HxBadge, HxEmpty, formatDateTime } from '../../ui';
import {
  Clause,
  ClauseLineage,
  changeKindLabel,
  clauseStateAccent,
  clauseStateLabel,
  clauseTypeLabel,
  clauseValueLabel,
  criteriaLabel,
  methodLabel,
  periodLabel,
  validationLabel,
  validationState,
} from './contract.models';

export interface ClauseReview {
  readonly clause: Clause;
  readonly decision: 'validate' | 'reject';
}

/** Ações que o servidor aceita para uma versão, pelo estado dela. */
export function clauseActions(clause: Clause): { supersede: boolean; correct: boolean; validate: boolean; reject: boolean } {
  const replaced = clause.replaced_at !== null;
  const rejected = clause.validation_status === 'rejected';
  return {
    supersede: !replaced && !rejected && (clause.state === 'current' || clause.state === 'future'),
    correct: !replaced,
    validate: !replaced && clause.validation_status === 'pending',
    reject: !replaced && !rejected,
  };
}

/**
 * Linha do tempo das cláusulas: um grupo por linhagem, as versões da mais nova para a mais antiga,
 * a versão em vigor destacada. Só exibe e emite intenções; quem grava é a tela do contrato.
 */
@Component({
  selector: 'app-clause-timeline',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxBadge, HxEmpty],
  template: `
    @for (group of lineages(); track group.lineageId) {
      <section class="lineage" [attr.aria-label]="group.head.label">
        <header>
          <div>
            <p class="eyebrow">{{ typeLabel(group.head.clause_type) }}</p>
            <h4>{{ group.head.label }}</h4>
            <p class="micro">{{ criteria(group.head) }}</p>
          </div>
          @if (group.staleDependents > 0) {
            <hx-badge [label]="group.staleDependents + ' dependente(s) desatualizado(s)'" state="warn" />
          }
        </header>

        <ol>
          @for (v of group.versions; track v.id) {
            <li [class.current]="v.state === 'current'" [class.dim]="v.state === 'replaced' || v.state === 'rejected'">
              <div class="row">
                <span class="mono">v{{ v.version }}</span>
                <strong class="value">{{ value(v) }}</strong>
                <span>{{ period(v.valid_from, v.valid_to) }}</span>
                <hx-badge [label]="stateLabel(v.state)" [state]="stateAccent(v.state)" />
                <hx-badge [label]="validationLabel(v.validation_status)" [state]="validationState(v.validation_status)" />
              </div>
              <p class="micro">
                {{ changeLabel(v.change_kind) }}{{ v.amendment_number !== null ? ' · Aditivo nº ' + v.amendment_number : '' }}
                · {{ method(v.extraction_method) }}
                @if (v.validated_by) {
                  · {{ v.validation_status === 'rejected' ? 'rejeitada' : 'validada' }} por {{ v.validated_by.full_name }} em {{ dateTime(v.validated_at) }}
                }
              </p>
              @if (v.change_reason) {
                <p class="micro">Motivo da versão: {{ v.change_reason }}</p>
              }
              @if (v.validation_note) {
                <p class="micro">Nota da validação: {{ v.validation_note }}</p>
              }
              @if (v.terms && v.unit !== 'text') {
                <p class="micro">Condições: {{ v.terms }}</p>
              }
              @if (v.text_excerpt) {
                <blockquote>{{ v.text_excerpt }}</blockquote>
              }
              @if (v.document_id) {
                <p class="micro">
                  Fonte:
                  <a [routerLink]="['/documentos', v.document_id]" [queryParams]="v.page_number !== null ? { page: v.page_number } : {}">
                    {{ v.document_title ?? 'documento' }}{{ v.page_number !== null ? ', página ' + v.page_number : '' }}
                  </a>
                </p>
              } @else {
                <p class="micro">Sem documento de origem vinculado.</p>
              }

              <div class="cluster">
                @if (v.previous_version_id) {
                  <button type="button" class="ghost compact" (click)="compare.emit(v)">Comparar com a anterior</button>
                }
                @if (canWrite() && !locked()) {
                  @if (actions(v).supersede) {
                    <button type="button" class="ghost compact" (click)="supersede.emit(v)">Suceder</button>
                  }
                  @if (actions(v).correct) {
                    <button type="button" class="ghost compact" (click)="correct.emit(v)">Corrigir</button>
                  }
                }
                @if (canValidate()) {
                  @if (actions(v).validate) {
                    <button type="button" class="primary compact" (click)="review.emit({ clause: v, decision: 'validate' })">Validar</button>
                  }
                  @if (actions(v).reject) {
                    <button type="button" class="ghost compact" (click)="review.emit({ clause: v, decision: 'reject' })">Rejeitar</button>
                  }
                }
              </div>
            </li>
          }
        </ol>
      </section>
    } @empty {
      <hx-empty label="Nenhuma cláusula" message="Nenhuma cláusula foi registrada neste contrato. Sem cláusula validada, nenhuma taxa contratada é presumida." />
    }
  `,
  styles: `
    .lineage + .lineage {
      margin-top: var(--s-6);
      padding-top: var(--s-6);
      border-top: 1px solid var(--line);
    }

    header {
      display: flex;
      justify-content: space-between;
      align-items: flex-start;
      gap: var(--s-3);
      margin-bottom: var(--s-4);
    }

    h4,
    p {
      margin: 0;
    }

    ol {
      list-style: none;
      margin: 0;
      padding: 0;
      border-left: 1px solid var(--line);
    }

    li {
      position: relative;
      display: grid;
      gap: var(--s-2);
      padding: 0 0 var(--s-5) var(--s-5);
    }

    li::before {
      content: '';
      position: absolute;
      left: -5px;
      top: 6px;
      width: 9px;
      height: 9px;
      border-radius: 50%;
      background: var(--bg);
      border: 1px solid var(--fg-label);
    }

    li.current::before {
      background: var(--ok);
      border-color: var(--ok);
    }

    li.dim .value {
      text-decoration: line-through;
      color: var(--fg-body);
    }

    .row {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: var(--s-3);
    }

    .value {
      font-size: 16px;
    }

    li.current .value {
      font-size: 20px;
    }

    blockquote {
      margin: 0;
      padding-left: var(--s-3);
      border-left: 2px solid var(--line);
      color: var(--fg-body);
      white-space: pre-wrap;
      max-width: 90ch;
    }
  `,
})
export class ClauseTimeline {
  readonly lineages = input.required<readonly ClauseLineage[]>();
  readonly canWrite = input(false);
  readonly canValidate = input(false);
  /** Contrato encerrado: não recebe nova versão. */
  readonly locked = input(false);

  readonly supersede = output<Clause>();
  readonly correct = output<Clause>();
  readonly compare = output<Clause>();
  readonly review = output<ClauseReview>();

  protected readonly typeLabel = clauseTypeLabel;
  protected readonly criteria = criteriaLabel;
  protected readonly value = clauseValueLabel;
  protected readonly period = periodLabel;
  protected readonly stateLabel = clauseStateLabel;
  protected readonly stateAccent = clauseStateAccent;
  protected readonly validationLabel = validationLabel;
  protected readonly validationState = validationState;
  protected readonly changeLabel = changeKindLabel;
  protected readonly method = methodLabel;
  protected readonly dateTime = formatDateTime;
  protected readonly actions = clauseActions;
}
