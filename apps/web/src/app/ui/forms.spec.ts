import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { describe, expect, it } from 'vitest';

import { HxCell, HxColumn, HxDataTable, HxSort } from './data-table';
import { HxDateRange, HxField, HxMoneyInput, HxSearch, HxSegmented, HxSelect, HxTaxIdInput, dateRangeError } from './forms';

function type(input: HTMLInputElement, value: string): void {
  input.value = value;
  input.dispatchEvent(new Event('input'));
}

async function render<T>(component: new () => T) {
  const fixture = TestBed.createComponent(component);
  await fixture.whenStable();
  return fixture;
}

describe('dateRangeError', () => {
  it('aceita lados vazios e ordem correta', () => {
    expect(dateRangeError('', '')).toBeNull();
    expect(dateRangeError('2026-12-01', '')).toBeNull();
    expect(dateRangeError('2026-12-01', '2026-12-01')).toBeNull();
    expect(dateRangeError('2026-11-30', '2026-12-01')).toBeNull();
  });

  it('recusa ordem invertida e data inexistente', () => {
    expect(dateRangeError('2026-12-02', '2026-12-01')).toContain('anterior');
    expect(dateRangeError('2026-02-30', '')).toBe('Data inválida.');
  });
});

@Component({
  imports: [HxMoneyInput, HxTaxIdInput, HxField, HxSelect, HxDateRange, HxSearch, HxSegmented],
  template: `
    <hx-money-input label="Valor" [(value)]="amount" #money />
    <hx-tax-id-input [(value)]="taxId" #tax />
    <hx-field label="Nome" [(value)]="name" [error]="nameError()" hint="dica" />
    <hx-select label="Regime" [options]="options" [(value)]="regime" [loading]="loading()" />
    <hx-date-range [(from)]="from" [(to)]="to" #range />
    <hx-search [(value)]="term" [debounce]="20" />
    <hx-segmented [options]="options" [(value)]="segment" label="Opção" />
    <output>{{ money.invalid() }}|{{ tax.invalid() }}|{{ range.invalid() }}</output>
  `,
})
class FormHost {
  readonly amount = signal<string | null>(null);
  readonly taxId = signal('');
  readonly name = signal('');
  readonly nameError = signal<string | null>(null);
  readonly regime = signal('');
  readonly loading = signal(false);
  readonly from = signal('');
  readonly to = signal('');
  readonly term = signal('');
  readonly segment = signal('a');
  readonly options = [
    { value: 'a', label: 'A' },
    { value: 'b', label: 'B' },
  ];
}

describe('controles de formulário', () => {
  it('HxMoneyInput produz string decimal canônica sem passar por float', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const input = fixture.nativeElement.querySelector('hx-money-input input') as HTMLInputElement;

    type(input, '9.007.199.254.740.993,01');
    expect(host.amount()).toBe('9007199254740993.010000');

    type(input, '12,3,4');
    await fixture.whenStable();
    expect(host.amount()).toBeNull();
    expect(fixture.nativeElement.querySelector('output').textContent).toMatch(/^true\|/);
    expect(fixture.nativeElement.querySelector('hx-money-input .field-error').textContent).toContain('inválido');

    type(input, '-5');
    await fixture.whenStable();
    expect(host.amount()).toBeNull();
    expect(fixture.nativeElement.querySelector('hx-money-input .field-error').textContent).toContain('negativo');

    type(input, '');
    await fixture.whenStable();
    expect(host.amount()).toBeNull();
    expect(fixture.nativeElement.querySelector('hx-money-input .field-error')).toBeNull();
  });

  it('HxMoneyInput reflete valor definido de fora', async () => {
    const fixture = await render(FormHost);
    fixture.componentInstance.amount.set('1234.500000');
    await fixture.whenStable();
    expect((fixture.nativeElement.querySelector('hx-money-input input') as HTMLInputElement).value).toBe('1234,50');
  });

  it('HxTaxIdInput mascara, entrega o valor limpo e valida o dígito', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const input = fixture.nativeElement.querySelector('hx-tax-id-input input') as HTMLInputElement;

    type(input, '12abc34501de35');
    await fixture.whenStable();
    expect(host.taxId()).toBe('12ABC34501DE35');
    expect(input.value).toBe('12.ABC.345/01DE-35');
    expect(fixture.nativeElement.querySelector('hx-tax-id-input .field-error')).toBeNull();

    type(input, '12.ABC.345/01DE-36');
    await fixture.whenStable();
    expect(fixture.nativeElement.querySelector('hx-tax-id-input .field-error').textContent).toContain('CNPJ inválido');
    expect(fixture.nativeElement.querySelector('output').textContent).toContain('|true|');

    type(input, '529.982.247-25');
    await fixture.whenStable();
    expect(host.taxId()).toBe('52998224725');
    expect(fixture.nativeElement.querySelector('hx-tax-id-input .field-error')).toBeNull();
  });

  it('HxField liga rótulo, valor, dica e erro acessível', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const input = fixture.nativeElement.querySelector('hx-field input') as HTMLInputElement;

    type(input, 'ACME');
    expect(host.name()).toBe('ACME');
    expect(input.labels?.[0].textContent).toContain('Nome');
    expect(fixture.nativeElement.querySelector('hx-field .field-hint').textContent).toBe('dica');

    host.nameError.set('Campo obrigatório.');
    await fixture.whenStable();
    expect(input.getAttribute('aria-invalid')).toBe('true');
    const message = fixture.nativeElement.querySelector('hx-field .field-error') as HTMLElement;
    expect(message.textContent).toBe('Campo obrigatório.');
    expect(input.getAttribute('aria-describedby')).toBe(message.id);
  });

  it('HxSelect desabilita enquanto carrega e emite a escolha', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const select = fixture.nativeElement.querySelector('hx-select select') as HTMLSelectElement;

    host.loading.set(true);
    await fixture.whenStable();
    expect(select.disabled).toBe(true);
    expect(select.getAttribute('aria-busy')).toBe('true');

    host.loading.set(false);
    await fixture.whenStable();
    select.value = 'b';
    select.dispatchEvent(new Event('change'));
    expect(host.regime()).toBe('b');
  });

  it('HxDateRange acusa ordem invertida', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    host.from.set('2026-12-10');
    host.to.set('2026-12-01');
    await fixture.whenStable();
    expect(fixture.nativeElement.querySelector('hx-date-range .field-error').textContent).toContain('anterior');
    expect(fixture.nativeElement.querySelector('output').textContent).toMatch(/\|true$/);
  });

  it('HxSearch só emite depois do debounce, e na hora com Enter', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const input = fixture.nativeElement.querySelector('hx-search input') as HTMLInputElement;

    type(input, 'pix');
    expect(host.term()).toBe('');
    await new Promise((resolve) => setTimeout(resolve, 60));
    expect(host.term()).toBe('pix');

    type(input, 'pix recebido ');
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    expect(host.term()).toBe('pix recebido');
  });

  it('HxSegmented é um radiogroup navegável por setas', async () => {
    const fixture = await render(FormHost);
    const host = fixture.componentInstance;
    const group = fixture.nativeElement.querySelector('hx-segmented') as HTMLElement;
    const buttons = group.querySelectorAll('button');

    expect(group.getAttribute('role')).toBe('radiogroup');
    expect(buttons[0].getAttribute('aria-checked')).toBe('true');
    buttons[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' }));
    expect(host.segment()).toBe('b');
  });
});

