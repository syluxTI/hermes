import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Evidence, FindingDetailData, Lock, Locks } from './audits.model';
import { FindingDetail } from './finding-detail';

const URL = `${API_BASE_URL}/findings/f1`;
const ALL = ['audits.read', 'audits.run', 'audits.classify', 'audits.approve', 'disputes.read'];
const UUID = '11111111-2222-3333-4444-555555555555';

const free: Lock = { allowed: true, reasons: [] };
const locked = (...reasons: string[]): Lock => ({ allowed: false, reasons });

function locks(overrides: Partial<Locks> = {}): Locks {
  return {
    classify: free,
    confirm_irregular: locked('Falta revisão humana registrada: o achado precisa ser classificado por um revisor antes (BR-044).', 'Falta evidência documental anexada: documento, cláusula contratual ou norma (BR-044).'),
    approve: locked('Só um achado revisado pode ser aprovado.'),
    reject: locked('Só um achado revisado pode ser devolvido ao revisor.'),
    reopen: locked('O achado já aguarda revisão.'),
    add_evidence: free,
    ...overrides,
  };
}

function evidence(overrides: Partial<Evidence> = {}): Evidence {
  return {
    id: 'ev1',
    audit_finding_id: 'f1',
    evidence_type: 'contract_clause',
    origin: 'engine',
    documentary: true,
    document: { id: 'doc-1', title: 'Contrato de adquirência', doc_type: 'contract', current_version: 2 },
    document_version: 2,
    page_number: 7,
    excerpt: 'A taxa de desconto será de 2,5% sobre o valor bruto.',
    location: null,
    contract_clause_id: 'cl-1',
    contract_id: 'ct-1',
    clause_label: 'MDR crédito à vista',
    clause_version: 3,
    tax_rule_id: null,
    tax_rule_title: null,
    transaction_id: null,
    movement_id: null,
    raw_record_id: 'raw-1',
    reconciliation_item_id: 'item-1',
    note: null,
    hash: 'abc123def456abc123def456',
    added_by: null,
    added_at: '2026-04-01T12:00:00Z',
    revoked_at: null,
    revoked_by: null,
    revoke_reason: null,
    ...overrides,
  };
}

