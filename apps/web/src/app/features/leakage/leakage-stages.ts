import { ChangeDetectionStrategy, Component, input } from '@angular/core';

import { HxBadge, HxMoney, formatCount } from '../../ui';
import { NOT_QUANTIFIED, StageCard } from './leakage.logic';

/**
 * Sete cartões, um por estágio. Cada cartão lista seus valores por moeda e por natureza (apurado,
 * estimado ou recuperado), exatamente como a API devolveu.
 *
 * Este componente **não soma nada**: não há total do cartão, total geral, soma entre estágios, entre
 * moedas nem entre apurado e estimado (BR-062). Valor estimado é sempre rotulado e nunca aparece no
 * cartão "Recuperado" (BR-063).
 */
@Component({
  selector: 'app-leakage-stages',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxBadge, HxMoney],
  template: `
    <div class="grid" role="list">
      @for (card of cards(); track card.stage) {
        <article class="stage" role="listitem" [attr.data-stage]="card.stage" [attr.aria-label]="card.label">
          <header>
            <hx-badge [label]="card.label" [state]="card.state" />
            <span class="micro" data-cell="count">{{ count(card.count) }} achado(s)</span>
          </header>
          @for (value of card.values; track value.key) {
            <div class="value" [attr.data-currency]="value.currency" [attr.data-nature]="value.nature">
              <span class="eyebrow">{{ value.natureLabel }} · {{ value.currency }}</span>
              @if (value.amount === null) {
                <span class="absent" data-cell="amount" [attr.title]="value.absentReason">{{ value.nature === 'recovered' ? 'valor recuperado não informado' : notQuantified }}</span>
              } @else {
                <hx-money data-cell="amount" [value]="value.amount" [currency]="value.currency" [absentReason]="value.absentReason" />
              }
              <span class="micro">
                {{ count(value.count) }} achado(s)
                @if (value.unknownCount > 0) {
                  · {{ count(value.unknownCount) }} {{ notQuantified }}(s)
                }
              </span>
            </div>
          } @empty {
            <p class="micro">Nenhum achado neste estágio.</p>
          }
        </article>
      }
    </div>
  `,
  styleUrl: './leakage.css',
})
export class LeakageStages {
  readonly cards = input.required<readonly StageCard[]>();

  protected readonly count = formatCount;
  protected readonly notQuantified = NOT_QUANTIFIED;
}
