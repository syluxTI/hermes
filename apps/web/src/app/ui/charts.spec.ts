import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';

import { BreakdownItem, ChartSeries, HxBarChart, HxBreakdown, HxLineChart } from './charts';

const categories = ['out/2026', 'nov/2026', 'dez/2026'];
const series: ChartSeries[] = [
  { key: 'a', label: 'Bruto', values: ['100.000000', null, '300.000000'] },
  { key: 'b', label: 'Taxas', values: ['-10.000000', '-20.000000', '-30.000000'] },
];

function render<T>(type: new () => T, inputs: Record<string, unknown>): HTMLElement {
  const fixture = TestBed.createComponent(type as never);
  for (const [name, value] of Object.entries(inputs)) {
    fixture.componentRef.setInput(name, value);
  }
  fixture.detectChanges();
  return fixture.nativeElement as HTMLElement;
}

describe('HxBarChart', () => {
  it('mostra estado vazio, sem eixo, quando não há série', () => {
    const el = render(HxBarChart, { title: 'Receita' });
    expect(el.querySelector('hx-empty')).not.toBeNull();
    expect(el.querySelector('svg')).toBeNull();
    expect(el.querySelector('table')).toBeNull();
  });

  it('mostra estado vazio quando todos os pontos são desconhecidos', () => {
    const el = render(HxBarChart, {
      categories,
      series: [{ key: 'a', label: 'Bruto', values: [null, null, null] }],
    });
    expect(el.querySelector('hx-empty')).not.toBeNull();
    expect(el.querySelector('svg')).toBeNull();
  });

  it('desenha uma barra por valor conhecido e nenhuma para o desconhecido', () => {
    const el = render(HxBarChart, { categories, series, title: 'Receita' });
    expect(el.querySelectorAll('rect.b0')).toHaveLength(2);
    expect(el.querySelectorAll('rect.b1')).toHaveLength(3);
    expect(el.querySelectorAll('rect.hit')).toHaveLength(3);
  });

  it('descreve cada categoria para leitor de tela com o desconhecido explícito', () => {
    const el = render(HxBarChart, { categories, series });
    const labels = Array.from(el.querySelectorAll('rect.hit'), (hit) => hit.getAttribute('aria-label'));
    expect(labels[0]).toBe('out/2026: Bruto BRL 100,00; Taxas BRL -10,00');
    expect(labels[1]).toBe('nov/2026: Bruto valor desconhecido; Taxas BRL -20,00');
  });

  it('oferece a tabela alternativa com os mesmos valores em 2 casas', () => {
    const el = render(HxBarChart, { categories, series, title: 'Receita' });
    const cells = Array.from(el.querySelectorAll('tbody tr'), (row) =>
      Array.from(row.children, (cell) => cell.textContent?.trim()),
    );
    expect(cells).toEqual([
      ['out/2026', '100,00', '-10,00'],
      ['nov/2026', '—', '-20,00'],
      ['dez/2026', '300,00', '-30,00'],
    ]);
    expect(el.querySelector('caption')?.textContent?.trim()).toBe('Receita · valores em BRL');
  });

  it('no empilhado, o total da categoria com desconhecido fica desconhecido e parcial', () => {
    const el = render(HxBarChart, { categories, series, mode: 'stacked' });
    const totals = Array.from(el.querySelectorAll('tbody tr'), (row) => row.lastElementChild?.textContent?.trim());
    expect(totals).toEqual(['BRL 90,00', 'desconhecido (parcial)', 'BRL 270,00']);
  });

  it('abre a dica pelo teclado e fecha com Esc', () => {
    const fixture = TestBed.createComponent(HxBarChart);
    fixture.componentRef.setInput('categories', categories);
    fixture.componentRef.setInput('series', series);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const hits = el.querySelectorAll<SVGElement>('rect.hit');
    expect(hits[0].getAttribute('tabindex')).toBe('0');
    expect(hits[1].getAttribute('tabindex')).toBe('-1');

    hits[1].dispatchEvent(new Event('focus'));
    fixture.detectChanges();
    expect(el.querySelector('.tip .eyebrow')?.textContent).toBe('nov/2026');
    expect(el.querySelector('.tip')?.textContent).toContain('—');
    expect(hits[1].getAttribute('tabindex')).toBe('0');

    hits[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    fixture.detectChanges();
    expect(el.querySelector('.tip')).toBeNull();
  });

  it('prioriza erro e carregamento sobre o desenho', () => {
    expect(render(HxBarChart, { categories, series, error: 'falhou' }).querySelector('hx-error')).not.toBeNull();
    const loading = render(HxBarChart, { categories, series, loading: true });
    expect(loading.querySelector('hx-skeleton')).not.toBeNull();
    expect(loading.querySelector('svg')).toBeNull();
  });
});

describe('HxLineChart', () => {
  it('quebra a linha na lacuna e marca só os pontos conhecidos', () => {
    const el = render(HxLineChart, { categories, series });
    const paths = el.querySelectorAll('path.ln');
    expect(paths[0].getAttribute('d')).toBe('');
    expect(paths[1].getAttribute('d')?.match(/[ML]/g)).toEqual(['M', 'L', 'L']);
    expect(el.querySelectorAll('circle.l0')).toHaveLength(2);
    expect(el.querySelectorAll('circle.l1')).toHaveLength(3);
  });

  it('desenha a área apenas quando pedida', () => {
    expect(render(HxLineChart, { categories, series }).querySelector('path.area')).toBeNull();
    expect(render(HxLineChart, { categories, series, area: true }).querySelectorAll('path.area')).toHaveLength(2);
  });
});

describe('HxBreakdown', () => {
  const items: BreakdownItem[] = [
    { label: 'Banco', value: '25.000000' },
    { label: 'Adquirente', value: '75.000000' },
  ];

  const rows = (el: HTMLElement): (string | undefined)[][] =>
    Array.from(el.querySelectorAll('tbody tr'), (row) => [
      row.querySelector('th')?.textContent?.trim(),
      row.querySelector('.num')?.textContent?.trim(),
      row.querySelector('.share')?.textContent?.trim(),
    ]);

  it('ordena por valor e calcula a participação exata', () => {
    const el = render(HxBreakdown, { items, sort: 'desc' });
    expect(rows(el)).toEqual([
      ['Adquirente', '75,00', '75,0%'],
      ['Banco', '25,00', '25,0%'],
    ]);
    expect(el.querySelector('tfoot')?.textContent).toContain('BRL 100,00');
    expect(el.querySelector('.note')).toBeNull();
  });

  it('declara total parcial quando há item desconhecido, que fica por último e sem zero', () => {
    const el = render(HxBreakdown, { items: [{ label: 'Gateway', value: null }, ...items], sort: 'desc' });
    expect(rows(el)[2]).toEqual(['Gateway', '—', '—']);
    expect(el.querySelector('tfoot th')?.textContent?.trim()).toBe('Total parcial');
    expect(el.querySelector('.note')?.textContent).toContain('1 item(ns) com valor desconhecido');
  });

  it('fica vazio sem item ou só com desconhecidos', () => {
    expect(render(HxBreakdown, {}).querySelector('hx-empty')).not.toBeNull();
    expect(render(HxBreakdown, { items: [{ label: 'x', value: null }] }).querySelector('hx-empty')).not.toBeNull();
  });
});