// Dados de exemplo: existem só neste teste.
function detail(overrides: Partial<FindingDetailData> = {}): FindingDetailData {
  return {
    id: 'f1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    audit_id: 'a1',
    audit_code: 'AUD-0001',
    audit_status: 'in_review',
    company_id: 'e1',
    company_name: 'Empresa de Teste Ltda',
    fact_kind: 'payment_fee',
    transaction_id: 't1',
    payment_fee_id: null,
    raw_record_id: 'raw-1',
    financial_account_id: null,
    financial_account_name: null,
    fee_type: 'mdr',
    provider_key: 'adquirente_teste',
    occurred_on: '2026-03-10',
    base_amount: '1000.000000',
    charged_rate: '3.000000',
    expected_rate: '2.500000',
    expected_value: '25.000000',
    charged_value: '30.000000',
    difference_value: '5.000000',
    currency: 'BRL',
    origin: 'engine',
    rule_key: 'fee.mdr',
    rule_version: '2026.03',
    reference_document: { id: 'doc-1', title: 'Contrato de adquirência', doc_type: 'contract', current_version: 2 },
    data_source: 'Extrato da adquirente (importação 12)',
    confidence: '0.9000',
    financial_impact: '5.000000',
    rationale: 'Cobrado 3% onde a cláusula vigente fixa 2,5%.',
    limitations: 'Cláusula extraída por OCR.',
    requires_validation: true,
    expected_source: 'contract_clause',
    expected_source_validated: true,
    source_conflict: false,
    contract_id: 'ct-1',
    contract_clause_id: 'cl-1',
    charged_after_contract_end: false,
    engine_classification: 'divergence_identified',
    classification: 'divergence_identified',
    classification_origin: 'engine',
    status: 'pending_review',
    reviewed_by: null,
    reviewed_at: null,
    review_rationale: null,
    approved_by: null,
    approved_at: null,
    approval_note: null,
    recovered_amount: '0.000000',
    needs_reevaluation: false,
    reevaluation_reason: null,
    active: true,
    ended_at: null,
    end_kind: null,
    end_reason: null,
    evidence_count: 0,
    documentary_evidence_count: 0,
    dispute_id: null,
    dispute_code: null,
    created_at: '2026-04-01T12:00:00Z',
    updated_at: '2026-04-01T12:00:00Z',
    calculation: {
      engine_version: '1.2.0',
      ruleset_version: '2026.03',
      rule_key: 'fee.mdr',
      fact_date: '2026-03-10',
      tolerance: '0.01',
      steps: [
        { key: 'base', label: 'Base de cálculo', value: '1000.000000', unit: 'BRL' },
        { key: 'expected', label: 'Valor esperado', formula: '1000 × 2.5% ÷ 100', value: '25.000000', unit: 'BRL', note: 'cláusula vigente na data' },
        { key: 'unknown', label: 'Taxa de mercado', value: null },
      ],
      clauses: [
        {
          id: 'cl-1',
          contract_id: 'ct-1',
          contract_title: 'Contrato de adquirência',
          clause_type: 'mdr',
          label: 'MDR crédito à vista',
          version: 3,
          unit: 'percent',
          rate: '2.500000',
          amount: null,
          currency: 'BRL',
          valid_from: '2026-01-01',
          valid_to: null,
          validated: true,
          source: 'contract_clause',
          amendment_number: null,
          document_id: 'doc-1',
          document_title: 'Contrato de adquirência',
          page_number: 7,
          text_excerpt: 'A taxa de desconto será de 2,5%.',
          extraction_method: 'ocr',
          confidence: '0.9500',
        },
      ],
      conflicts: [],
      clause_outcome: 'found',
    },
    evidences: [],
    history: [],
    stale_clause_uses: [],
    locks: locks(),
    ...overrides,
  };
}

