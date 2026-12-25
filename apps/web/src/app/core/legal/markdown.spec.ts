import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';

import { MarkdownBlock, isSafeUrl, parseInline, parseMarkdown } from './markdown';
import { HxMarkdown } from './markdown-view';

const textOf = (spans: readonly { text: string }[]): string => spans.map((span) => span.text).join('');

const paragraphs = (blocks: readonly MarkdownBlock[]): string[] =>
  blocks.filter((block) => block.kind === 'paragraph').map((block) => textOf(block.spans));

describe('parseMarkdown · blocos', () => {
  it('reconhece os três níveis de título e rebaixa o que passa de três', () => {
    const blocks = parseMarkdown('# Um\n\n## Dois\n\n### Três\n\n#### Quatro');
    expect(blocks.map((block) => (block.kind === 'heading' ? block.level : null))).toEqual([1, 2, 3, 3]);
    expect(blocks.map((block) => (block.kind === 'heading' ? textOf(block.spans) : ''))).toEqual([
      'Um',
      'Dois',
      'Três',
      'Quatro',
    ]);
  });

  it('junta as linhas de um mesmo parágrafo e separa no espaço em branco', () => {
    const blocks = parseMarkdown('Primeira linha\nsegunda linha\n\nOutro parágrafo');
    expect(paragraphs(blocks)).toEqual(['Primeira linha segunda linha', 'Outro parágrafo']);
  });

  it('monta lista com hífen, inclusive com continuação indentada', () => {
    const blocks = parseMarkdown('- um\n- dois\n  continua\n- três');
    expect(blocks).toHaveLength(1);
    const list = blocks[0];
    expect(list.kind).toBe('list');
    if (list.kind !== 'list') {
      throw new Error('bloco não é lista');
    }
    expect(list.ordered).toBe(false);
    expect(list.items.map(textOf)).toEqual(['um', 'dois continua', 'três']);
  });

  it('monta lista numerada sem confundir com parágrafo', () => {
    const blocks = parseMarkdown('1. primeiro\n2. segundo');
    const list = blocks[0];
    if (list.kind !== 'list') {
      throw new Error('bloco não é lista');
    }
    expect(list.ordered).toBe(true);
    expect(list.items.map(textOf)).toEqual(['primeiro', 'segundo']);
  });

  it('monta tabela a partir do cabeçalho e da linha separadora', () => {
    const source = '| Item | Duração |\n|---|---|\n| `hermes_theme` | 12 meses |\n| hermes_consent | 12 meses |';
    const blocks = parseMarkdown(source);
    expect(blocks).toHaveLength(1);
    const table = blocks[0];
    if (table.kind !== 'table') {
      throw new Error('bloco não é tabela');
    }
    expect(table.head.map(textOf)).toEqual(['Item', 'Duração']);
    expect(table.rows.map((row) => row.map(textOf))).toEqual([
      ['hermes_theme', '12 meses'],
      ['hermes_consent', '12 meses'],
    ]);
  });

  it('não vira tabela sem a linha separadora: o pipe fica como texto', () => {
    const blocks = parseMarkdown('| isto | não é tabela |');
    expect(paragraphs(blocks)).toEqual(['| isto | não é tabela |']);
  });

  it('descarta linha divisória e linhas vazias', () => {
    expect(parseMarkdown('\n\n---\n\n')).toEqual([]);
  });

  it('devolve lista vazia para texto ausente', () => {
    expect(parseMarkdown(null)).toEqual([]);
    expect(parseMarkdown(undefined)).toEqual([]);
    expect(parseMarkdown('')).toEqual([]);
  });
});

