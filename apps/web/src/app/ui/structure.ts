import { ChangeDetectionStrategy, Component, input } from '@angular/core';

@Component({
  selector: 'hx-card',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: '<ng-content />',
  host: { '[class.flush]': 'flush()' },
  styles: `
    :host {
      display: block;
      padding: 26px;
      background: var(--glass);
      border: 1px solid var(--line);
      border-radius: var(--r-card);
      box-shadow: inset 0 1px 0 var(--glass-edge), var(--shadow);
      backdrop-filter: var(--glass-blur);
      -webkit-backdrop-filter: var(--glass-blur);
    }

    :host(.flush) {
      padding: 0;
      overflow: hidden;
    }
  `,
})
export class HxCard {
  readonly flush = input(false);
}

@Component({
  selector: 'hx-section',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (label()) {
      <p class="eyebrow">{{ label() }}</p>
    }
    <ng-content />
  `,
  styles: `
    :host {
      display: block;
      margin-bottom: var(--s-7);
    }

    .eyebrow {
      margin: 0 0 var(--s-4);
      max-width: none;
    }
  `,
})
export class HxSection {
  readonly label = input<string | null>(null);
}

@Component({
  selector: 'hx-page-header',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="text">
      @if (eyebrow()) {
        <p class="eyebrow">{{ eyebrow() }}</p>
      }
      <h1>{{ title() }}</h1>
      @if (lead()) {
        <p class="lead">{{ lead() }}</p>
      }
    </div>
    <div class="actions">
      <ng-content />
    </div>
  `,
  styles: `
    :host {
      display: flex;
      align-items: flex-end;
      justify-content: space-between;
      gap: var(--s-5);
      flex-wrap: wrap;
      margin-bottom: var(--s-7);
    }

    h1 {
      font-size: clamp(30px, 4.4vw, 54px);
      font-weight: 200;
      letter-spacing: -0.045em;
    }

    .eyebrow {
      margin-bottom: var(--s-3);
    }

    .lead {
      margin-top: var(--s-4);
    }

    .actions {
      display: flex;
      gap: var(--s-2);
      align-items: center;
    }
  `,
})
export class HxPageHeader {
  readonly title = input.required<string>();
  readonly eyebrow = input<string | null>(null);
  readonly lead = input<string | null>(null);
}