describe('FindingDetail · achado de auditoria', () => {
  let fixture: ComponentFixture<FindingDetail>;
  let http: HttpTestingController;

  function setup(permissions: string[] = ALL): void {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(FindingDetail);
    fixture.componentRef.setInput('id', 'f1');
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const field = (name: string): string => el().querySelector(`[data-field="${name}"]`)?.textContent ?? '';
  const button = (action: string): HTMLButtonElement | null => el().querySelector(`[data-action="${action}"]`);
  const actions = (): string[] => [...el().querySelectorAll('hx-page-header [data-action]')].map((node) => node.getAttribute('data-action') ?? '');
  const instance = <K extends string>(): Record<K, { set(value: unknown): void }> =>
    fixture.componentInstance as unknown as Record<K, { set(value: unknown): void }>;

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function load(data: FindingDetailData): Promise<void> {
    http.expectOne(URL).flush(data);
    await settle();
  }

  function click(action: string, within: ParentNode = el()): void {
    (within.querySelector(`[data-action="${action}"]`) as HTMLButtonElement).click();
    fixture.detectChanges();
  }

  function write(value: string): void {
    const areas = el().querySelectorAll('hx-modal textarea');
    const area = areas[areas.length - 1] as HTMLTextAreaElement;
    area.value = value;
    area.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  function submit(): void {
    (el().querySelector('hx-modal form') as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  describe('estados da tela', () => {
    it('sem audits.read: avisa e não chama a API', () => {
      setup([]);
      expect(text()).toContain('Sem permissão');
      http.expectNone(() => true);
    });

    it('carregando: esqueleto antes da resposta', async () => {
      setup();
      expect(el().querySelector('hx-skeleton')).not.toBeNull();
      await load(detail());
    });

    it('404: achado não encontrado, sem "tentar de novo" e sem dado algum', async () => {
      setup();
      http.expectOne(URL).flush({ status: 404, detail: 'Achado não encontrado' }, { status: 404, statusText: 'x' });
      await settle();
      expect(text()).toContain('Achado não encontrado');
      expect(text()).toContain('fora do seu escopo');
      expect(text()).not.toContain('Tentar de novo');
      expect(el().querySelector('[data-test="twelve"]')).toBeNull();
    });

    it('erro do servidor: detalhe do backend e "tentar de novo"', async () => {
      setup();
      http.expectOne(URL).flush({ status: 500, title: 'Falha no servidor', detail: 'Banco indisponível.' }, { status: 500, statusText: 'x' });
      await settle();
      expect(text()).toContain('Banco indisponível.');
      expect(text()).toContain('Tentar de novo');
    });

    it('vazio: sem evidências e sem histórico, cada bloco explica a ausência', async () => {
      setup();
      await load(detail({ calculation: null }));
      expect(text()).toContain('Nenhuma evidência');
      expect(text()).toContain('Sem histórico');
      expect(text()).toContain('Sem cálculo gravado');
    });
  });

  describe('os doze campos', () => {
    it('renderiza exatamente os doze, com os valores do achado', async () => {
      setup();
      await load(detail());
      const names = [...el().querySelectorAll('[data-field]')].map((node) => node.getAttribute('data-field'));
      expect(names).toHaveLength(12);
      expect([...names].sort()).toEqual(
        ['charged_value', 'confidence', 'data_source', 'difference_value', 'expected_value', 'financial_impact', 'limitations', 'origin', 'rationale', 'reference_document', 'requires_validation', 'rule'].sort(),
      );
      expect(field('expected_value')).toContain('25,000000');
      expect(field('charged_value')).toContain('30,000000');
      expect(field('difference_value')).toContain('+5,000000');
      expect(field('origin')).toContain('Motor de auditoria');
      expect(field('rule')).toContain('fee.mdr · v2026.03');
      expect(field('reference_document')).toContain('Contrato de adquirência');
      expect(el().querySelector('[data-field="reference_document"] a')?.getAttribute('href')).toBe('/documentos/doc-1');
      expect(field('data_source')).toContain('Extrato da adquirente (importação 12)');
      expect(field('confidence')).toContain('90%');
      expect(field('financial_impact')).toContain('5,000000');
      expect(field('rationale')).toContain('Cobrado 3% onde a cláusula vigente fixa 2,5%.');
      expect(field('limitations')).toContain('Cláusula extraída por OCR.');
      expect(field('requires_validation')).toContain('Sim');
    });

    it('null é desconhecido: travessão, nunca zero', async () => {
      setup();
      await load(detail({ expected_value: null, difference_value: null, financial_impact: null, reference_document: null, expected_rate: null, expected_source: 'none', classification: 'no_documentary_basis_found', engine_classification: 'no_documentary_basis_found' }));
      for (const name of ['expected_value', 'difference_value', 'financial_impact', 'reference_document']) {
        expect(field(name)).toContain('—');
        expect(field(name)).not.toMatch(/0,0/);
      }
      expect(field('expected_value')).toContain('desconhecido (não é zero)');
      expect(field('charged_value')).toContain('30,000000');
    });
  });

  describe('classificação, fonte e alertas', () => {
    it('classificação atual e a do motor, fonte do valor esperado e se foi validada', async () => {
      setup();
      await load(detail({ classification: 'possibly_undue', classification_origin: 'human', status: 'reviewed', expected_source_validated: false }));
      expect(el().querySelector('[data-test="classification"]')?.textContent).toContain('Possivelmente indevida');
      expect(el().querySelector('[data-test="classification"]')?.textContent).toContain('Pessoa');
      expect(el().querySelector('[data-test="engine-classification"]')?.textContent).toContain('Divergência identificada');
      const source = el().querySelector('[data-test="expected-source"]')?.textContent ?? '';
      expect(source).toContain('Cláusula contratual');
      expect(source).toContain('NÃO validada');
      expect(el().querySelector('[data-test="source-conflict"]')).toBeNull();
      expect(el().querySelector('[data-test="after-contract-end"]')).toBeNull();
    });

    it('"sem base documental" nunca aparece como indevida ou irregular', async () => {
      setup(['audits.read']);
      await load(detail({ classification: 'no_documentary_basis_found', engine_classification: 'no_documentary_basis_found', expected_source: 'none', expected_value: null, difference_value: null, financial_impact: null }));
      expect(el().querySelector('hx-page-header')?.textContent).toContain('Sem base documental');
      expect(el().querySelector('[data-test="classification"]')?.textContent).not.toMatch(/indevid|irregular/i);
      expect(el().querySelector('[data-test="no-basis-note"]')?.textContent).toContain('não afirma que a cobrança seja incorreta');
      expect(el().querySelector('[data-test="expected-source"]')?.textContent).toContain('Nenhuma fonte encontrada');
    });

    it('"divergência identificada" não é exibida como irregularidade', async () => {
      setup(['audits.read']);
      await load(detail());
      expect(el().querySelector('hx-page-header')?.textContent).toContain('Divergência identificada');
      expect(el().querySelector('[data-test="classification"]')?.textContent).not.toMatch(/irregular/i);
    });

    it('conflito de fontes e cobrança após o fim do contrato são sinalizados', async () => {
      setup();
      const data = detail({ source_conflict: true, charged_after_contract_end: true });
      data.calculation = {
        ...data.calculation,
        conflicts: [{ prevailing_source: 'contract_amendment', overridden_source: 'fee_table', prevailing_value: '25.000000', overridden_value: '28.000000', description: 'Aditivo 2 e tabela de tarifas divergem.' }],
      };
      await load(data);
      expect(el().querySelector('[data-test="source-conflict"]')?.textContent).toContain('Conflito de fontes');
      expect(el().querySelector('[data-test="after-contract-end"]')?.textContent).toContain('Cobrança após o fim do contrato');
      const conflict = el().querySelector('[data-conflict]')?.textContent ?? '';
      expect(conflict).toContain('Aditivo 2 e tabela de tarifas divergem.');
      expect(conflict).toContain('Prevaleceu Aditivo contratual (25.000000) sobre');
      expect(conflict).toContain('Tabela de tarifas (28.000000)');
    });

    it('cálculo explicado: passos, cláusulas consideradas e ausência de conflitos', async () => {
      setup();
      await load(detail());
      const calculation = el().querySelector('[data-test="calculation"]') as Element;
      expect(calculation.querySelectorAll('tr[data-step]')).toHaveLength(3);
      const expected = calculation.querySelector('tr[data-step="expected"]')?.textContent ?? '';
      expect(expected).toContain('1000 × 2.5% ÷ 100');
      expect(expected).toContain('25.000000');
      expect(expected).toContain('cláusula vigente na data');
      // Passo sem valor: desconhecido, não zero.
      const unknown = [...(calculation.querySelector('tr[data-step="unknown"]') as Element).querySelectorAll('td')].map((td) => td.textContent?.trim());
      expect(unknown[2]).toBe('—');
      const clause = calculation.querySelector('[data-clause="cl-1"]')?.textContent ?? '';
      expect(clause).toContain('MDR crédito à vista');
      expect(clause).toContain('versão 3');
      expect(clause).toContain('taxa 2,5%');
      expect(clause).toContain('página 7');
      expect(clause).toContain('validada por uma pessoa');
      expect(calculation.textContent).toContain('Nenhum conflito entre fontes.');
    });
  });

  describe('evidências, histórico e reavaliação', () => {
    it('evidência mostra documento, versão, página, trecho, cláusula, registro bruto e resultado de conciliação', async () => {
      setup();
      await load(detail({ evidences: [evidence()], evidence_count: 1, documentary_evidence_count: 1 }));
      const card = el().querySelector('[data-evidence="ev1"]') as Element;
      expect(card.textContent).toContain('Cláusula contratual');
      expect(card.textContent).toContain('documental');
      expect(card.textContent).toContain('Contrato de adquirência');
      expect(card.textContent).toContain('versão 2');
      expect(card.textContent).toContain('página 7');
      expect(card.textContent).toContain('A taxa de desconto será de 2,5% sobre o valor bruto.');
      expect(card.textContent).toContain('MDR crédito à vista');
      expect(card.textContent).toContain('Registro bruto');
      expect(card.querySelector('a[href="/conciliacao/itens/item-1"]')).not.toBeNull();
      expect(card.querySelector('a[href="/documentos/doc-1"]')).not.toBeNull();
      expect(card.classList.contains('revoked')).toBe(false);
    });

    it('evidência revogada continua visível, riscada, com o motivo, e não oferece revogar de novo', async () => {
      setup();
      await load(detail({ evidences: [evidence({ revoked_at: '2026-04-02T12:00:00Z', revoked_by: { id: 'u2', full_name: 'Pessoa Revisora' }, revoke_reason: 'Documento errado anexado.' })] }));
      const card = el().querySelector('[data-evidence="ev1"]') as Element;
      expect(card.classList.contains('revoked')).toBe(true);
      expect(card.querySelector('.struck')).not.toBeNull();
      const revoked = card.querySelector('[data-test="revoked"]')?.textContent ?? '';
      expect(revoked).toContain('Revogada');
      expect(revoked).toContain('Pessoa Revisora');
      expect(revoked).toContain('Motivo: Documento errado anexado.');
      expect(card.querySelector('[data-action="revoke"]')).toBeNull();
    });

    it('revogar evidência exige motivo e chama DELETE com reason', async () => {
      setup();
      await load(detail({ evidences: [evidence()] }));
      click('revoke');
      submit();
      http.expectNone((r) => r.method === 'DELETE');
      expect(text()).toContain('Informe o motivo.');
      write('Documento errado anexado.');
      submit();
      const call = http.expectOne((r) => r.method === 'DELETE' && r.url === `${URL}/evidences/ev1`);
      expect(call.request.params.get('reason')).toBe('Documento errado anexado.');
      call.flush(detail({ evidences: [evidence({ revoked_at: '2026-04-02T12:00:00Z', revoke_reason: 'Documento errado anexado.' })] }));
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(el().querySelector('[data-evidence="ev1"]')?.classList.contains('revoked')).toBe(true);
    });

    it('anexar evidência: tipo + alvo + nota; o alvo é obrigatório', async () => {
      setup();
      await load(detail({ reference_document: null }));
      click('evidence');
      (fixture.componentInstance as unknown as { pickEvidenceType(type: string): void }).pickEvidenceType('invoice');
      fixture.detectChanges();
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Informe o identificador do alvo.');
      const form = instance<'targetId' | 'pageNumber'>();
      form.targetId.set(UUID);
      form.pageNumber.set('3');
      write('Fatura de março.');
      submit();
      const post = http.expectOne(`${URL}/evidences`);
      expect(post.request.method).toBe('POST');
      expect(post.request.body).toEqual({ evidence_type: 'invoice', document_id: UUID, page_number: 3, note: 'Fatura de março.' });
      post.flush(detail({ evidences: [evidence({ evidence_type: 'invoice' })], evidence_count: 1 }), { status: 201, statusText: 'Created' });
      await settle();
      expect(el().querySelector('[data-evidence="ev1"]')?.textContent).toContain('Fatura');
    });

    it('histórico mostra quem fez o quê', async () => {
      setup();
      await load(
        detail({
          history: [
            { id: 'h1', event_type: 'created', from_classification: null, to_classification: 'divergence_identified', from_status: null, to_status: 'pending_review', rationale: null, details: {}, actor: null, actor_type: 'engine', created_at: '2026-04-01T12:00:00Z' },
            { id: 'h2', event_type: 'evidence_added', from_classification: null, to_classification: null, from_status: null, to_status: null, rationale: 'Contrato anexado.', details: {}, actor: { id: 'u2', full_name: 'Pessoa Revisora' }, actor_type: 'user', created_at: '2026-04-02T12:00:00Z' },
          ],
        }),
      );
      expect(text()).toContain('Achado criado pelo motor');
      expect(text()).toContain('Evidência anexada');
      expect(text()).toContain('Pessoa Revisora');
    });

    it('pendência de reavaliação: mostra o motivo, a cláusula desatualizada e a ação de resolver', async () => {
      setup();
      await load(
        detail({
          needs_reevaluation: true,
          reevaluation_reason: 'A cláusula usada foi substituída por nova versão.',
          stale_clause_uses: [
            { id: 'use-1', clause_id: 'cl-1', contract_id: 'ct-1', clause_label: 'MDR crédito à vista', clause_type: 'mdr', clause_version: 3, used_for_date: '2026-03-10', note: null, registered_at: '2026-04-01T12:00:00Z', stale: true, stale_at: '2026-04-05T12:00:00Z', stale_reason: 'nova versão da cláusula', stale_cause_clause_id: 'cl-2', resolved_at: null, resolution_note: null },
          ],
        }),
      );
      const box = el().querySelector('[data-test="reevaluation"]')?.textContent ?? '';
      expect(box).toContain('A cláusula usada foi substituída por nova versão.');
      expect(box).toContain('MDR crédito à vista');
      expect(box).toContain('nova versão da cláusula');
      click('resolve');
      submit();
      http.expectNone((r) => r.method === 'POST');
      write('Conferido: a nova versão mantém a taxa de 2,5%.');
      submit();
      const post = http.expectOne(`${URL}/reevaluation/resolve`);
      expect(post.request.body).toEqual({ note: 'Conferido: a nova versão mantém a taxa de 2,5%.' });
      post.flush(detail());
      await settle();
      expect(el().querySelector('[data-test="reevaluation"]')).toBeNull();
    });

    it('sem audits.classify a reavaliação aparece, mas sem a ação de resolver', async () => {
      setup(['audits.read']);
      await load(detail({ needs_reevaluation: true }));
      expect(el().querySelector('[data-test="reevaluation"]')).not.toBeNull();
      expect(button('resolve')).toBeNull();
    });
  });

  describe('permissões e travas decidem as ações', () => {
    it('só leitura: nenhuma ação e nenhum aviso de bloqueio', async () => {
      setup(['audits.read']);
      await load(detail({ evidences: [evidence()] }));
      expect(el().querySelectorAll('[data-action]')).toHaveLength(0);
      expect(el().querySelector('[data-test="blocked"]')).toBeNull();
    });

    it('audits.classify sem audits.approve: classifica e anexa, mas confirmar irregularidade não é oferecido', async () => {
      setup(['audits.read', 'audits.classify']);
      await load(detail({ locks: locks({ confirm_irregular: free }) }));
      expect(actions()).toEqual(['classify', 'evidence']);
      expect(button('confirm_irregular')).toBeNull();
      expect(el().querySelector('[data-test="irregular-permission"]')?.textContent).toContain('audits.approve');
      click('classify');
      const option = [...el().querySelectorAll('hx-modal option')].find((o) => o.textContent?.includes('Irregularidade confirmada')) as HTMLOptionElement;
      expect(option.disabled).toBe(true);
      expect(el().querySelector('hx-modal')?.textContent).toContain('exige também a permissão de aprovação');
    });

    it('com audits.approve e trava de estado: confirmar irregularidade desabilitado, com os motivos do servidor', async () => {
      setup();
      await load(detail());
      expect(actions()).toEqual(['classify', 'confirm_irregular', 'approve', 'reject', 'reopen', 'evidence']);
      expect(button('confirm_irregular')?.disabled).toBe(true);
      const why = el().querySelector('[data-blocked="confirm_irregular"]')?.textContent ?? '';
      expect(why).toContain('Falta revisão humana registrada');
      expect(why).toContain('Falta evidência documental anexada');
      expect(el().querySelector('[data-blocked="approve"]')?.textContent).toContain('Só um achado revisado pode ser aprovado.');
      expect(button('classify')?.disabled).toBe(false);
      expect(el().querySelector('[data-blocked="classify"]')).toBeNull();
    });

    it('trava liberada e audits.approve: confirmar irregularidade envia irregular_confirmed com a fundamentação', async () => {
      setup();
      await load(detail({ classification: 'possibly_undue', status: 'reviewed', locks: locks({ confirm_irregular: free, approve: free, reject: free }) }));
      expect(button('confirm_irregular')?.disabled).toBe(false);
      click('confirm_irregular');
      submit();
      http.expectNone((r) => r.method === 'PATCH');
      write('Cláusula 4.2 e fatura comprovam a cobrança acima do contratado.');
      submit();
      const patch = http.expectOne(`${URL}/classification`);
      expect(patch.request.method).toBe('PATCH');
      expect(patch.request.body).toEqual({ classification: 'irregular_confirmed', rationale: 'Cláusula 4.2 e fatura comprovam a cobrança acima do contratado.' });
      patch.flush(detail({ classification: 'irregular_confirmed', status: 'approved' }));
      await settle();
      expect(el().querySelector('hx-page-header')?.textContent).toContain('Irregularidade confirmada');
    });

    it('achado aprovado: classificar desabilitado com o motivo', async () => {
      setup();
      await load(detail({ status: 'approved', locks: locks({ classify: locked('O achado já foi aprovado; reabra-o para reclassificar.'), reopen: free }) }));
      expect(button('classify')?.disabled).toBe(true);
      expect(el().querySelector('[data-blocked="classify"]')?.textContent).toContain('reabra-o para reclassificar');
      expect(button('reopen')?.disabled).toBe(false);
    });
  });

  describe('classificar', () => {
    it('o select traz as nove classificações', async () => {
      setup();
      await load(detail());
      click('classify');
      const labels = [...el().querySelectorAll('hx-modal hx-select')][0].querySelectorAll('option');
      const texts = [...labels].map((o) => o.textContent?.trim()).filter((label) => label !== '');
      expect(texts.slice(-9)).toEqual([
        'Regular',
        'Divergência identificada',
        'Possivelmente indevida',
        'Duplicada',
        'Acima da taxa contratada',
        'Sem base documental',
        'Inconsistência tributária',
        'Requer revisão especializada',
        'Irregularidade confirmada',
      ]);
    });

    it('exige classificação e fundamentação com ao menos 10 caracteres: nada é enviado sem elas', async () => {
      setup();
      await load(detail());
      click('classify');
      submit();
      expect(text()).toContain('Escolha a classificação.');
      expect(text()).toContain('Informe a fundamentação.');
      instance<'classification'>().classification.set('above_contracted_rate');
      write('curta');
      submit();
      expect(text()).toContain('Escreva ao menos 10 caracteres.');
      http.expectNone((r) => r.method === 'PATCH');
      expect(el().querySelector('hx-modal')).not.toBeNull();
    });

    it('envia classificação, fundamentação e fundamento opcional; mostra o que voltou', async () => {
      setup();
      await load(detail());
      click('classify');
      const form = instance<'classification' | 'basis'>();
      form.classification.set('above_contracted_rate');
      form.basis.set('contract_clause');
      write('  A cláusula 4.2 fixa 2,5% e foram cobrados 3%.  ');
      submit();
      const patch = http.expectOne(`${URL}/classification`);
      expect(patch.request.body).toEqual({ classification: 'above_contracted_rate', rationale: 'A cláusula 4.2 fixa 2,5% e foram cobrados 3%.', basis: 'contract_clause' });
      patch.flush(detail({ classification: 'above_contracted_rate', classification_origin: 'human', status: 'reviewed' }));
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(el().querySelector('hx-page-header')?.textContent).toContain('Acima da taxa contratada');
    });

    it('422 do servidor (BR-041) aparece com o detail, e o formulário continua aberto', async () => {
      setup();
      await load(detail({ classification: 'no_documentary_basis_found', expected_source: 'none' }));
      click('classify');
      instance<'classification'>().classification.set('possibly_undue');
      write('Parece cobrança indevida pelo valor.');
      submit();
      http.expectOne(`${URL}/classification`).flush(
        {
          type: 'https://hermes.sylux.com/errors/no_documentary_basis',
          title: 'Regra de negócio não atendida',
          status: 422,
          detail: 'BR-041: sem base documental não fundamenta possivelmente indevida.',
          errors: [{ field: 'classification', code: 'no_documentary_basis' }],
        },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('BR-041: sem base documental não fundamenta possivelmente indevida.');
      expect(el().querySelector('hx-modal')).not.toBeNull();
      expect(text()).not.toContain('Recarregar o achado');
    });

    it('409 finding_locked: mostra o detail e oferece recarregar', async () => {
      setup();
      await load(detail());
      click('classify');
      instance<'classification'>().classification.set('regular');
      write('Confere com o contrato vigente.');
      submit();
      http.expectOne(`${URL}/classification`).flush(
        { type: 'https://hermes.sylux.com/errors/finding_locked', status: 409, detail: 'O achado já foi aprovado; reabra-o para reclassificar.' },
        { status: 409, statusText: 'Conflict' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('O achado já foi aprovado; reabra-o para reclassificar.');
      const reload = [...el().querySelectorAll('hx-modal button')].find((b) => b.textContent?.includes('Recarregar o achado')) as HTMLButtonElement;
      reload.click();
      fixture.detectChanges();
      let again = http.match(URL);
      for (let attempt = 0; attempt < 20 && again.length === 0; attempt++) {
        await new Promise((resolve) => setTimeout(resolve, 0));
        fixture.detectChanges();
        again = http.match(URL);
      }
      expect(again).toHaveLength(1);
      again[0].flush(detail({ status: 'approved', locks: locks({ classify: locked('O achado já foi aprovado; reabra-o para reclassificar.') }) }));
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(button('classify')?.disabled).toBe(true);
    });
  });

  describe('aprovar, devolver e reabrir', () => {
    const reviewed = (): FindingDetailData => detail({ classification: 'possibly_undue', status: 'reviewed', locks: locks({ approve: free, reject: free, reopen: free }) });

    it('aprovar aceita nota vazia', async () => {
      setup();
      await load(reviewed());
      click('approve');
      submit();
      const post = http.expectOne(`${URL}/approve`);
      expect(post.request.body).toEqual({});
      post.flush(detail({ status: 'approved' }));
      await settle();
      expect(text()).toContain('Aprovado');
    });

    it('devolver e reabrir exigem motivo', async () => {
      setup();
      await load(reviewed());
      click('reject');
      submit();
      http.expectNone((r) => r.method === 'POST');
      write('Falta anexar a fatura do período.');
      submit();
      const reject = http.expectOne(`${URL}/reject`);
      expect(reject.request.body).toEqual({ reason: 'Falta anexar a fatura do período.' });
      reject.flush(reviewed());
      await settle();
      click('reopen');
      write('Nova evidência recebida da adquirente.');
      submit();
      const reopen = http.expectOne(`${URL}/reopen`);
      expect(reopen.request.body).toEqual({ reason: 'Nova evidência recebida da adquirente.' });
      reopen.flush(detail());
      await settle();
    });
  });
});