describe('parseMarkdown · marcação em linha', () => {
  it('marca negrito, itálico e código', () => {
    const spans = parseInline('um **forte**, um *ênfase* e um `codigo`');
    expect(spans.filter((span) => span.strong).map((span) => span.text)).toEqual(['forte']);
    expect(spans.filter((span) => span.emphasis).map((span) => span.text)).toEqual(['ênfase']);
    expect(spans.filter((span) => span.code).map((span) => span.text)).toEqual(['codigo']);
    expect(textOf(spans)).toBe('um forte, um ênfase e um codigo');
  });

  it('não interpreta asterisco solto nem marcação desbalanceada', () => {
    expect(textOf(parseInline('2 * 3 = 6'))).toBe('2 * 3 = 6');
    expect(textOf(parseInline('**sem fechar'))).toBe('**sem fechar');
    expect(parseInline('**sem fechar').some((span) => span.strong)).toBe(false);
  });

  it('aceita link http, relativo e mailto', () => {
    const spans = parseInline('veja a [política](/cookies)');
    expect(spans.filter((span) => span.href !== null).map((span) => [span.text, span.href])).toEqual([
      ['política', '/cookies'],
    ]);
    expect(isSafeUrl('https://sylux.com')).toBe(true);
    expect(isSafeUrl('mailto:dpo@sylux.com')).toBe(true);
    expect(isSafeUrl('/termos')).toBe(true);
    expect(isSafeUrl('#secao-2')).toBe(true);
  });

  it('recusa esquema perigoso e mantém só o rótulo do link', () => {
    for (const url of ['javascript:alert(1)', 'data:text/html,<script>', '//evil.example', ' ']) {
      expect(isSafeUrl(url)).toBe(false);
    }
    const spans = parseInline('[clique](javascript:alert)');
    expect(spans.every((span) => span.href === null)).toBe(true);
    expect(textOf(spans)).toBe('clique');

    expect(parseInline('[clique](javascript:alert(1))').every((span) => span.href === null)).toBe(true);
  });

  it('não interpreta marcação dentro de código', () => {
    const spans = parseInline('`**nao e negrito**`');
    expect(spans).toHaveLength(1);
    expect(spans[0].code).toBe(true);
    expect(spans[0].strong).toBe(false);
    expect(spans[0].text).toBe('**nao e negrito**');
  });
});

@Component({
  imports: [HxMarkdown],
  template: '<hx-markdown [source]="source()" />',
})
class Host {
  readonly source = signal<string | null>(null);
}

describe('HxMarkdown · renderização segura', () => {
  async function mount(source: string): Promise<HTMLElement> {
    TestBed.configureTestingModule({});
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.source.set(source);
    await fixture.whenStable();
    return fixture.nativeElement as HTMLElement;
  }

  it('monta títulos, listas, tabelas e marcação em linha', async () => {
    const host = await mount(
      '# Título\n\n## Seção\n\nTexto com **ênfase forte**.\n\n- item um\n- item dois\n\n| A | B |\n|---|---|\n| 1 | 2 |',
    );

    expect(host.querySelector('h2')?.textContent?.trim()).toBe('Título');
    expect(host.querySelector('h3')?.textContent?.trim()).toBe('Seção');
    expect(host.querySelector('strong')?.textContent).toBe('ênfase forte');
    expect(Array.from(host.querySelectorAll('li')).map((li) => (li.textContent ?? '').trim())).toEqual([
      'item um',
      'item dois',
    ]);
    expect(Array.from(host.querySelectorAll('th')).map((th) => (th.textContent ?? '').trim())).toEqual(['A', 'B']);
    expect(Array.from(host.querySelectorAll('td')).map((td) => (td.textContent ?? '').trim())).toEqual(['1', '2']);
  });

  it('escapa HTML do texto em vez de injetá-lo no documento', async () => {
    const host = await mount('<img src=x onerror="alert(1)"> e <script>alert(2)</script>');

    expect(host.querySelector('img')).toBeNull();
    expect(host.querySelector('script')).toBeNull();
    expect(host.textContent).toContain('<img src=x onerror="alert(1)">');
    expect(host.textContent).toContain('<script>alert(2)</script>');
  });

  it('não gera âncora para esquema recusado', async () => {
    const host = await mount('[clique](javascript:alert(1))');

    expect(host.querySelector('a')).toBeNull();
    expect(host.textContent).toContain('clique');
  });

  it('abre link permitido em aba nova e sem vazar a referência', async () => {
    const host = await mount('[política](https://sylux.com/cookies)');

    const link = host.querySelector('a');
    expect(link?.getAttribute('href')).toBe('https://sylux.com/cookies');
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer');
    expect(link?.getAttribute('target')).toBe('_blank');
  });
});
