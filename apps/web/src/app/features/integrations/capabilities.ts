import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

import { splitCapabilities } from './integrations.logic';
import { Capability } from './integrations.models';

/** Capacidades declaradas pelo provedor: o que é lido e o que não é, sempre com a razão. */
@Component({
  selector: 'app-integration-capabilities',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (split().supported.length + split().unavailable.length === 0) {
      <p class="micro">O provedor não declarou capacidades.</p>
    } @else {
      <div class="groups">
        <section aria-label="Capacidades suportadas">
          <p class="eyebrow">Suportadas</p>
          @if (split().supported.length === 0) {
            <p class="micro">Nenhuma capacidade é suportada.</p>
          } @else {
            <ul>
              @for (capability of split().supported; track capability.key) {
                <li class="supported"><span class="dot ok" aria-hidden="true"></span>{{ capability.label }}</li>
              }
            </ul>
          }
        </section>
        <section aria-label="Capacidades indisponíveis">
          <p class="eyebrow">Indisponíveis</p>
          @if (split().unavailable.length === 0) {
            <p class="micro">Nenhuma capacidade indisponível.</p>
          } @else {
            <ul>
              @for (capability of split().unavailable; track capability.key) {
                <li class="unavailable">
                  <s>{{ capability.label }}</s>
                  <span class="reason">{{ capability.reason || 'O provedor não informou a razão.' }}</span>
                </li>
              }
            </ul>
          }
        </section>
      </div>
    }
  `,
  styles: `
    .groups {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
      gap: var(--s-5);
    }

    ul {
      list-style: none;
      margin: var(--s-3) 0 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    li {
      font-size: 13px;
      color: var(--fg);
    }

    .supported {
      display: flex;
      align-items: center;
      gap: var(--s-2);
    }

    s {
      color: var(--fg-label);
    }

    .reason {
      display: block;
      margin-top: 2px;
      font-size: 12px;
      color: var(--fg-body);
      max-width: 70ch;
    }
  `,
})
export class IntegrationCapabilities {
  readonly capabilities = input<readonly Capability[] | null | undefined>([]);

  protected readonly split = computed(() => splitCapabilities(this.capabilities()));
}
