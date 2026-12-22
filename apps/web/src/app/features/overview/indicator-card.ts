import { ChangeDetectionStrategy, Component, input } from '@angular/core';
import { RouterLink } from '@angular/router';

import { HxKpi } from '../../ui';
import { IndicatorView } from './dashboard.logic';

/**
 * Cartão de um indicador: um valor por moeda (nunca somados), de quantos registros é feito, a
 * sinalização de soma parcial e a definição. Cada valor é um link para os registros que o compõem.
 */
@Component({
  selector: 'app-indicator-card',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxKpi],
  template: `
    @let view = indicator();
    @switch (view.kind) {
      @case ('unavailable') {
        <hx-kpi [label]="view.label" [value]="null" [absentReason]="view.reason ?? ''" />
        <span class="tag">indisponível</span>
      }
      @case ('empty') {
        <hx-kpi [label]="view.label" [value]="null" [absentReason]="view.reason ?? ''" />
      }
      @default {
        @for (value of view.values; track value.currency) {
          @if (value.link; as link) {
            <a class="value" [routerLink]="link.route" [queryParams]="link.queryParams" data-cursor-label="ver registros"
               [attr.aria-label]="view.label + ' em ' + value.currency + ': ' + (value.text ?? 'valor desconhecido') + '. ' + value.note + '. Ver os registros que compõem o número.'">
              <hx-kpi [label]="view.label" [value]="value.text" [caption]="value.note" [absentReason]="value.note" />
              <span class="micro go">ver registros →</span>
            </a>
            @if (link.caveat; as caveat) {
              <span class="micro caveat" data-test="drill-caveat">Ao abrir os registros: {{ caveat }}</span>
            }
          } @else {
            <hx-kpi [label]="view.label" [value]="value.text" [caption]="value.note" [absentReason]="value.note" />
          }
          @if (value.kind === 'partial') {
            <span class="tag">soma parcial</span>
          }
        }
        @if (view.components.length > 0) {
          <ul class="parts" [attr.aria-label]="'Parcelas de ' + view.label">
            @for (part of view.components; track part.key) {
              @for (value of part.values; track value.currency) {
                <li>
                  <span class="name">{{ part.label }}</span>
                  <span class="mono">{{ value.text ?? value.currency + ' —' }}</span>
                  <span class="micro">{{ value.note }}</span>
                  @if (value.link; as link) {
                    <a class="micro" [routerLink]="link.route" [queryParams]="link.queryParams">ver registros →</a>
                    @if (link.caveat; as caveat) {
                      <span class="micro caveat">{{ caveat }}</span>
                    }
                  }
                </li>
              }
            }
          </ul>
        }
      }
    }
    <details>
      <summary class="micro">Definição</summary>
      <p class="micro">{{ view.definition }}</p>
    </details>
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      min-width: 0;
    }

    .value {
      position: relative;
      display: block;
      color: inherit;
      text-decoration: none;
      border-radius: var(--r-input);
    }

    .value:focus-visible {
      outline: 1px solid var(--fg);
      outline-offset: 2px;
    }

    .go {
      position: absolute;
      right: var(--s-4);
      bottom: var(--s-3);
      opacity: 0;
      transition: opacity var(--d-color) var(--ease);
    }

    .value:hover .go,
    .value:focus-visible .go {
      opacity: 1;
    }

    .tag {
      align-self: flex-start;
    }

    .caveat {
      padding: 0 var(--s-2);
    }

    .parts {
      list-style: none;
      margin: 0;
      padding: 0 var(--s-2);
    }

    .parts li {
      display: flex;
      flex-wrap: wrap;
      align-items: baseline;
      gap: 4px var(--s-3);
      padding: 6px 0;
      border-bottom: 1px solid var(--line);
      font-size: 12.5px;
    }

    .name {
      flex: 1 1 100%;
      color: var(--fg-body);
    }

    details {
      padding: 0 var(--s-2);
    }

    summary {
      cursor: pointer;
    }

    details p {
      margin-top: var(--s-2);
    }
  `,
})
export class IndicatorCard {
  readonly indicator = input.required<IndicatorView>();
}