interface Row {
  id: string;
  name: string;
  amount: string | null;
}

@Component({
  imports: [HxDataTable, HxCell],
  template: `
    <hx-data-table
      [columns]="columns"
      [rows]="rows"
      [rowKey]="key"
      [serverSide]="server()"
      [sort]="sort()"
      [clickable]="true"
      (sortChange)="sort.set($event)"
      (rowClick)="clicked.set($event.id)"
    >
      <ng-template hxCell="amount" [hxCellOf]="rows" let-row><b class="rich">{{ row.amount ?? '—' }}</b></ng-template>
    </hx-data-table>
  `,
})
class TableHost {
  readonly server = signal(true);
  readonly sort = signal<HxSort | null>(null);
  readonly clicked = signal<string | null>(null);
  readonly key = (row: Row): string => row.id;
  readonly rows: Row[] = [
    { id: '2', name: 'Beta', amount: null },
    { id: '1', name: 'Alfa', amount: '10.000000' },
  ];
  readonly columns: HxColumn<Row>[] = [
    { key: 'name', label: 'Nome', sortable: true, value: (r) => r.name },
    { key: 'amount', label: 'Valor', align: 'right', value: (r) => r.amount ?? '—' },
  ];
}

describe('HxDataTable', () => {
  const names = (el: HTMLElement): string[] =>
    Array.from(el.querySelectorAll('tbody tr td:first-child')).map((td) => td.textContent?.trim() ?? '');

  it('no modo servidor preserva a ordem recebida e só emite a ordenação', async () => {
    const fixture = await render(TableHost);
    const el = fixture.nativeElement as HTMLElement;

    expect(el.querySelector('.toolbar')).toBeNull();
    expect(names(el)).toEqual(['Beta', 'Alfa']);

    (el.querySelector('th .sort') as HTMLButtonElement).click();
    await fixture.whenStable();
    expect(fixture.componentInstance.sort()).toEqual({ key: 'name', dir: 'asc' });
    expect(names(el)).toEqual(['Beta', 'Alfa']);
    expect(el.querySelector('th')?.getAttribute('aria-sort')).toBe('ascending');

    (el.querySelector('th .sort') as HTMLButtonElement).click();
    await fixture.whenStable();
    expect(fixture.componentInstance.sort()).toEqual({ key: 'name', dir: 'desc' });
    (el.querySelector('th .sort') as HTMLButtonElement).click();
    expect(fixture.componentInstance.sort()).toBeNull();
  });

  it('mantém a ordenação local quando não é controlada pelo servidor', async () => {
    const fixture = await render(TableHost);
    fixture.componentInstance.server.set(false);
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    expect(el.querySelector('.toolbar')).not.toBeNull();
    (el.querySelector('th .sort') as HTMLButtonElement).click();
    await fixture.whenStable();
    expect(names(el)).toEqual(['Alfa', 'Beta']);
  });

  it('renderiza célula rica e emite o clique de linha', async () => {
    const fixture = await render(TableHost);
    const el = fixture.nativeElement as HTMLElement;

    expect(Array.from(el.querySelectorAll('.rich')).map((b) => b.textContent)).toEqual(['—', '10.000000']);
    const row = el.querySelector('tbody tr') as HTMLElement;
    expect(row.getAttribute('tabindex')).toBe('0');
    row.click();
    expect(fixture.componentInstance.clicked()).toBe('2');
  });
});
