import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { beforeEach, describe, expect, it } from 'vitest';

import { ClauseReview, ClauseTimeline } from './clause-timeline';
import { Clause, groupTimeline } from './contract.models';

function clause(patch: Partial<Clause>): Clause {
  return {
    id: 'k1', contract_id: 'c1', lineage_id: 'l1', version: 1, previous_version_id: null, change_kind: 'created',
    change_reason: null, amendment_id: null, amendment_number: null, clause_type: 'fee_rate', label: 'Taxa de crédito',
    modality: 'credit', brand: '', installments_min: null, installments_max: null, value_amount: null, value_currency: null,
    value_rate: '2.49000000', value_quantity: null, unit: 'percent', terms: null, valid_from: '2025-01-01', valid_to: '2025-06-30',
    extraction_id: null, document_id: 'd1', document_title: 'Contrato assinado', page_number: 3,
    text_excerpt: 'taxa de 2,49% sobre o valor bruto', extraction_method: 'manual', confidence: null,
    validation_status: 'validated', validated: true, validated_by: { id: 'u1', full_name: 'Ana Revisora' },
    validated_at: '2025-01-02T12:00:00Z', validation_note: null, replaced_at: null, replaced_by_id: null, state: 'ended',
    stale_dependent_count: 0, created_by: null, created_at: '2025-01-01T12:00:00Z',
    ...patch,
  };
}

const versions = [
  clause({}),
  clause({
    id: 'k2', version: 2, previous_version_id: 'k1', change_kind: 'superseded', change_reason: 'Aditivo nº 1', amendment_number: 1,
    value_rate: '1.99000000', valid_from: '2025-07-01', valid_to: null, state: 'current', validation_status: 'pending',
    validated: false, validated_by: null, validated_at: null, stale_dependent_count: 2,
  }),
];

function render(inputs: { canWrite?: boolean; canValidate?: boolean; clauses?: Clause[] }) {
  const fixture = TestBed.createComponent(ClauseTimeline);
  fixture.componentRef.setInput('lineages', groupTimeline(inputs.clauses ?? versions));
  fixture.componentRef.setInput('canWrite', inputs.canWrite ?? false);
  fixture.componentRef.setInput('canValidate', inputs.canValidate ?? false);
  fixture.detectChanges();
  return fixture;
}

const buttons = (root: HTMLElement): string[] =>
  Array.from(root.querySelectorAll('button')).map((b) => b.textContent?.trim() ?? '');

describe('ClauseTimeline', () => {
  beforeEach(() => TestBed.configureTestingModule({ providers: [provideRouter([])] }));

  it('mostra as versões da mais nova para a mais antiga e destaca a em vigor', () => {
    const root = render({}).nativeElement as HTMLElement;
    const items = Array.from(root.querySelectorAll('li'));
    expect(items).toHaveLength(2);
    expect(items[0].classList.contains('current')).toBe(true);
    expect(items[0].textContent).toContain('1,99%');
    expect(items[0].textContent).toContain('desde 01/07/2025');
    expect(items[0].textContent).toContain('Aguardando validação');
    expect(items[0].textContent).toContain('Aditivo nº 1');
    expect(items[1].classList.contains('current')).toBe(false);
    expect(items[1].textContent).toContain('2,49%');
    expect(items[1].textContent).toContain('validada por Ana Revisora');
    expect(root.textContent).toContain('2 dependente(s) desatualizado(s)');
  });

  it('liga o trecho ao documento de origem, com a página', () => {
    const root = render({}).nativeElement as HTMLElement;
    const link = root.querySelector('li a') as HTMLAnchorElement;
    expect(link.getAttribute('href')).toBe('/documentos/d1?page=3');
    expect(link.textContent).toContain('Contrato assinado, página 3');
    expect(root.querySelector('blockquote')?.textContent).toBe('taxa de 2,49% sobre o valor bruto');
  });

  it('sem permissão, só oferece a comparação', () => {
    expect(buttons(render({}).nativeElement)).toEqual(['Comparar com a anterior']);
  });

  it('com contracts.write oferece suceder e corrigir; com contracts.validate, validar e rejeitar', () => {
    expect(buttons(render({ canWrite: true }).nativeElement)).toEqual(['Comparar com a anterior', 'Suceder', 'Corrigir', 'Corrigir']);
    expect(buttons(render({ canValidate: true }).nativeElement)).toEqual(['Comparar com a anterior', 'Validar', 'Rejeitar', 'Rejeitar']);
  });

  it('emite a intenção de validar com a versão escolhida', () => {
    const fixture = render({ canValidate: true });
    const seen: ClauseReview[] = [];
    fixture.componentInstance.review.subscribe((r) => seen.push(r));
    const validate = Array.from((fixture.nativeElement as HTMLElement).querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Validar');
    validate?.click();
    expect(seen).toHaveLength(1);
    expect(seen[0].decision).toBe('validate');
    expect(seen[0].clause.id).toBe('k2');
  });

  it('sem cláusula, mostra o estado vazio sem inventar taxa', () => {
    const root = render({ clauses: [] }).nativeElement as HTMLElement;
    expect(root.querySelectorAll('li')).toHaveLength(0);
    expect(root.textContent).toContain('Nenhuma cláusula');
  });
});
