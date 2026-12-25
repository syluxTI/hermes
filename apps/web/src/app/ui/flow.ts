import { ChangeDetectionStrategy, Component, input, output, signal } from '@angular/core';

import type { AccentState } from './values';

@Component({
  selector: 'hx-stepper',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <ol>
      @for (step of steps(); track step; let i = $index, last = $last) {
        <li [class.done]="i < current()" [class.now]="i === current()" [attr.aria-current]="i === current() ? 'step' : null">
          <span class="num mono">
            <span class="digit">{{ i + 1 }}</span>
            <svg class="tick" viewBox="0 0 24 24" aria-hidden="true">
              <path d="m5 12.5 4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </span>
          <span class="label">{{ step }}</span>
          @if (!last) {
            <span class="rail" aria-hidden="true"><i></i></span>
          }
        </li>
      }
    </ol>
  `,
  styles: `
    ol {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      gap: var(--s-3);
      flex-wrap: wrap;
      align-items: center;
    }

    li {
      display: flex;
      align-items: center;
      gap: var(--s-2);
      color: var(--fg-label);
      font-size: 12.5px;
      transition: color var(--d-color) var(--ease);
    }

    .num {
      position: relative;
      display: grid;
      place-items: center;
      width: 22px;
      height: 22px;
      border-radius: 50%;
      border: 1px solid var(--line);
      font-size: 11px;
      flex: none;
      transition:
        border-color var(--d-color) var(--ease),
        background var(--d-color) var(--ease),
        color var(--d-color) var(--ease),
        transform var(--d-transform) var(--pe);
    }

    .num .digit,
    .num .tick {
      grid-area: 1 / 1;
      transition:
        opacity var(--d-color) var(--ease),
        transform var(--d-transform) var(--pe);
    }

    .num .tick {
      width: 13px;
      height: 13px;
      opacity: 0;
      transform: scale(0.5);
    }

    .rail {
      width: clamp(16px, 4vw, 34px);
      height: 1px;
      background: var(--line);
      overflow: hidden;
      flex: none;
      margin: 0 var(--s-1);
    }

    .rail i {
      display: block;
      height: 100%;
      width: 100%;
      background: var(--fg);
      transform: scaleX(0);
      transform-origin: left center;
      transition: transform var(--d-pill) var(--ease);
    }

    li.now {
      color: var(--fg);
    }

    li.now .num {
      border-color: var(--fg);
      transform: scale(1.08);
    }

    li.done {
      color: var(--fg-body);
    }

    li.done .num {
      background: var(--fg);
      border-color: var(--fg);
      color: var(--bg);
    }

    li.done .num .digit {
      opacity: 0;
      transform: scale(0.5);
    }

    li.done .num .tick {
      opacity: 1;
      transform: scale(1);
    }

    li.done .rail i {
      transform: scaleX(1);
    }

    @media (prefers-reduced-motion: reduce) {
      .num,
      .num .digit,
      .num .tick,
      .rail i {
        transition: none;
      }

      li.now .num {
        transform: none;
      }
    }
  `,
})
export class HxStepper {
  readonly steps = input.required<readonly string[]>();
  readonly current = input(0);
}

@Component({
  selector: 'hx-dropzone',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label [class.over]="over()" [class.disabled]="disabled()">
      <input
        type="file"
        [multiple]="multiple()"
        [accept]="accept()"
        [disabled]="disabled()"
        (change)="onPick($event)"
      />
      <p class="eyebrow">{{ label() }}</p>
      <p class="hint">{{ hint() }}</p>
    </label>
    @if (chosen().length > 0) {
      <ul class="mono">
        @for (file of chosen(); track file.name) {
          <li>{{ file.name }} · {{ sizeOf(file) }}</li>
        }
      </ul>
    }
  `,
  host: {
    '(dragover)': 'onDragOver($event)',
    '(dragleave)': 'over.set(false)',
    '(drop)': 'onDrop($event)',
  },
  styles: `
    :host {
      display: block;
    }

    label {
      display: flex;
      flex-direction: column;
      align-items: center;
      gap: var(--s-2);
      padding: var(--s-7) var(--s-5);
      border: 1px dashed var(--line);
      border-radius: var(--r-input);
      cursor: pointer;
      text-align: center;
      transition: border-color var(--d-color) var(--ease), background var(--d-color) var(--ease);
    }

    label.over {
      border-color: var(--fg);
      background: color-mix(in srgb, var(--fg) 5%, transparent);
    }

    label.disabled {
      opacity: 0.4;
      cursor: not-allowed;
    }

    input {
      position: absolute;
      width: 1px;
      height: 1px;
      opacity: 0;
      pointer-events: none;
    }

    .hint {
      color: var(--fg-label);
      font-size: 12px;
    }

    ul {
      list-style: none;
      margin: var(--s-3) 0 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 4px;
      color: var(--fg-body);
      font-size: 11.5px;
    }
  `,
})
export class HxDropzone {
  readonly label = input('Arraste arquivos ou clique para escolher');
  readonly hint = input('OFX, CSV, XLSX, XLS ou PDF');
  readonly accept = input('.ofx,.csv,.xlsx,.xls,.pdf');
  readonly multiple = input(true);
  readonly disabled = input(false);
  readonly picked = output<readonly File[]>();

  protected readonly over = signal(false);
  protected readonly chosen = signal<readonly File[]>([]);

  protected onDragOver(event: DragEvent): void {
    if (this.disabled()) {
      return;
    }
    event.preventDefault();
    this.over.set(true);
  }

  protected onDrop(event: DragEvent): void {
    if (this.disabled()) {
      return;
    }
    event.preventDefault();
    this.over.set(false);
    this.accept_(Array.from(event.dataTransfer?.files ?? []));
  }

  protected onPick(event: Event): void {
    this.accept_(Array.from((event.target as HTMLInputElement).files ?? []));
  }

  protected sizeOf(file: File): string {
    const kb = file.size / 1024;
    return kb < 1024 ? `${kb.toFixed(0)} KB` : `${(kb / 1024).toFixed(1)} MB`;
  }

  private accept_(files: readonly File[]): void {
    if (files.length === 0) {
      return;
    }
    this.chosen.set(files);
    this.picked.emit(files);
  }
}

export interface LogLine {
  readonly at: string;
  readonly level: AccentState;
  readonly text: string;
}

@Component({
  selector: 'hx-logview',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (lines().length === 0) {
      <p class="micro">sem eventos registrados</p>
    } @else {
      @for (line of lines(); track $index) {
        <div class="line">
          <span class="at">{{ line.at }}</span>
          <span class="dot" [class]="line.level"></span>
          <span class="text">{{ line.text }}</span>
        </div>
      }
    }
  `,
  styles: `
    :host {
      display: block;
      padding: var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-size: 11.5px;
      max-height: 280px;
      overflow: auto;
    }

    .line {
      display: grid;
      grid-template-columns: auto auto 1fr;
      align-items: center;
      gap: var(--s-3);
      padding: 3px 0;
    }

    .at {
      color: var(--fg-label);
      font-variant-numeric: tabular-nums;
    }

    .text {
      color: var(--fg-body);
    }
  `,
})
export class HxLogView {
  readonly lines = input<readonly LogLine[]>([]);
}
