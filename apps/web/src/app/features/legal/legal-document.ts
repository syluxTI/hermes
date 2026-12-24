import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, apiResource } from '../../core/api';
import { LegalDocument, LegalSlug } from '../../core/legal/legal.models';
import { HxMarkdown } from '../../core/legal/markdown-view';
import { formatDate, formatDateTime } from '../../core/format';
import { HxCopy } from '../../ui/display';
import { HxEmpty, HxError, HxSkeleton } from '../../ui/states';
import { HxCard } from '../../ui/structure';

interface LegalLink {
  readonly label: string;
  readonly route: string;
  readonly slug: LegalSlug;
}

const LINKS: readonly LegalLink[] = [
  { label: 'Termos de Uso', route: '/termos', slug: 'termos' },
  { label: 'Política de Privacidade', route: '/privacidade', slug: 'privacidade' },
  { label: 'Política de Cookies', route: '/cookies', slug: 'cookies' },
];

@Component({
  selector: 'app-legal-document',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxCard, HxCopy, HxEmpty, HxError, HxSkeleton, HxMarkdown],
  template: `
    <main class="page" id="documento-legal">
      <nav class="siblings" aria-label="Documentos legais">
        @for (link of links; track link.slug) {
          @if (link.slug === slug()) {
            <span class="on" aria-current="page">{{ link.label }}</span>
          } @else {
            <a [routerLink]="link.route">{{ link.label }}</a>
          }
        }
      </nav>

      @if (document.loading() && !document.value()) {
        <hx-skeleton [count]="8" />
      } @else if (document.error(); as problem) {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="document.reload()">Tentar de novo</button>
        </hx-error>
      } @else if (current(); as doc) {
        <header class="head">
          <p class="eyebrow">{{ doc.kind_label }}</p>
          <h1>{{ doc.title }}</h1>
          <p class="lead">{{ doc.summary }}</p>

          <dl class="meta mono">
            <div>
              <dt>Versão</dt>
              <dd>{{ doc.version }}</dd>
            </div>
            <div>
              <dt>Vigente desde</dt>
              <dd>{{ effectiveFrom(doc) }}</dd>
            </div>
            <div>
              <dt>Publicado em</dt>
              <dd>{{ publishedAt(doc) }}</dd>
            </div>
            <div class="hash">
              <dt>Hash do conteúdo (SHA-256)</dt>
              <dd><hx-copy [value]="doc.content_sha256" label="Copiar o hash do conteúdo" [mono]="true" /></dd>
            </div>
          </dl>

          @if (doc.requires_acceptance) {
            <p class="micro">Este documento exige aceite expresso de quem usa o sistema.</p>
          } @else {
            <p class="micro">Este documento é informativo e não exige aceite expresso.</p>
          }
        </header>

        <hx-card>
          @if (body(doc); as text) {
            <hx-markdown [source]="text" />
          } @else {
            <hx-empty
              label="Texto não devolvido"
              message="A API respondeu sem o corpo deste documento. Nada é exibido no lugar do texto."
            />
          }
        </hx-card>
      } @else {
        <hx-empty
          label="Nenhuma versão vigente"
          message="Não há versão publicada deste documento. Nada é exibido antes de existir."
        />
      }

      <footer class="mono">© 2026 Sylux Technologies · Hermes</footer>
    </main>
  `,
  styles: `
    .page {
      display: flex;
      flex-direction: column;
      gap: var(--s-5);
      padding: clamp(28px, 6vw, 64px) var(--gutter) var(--s-7);
      max-width: 1000px;
      margin: 0 auto;
    }

    .siblings {
      display: flex;
      gap: var(--s-4);
      flex-wrap: wrap;
      font-size: 12.5px;
      padding-bottom: var(--s-3);
      border-bottom: 1px solid var(--line);
    }

    .siblings a {
      color: var(--fg-body);
      text-decoration: underline;
      text-underline-offset: 3px;
    }

    .siblings .on {
      color: var(--fg);
    }

    .head {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    .meta {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
      gap: var(--s-3) var(--s-5);
      margin: var(--s-3) 0 0;
      padding-top: var(--s-4);
      border-top: 1px solid var(--line);
    }

    dt {
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: 9.5px;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
    }

    dd {
      margin: 2px 0 0;
      color: var(--fg);
      overflow-wrap: anywhere;
    }

    .hash {
      grid-column: 1 / -1;
    }

    footer {
      color: var(--fg-label);
      letter-spacing: 0.1em;
      padding-top: var(--s-5);
      text-align: center;
    }
  `,
})
export class LegalDocumentPage {
  private readonly api = inject(ApiService);

  readonly slug = input.required<LegalSlug>();

  protected readonly links = LINKS;

  protected readonly document = apiResource({
    params: () => this.slug(),
    load: (slug) => this.api.get<LegalDocument>(`/legal/documents/${slug}`, undefined, { silent: true }),
  });

  protected readonly current = computed<LegalDocument | undefined>(() => this.document.value());

  protected body(doc: LegalDocument): string | null {
    const text = doc.body ?? '';
    return text.trim() === '' ? null : text;
  }

  protected effectiveFrom(doc: LegalDocument): string {
    return formatDate(doc.effective_from);
  }

  protected publishedAt(doc: LegalDocument): string {
    return formatDateTime(doc.published_at);
  }
}
