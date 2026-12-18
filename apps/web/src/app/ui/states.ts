import { ChangeDetectionStrategy, Component, input } from '@angular/core';

@Component({
  selector: 'hx-empty',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <p class="eyebrow">{{ label() }}</p>
    <p class="why">{{ message() }}</p>
    <ng-content />
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      align-items: center;
      gap: var(--s-3);
      border: 1px dashed var(--line);
      border-radius: var(--r-input);
      padding: var(--s-7) var(--s-5);
      text-align: center;
    }

    .why {
      color: var(--fg-label);
      font-size: 13px;
      max-width: 42ch;
    }
  `,
})
export class HxEmpty {
  readonly label = input('Sem registros');
  readonly message = input('Nenhum dado real foi registrado ainda. Nada é exibido antes de existir.');
}

@Component({
  selector: 'hx-error',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <span class="dot hot"></span>
    <div>
      <p class="title">{{ title() }}</p>
      <p class="detail">{{ detail() }}</p>
    </div>
    <ng-content />
  `,
  styles: `
    :host {
      display: flex;
      align-items: flex-start;
      gap: var(--s-3);
      border: 1px solid var(--line);
      border-left: 3px solid var(--hot);
      border-radius: var(--r-grid);
      padding: var(--s-4);
    }

    .dot {
      margin-top: 6px;
    }

    .title {
      color: var(--fg);
      font-size: 13.5px;
      font-weight: 500;
    }

    .detail {
      color: var(--fg-body);
      font-size: 12.5px;
      margin-top: 2px;
    }
  `,
})
export class HxError {
  readonly title = input('Não foi possível carregar');
  readonly detail = input('Tente novamente. Se persistir, consulte os logs.');
}

@Component({
  selector: 'hx-skeleton',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @for (row of rows(); track $index) {
      <div class="skeleton" [style.height.px]="height()" [style.width.%]="widthFor($index)"></div>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }
  `,
})
export class HxSkeleton {
  readonly count = input(3);
  readonly height = input(14);

  rows(): number[] {
    return Array.from({ length: this.count() }, (_, i) => i);
  }

  widthFor(index: number): number {
    const steps = [100, 82, 64, 91, 73];
    return steps[index % steps.length];
  }
}

@Component({
  selector: 'hx-progress',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="bar" role="progressbar" [attr.aria-valuenow]="clamped()" aria-valuemin="0" aria-valuemax="100">
      <i [style.transform]="'scaleX(' + clamped() / 100 + ')'"></i>
    </div>
    @if (label()) {
      <p class="micro">{{ label() }} · {{ clamped() }}%</p>
    }
  `,
  styles: `
    :host {
      display: block;
    }

    p {
      margin-top: var(--s-2);
    }
  `,
})
export class HxProgress {
  readonly value = input(0);
  readonly label = input<string | null>(null);

  clamped(): number {
    return Math.max(0, Math.min(100, Math.round(this.value())));
  }
}
