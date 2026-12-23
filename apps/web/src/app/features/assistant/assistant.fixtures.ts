import { PurposeInfo } from './assistant.model';

export const TX = 'transaction:1a2b3c4d-0000-4000-8000-000000000001';

export function validOutput(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    summary: 'A descrição indica uma venda em cartão.',
    origin: {
      description: 'Análise da transação enviada.',
      sources: [TX],
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      prompt_version: 'transaction_classification/v1',
      data_categories: ['descrição da transação'],
    },
    evidence: [{ ref: TX, excerpt: 'VENDA CARTAO', note: 'Descrição da transação.' }],
    criteria: ['Palavras da descrição.'],
    confidence: { level: 'medium', rationale: 'A descrição é curta.' },
    limitations: ['Só a descrição foi analisada.'],
    items: [{ transaction_ref: TX, proposed_kind: 'sale', proposed_category: 'Venda em cartão', rationale: 'Descrição.' }],
    discarded: [{ kind: 'evidence', reason: 'unknown_ref', detail: 'transaction:x' }],
    ...overrides,
  };
}

export function purposeInfo(overrides: Partial<PurposeInfo> = {}): PurposeInfo {
  return {
    key: 'transaction_classification',
    label: 'Classificação de transações',
    description: 'propor o tipo e a categoria de uma transação',
    entity_type: 'transaction',
    entity_label: 'Transação',
    prompt_version: 'transaction_classification/v1',
    data_sent: ['descrição da transação'],
    data_masked: ['CPF e CNPJ'],
    destination: 'A proposta fica registrada para consulta; a transação não é alterada.',
    forward: null,
    forward_permission: null,
    needs_period: false,
    accepts_pages: false,
    consent_term: 'O cliente autoriza…',
    ...overrides,
  };
}
