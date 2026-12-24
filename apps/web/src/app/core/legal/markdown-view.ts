import { NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

import { MarkdownBlock, parseMarkdown } from './markdown';

@Component({
  selector: 'hx-markdown',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [NgTemplateOutlet],
  template: `
    <ng-template #spans let-list>
      @for (span of list; track $index) {
        @if (span.href) {
          <a [href]="span.href" rel="noopener noreferrer" target="_blank">{{ span.text }}</a>
        } @else if (span.code) {
          <code class="mono">{{ span.text }}</code>
        } @else if (span.strong) {
          <strong>{{ span.text }}</strong>
        } @else if (span.emphasis) {
          <em>{{ span.text }}</em>
        } @else {
          {{ span.text }}
        }
      }
    </ng-template>

    @for (block of blocks(); track $index) {
      @switch (block.kind) {
        @case ('heading') {
          @if (block.level === 1) {
            <h2><ng-container *ngTemplateOutlet="spans; context: { $implicit: block.spans }"></ng-container></h2>
          } @else if (block.level === 2) {
            <h3><ng-container *ngTemplateOutlet="spans; context: { $implicit: block.spans }"></ng-container></h3>
          } @else {
            <h4><ng-container *ngTemplateOutlet="spans; context: { $implicit: block.spans }"></ng-container></h4>
          }
        }
        @case ('list') {
          @if (block.ordered) {
            <ol>
              @for (item of block.items; track $index) {
                <li><ng-container *ngTemplateOutlet="spans; context: { $implicit: item }"></ng-container></li>
              }
            </ol>
          } @else {
            <ul>
              @for (item of block.items; track $index) {
                <li><ng-container *ngTemplateOutlet="spans; context: { $implicit: item }"></ng-container></li>
              }
            </ul>
          }
        }
        @case ('table') {
          <div class="scroll">
            <table>
              <thead>
                <tr>
                  @for (cell of block.head; track $index) {
                    <th scope="col"><ng-container *ngTemplateOutlet="spans; context: { $implicit: cell }"></ng-container></th>
                  }
                </tr>
              </thead>
              <tbody>
                @for (row of block.rows; track $index) {
                  <tr>
                    @for (cell of row; track $index) {
                      <td><ng-container *ngTemplateOutlet="spans; context: { $implicit: cell }"></ng-container></td>
                    }
                  </tr>
                }
              </tbody>
            </table>
          </div>
        }
        @default {
          <p><ng-container *ngTemplateOutlet="spans; context: { $implicit: block.spans }"></ng-container></p>
        }
      }
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--s-4);
      color: var(--fg-body);
      font-size: 14px;
      line-height: 1.7;
    }

    h2 {
      font-size: clamp(22px, 3vw, 30px);
      color: var(--fg);
      margin-top: var(--s-3);
    }

    h3 {
      font-size: 19px;
      color: var(--fg);
      margin-top: var(--s-4);
    }

    h4 {
      font-size: 15px;
      color: var(--fg);
      margin-top: var(--s-3);
    }

    p {
      max-width: 72ch;
    }

    ul,
    ol {
      margin: 0;
      padding-left: var(--s-5);
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      max-width: 72ch;
    }

    code {
      font-size: 12px;
      padding: 1px 5px;
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
      color: var(--fg);
    }

    strong {
      color: var(--fg);
    }

    a {
      text-decoration: underline;
      text-underline-offset: 3px;
    }

    .scroll {
      overflow-x: auto;
    }

    table {
      border-collapse: collapse;
      width: 100%;
      font-size: 13px;
    }

    th,
    td {
      text-align: left;
      vertical-align: top;
      padding: var(--s-3);
      border-bottom: 1px solid var(--line);
    }

    th {
      color: var(--fg);
      font-weight: 500;
      white-space: nowrap;
    }
  `,
})
export class HxMarkdown {
  readonly source = input<string | null>(null);

  protected readonly blocks = computed<readonly MarkdownBlock[]>(() => parseMarkdown(this.source()));
}
