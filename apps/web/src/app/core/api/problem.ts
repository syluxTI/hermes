import { HttpErrorResponse } from '@angular/common/http';

import { ApiProblem, Problem } from './api.models';

const FIELD_MESSAGES: Readonly<Record<string, string>> = {
  required: 'Campo obrigatório.',
  company_mismatch: 'A conta pertence a outra empresa.',
  currency_mismatch: 'A moeda não é a mesma da conta.',
  out_of_range: 'Valor fora da faixa permitida.',
  inconsistent: 'Valor incoerente com outra configuração.',
  read_only: 'Este item não pode ser alterado.',
  unknown_key: 'Chave desconhecida.',
  invalid_value: 'Valor inválido.',
  invalid_type: 'Tipo de valor inválido.',
  invalid_format: 'Formato inválido.',
  invalid_uuid: 'Identificador inválido.',
  invalid_date: 'Data inválida. Use dia, mês e ano.',
  invalid_datetime: 'Data e hora inválidas.',
  invalid_amount: 'Valor monetário inválido.',
  invalid_currency: 'Moeda inválida.',
  invalid_length: 'Tamanho inválido.',
  invalid_status: 'Situação inválida.',
  invalid_kind: 'Tipo inválido.',
  invalid_direction: 'Sentido inválido.',
  invalid_tax_id: 'CPF ou CNPJ inválido.',
  invalid_cnpj: 'CNPJ inválido.',
  invalid_cpf: 'CPF inválido.',
  invalid_email: 'E-mail inválido.',
  invalid_installment: 'Parcela inválida.',
  too_long: 'Texto longo demais.',
  too_short: 'Texto curto demais.',
  too_many: 'Itens demais.',
  too_large: 'Valor acima do permitido.',
  too_small: 'Valor abaixo do permitido.',
  before_date_from: 'A data final não pode ser anterior à inicial.',
  not_found: 'Registro não encontrado.',
  not_editable_here: 'Este campo não pode ser alterado aqui.',
  already_exists: 'Já existe um registro com este valor.',
  duplicate: 'Valor duplicado.',
  conflict: 'Valor em conflito com um registro existente.',
  unsupported_filter: 'Filtro não suportado.',
  ocr_unconfirmed: 'A leitura por OCR precisa ser confirmada antes da promoção.',
  invalid_cursor: 'Posição de paginação inválida.',
  invalid_decimal: 'Número decimal inválido.',
  not_applicable: 'Este valor não se aplica à unidade escolhida.',
  extraction_not_confirmed: 'A extração ainda não foi confirmada por uma pessoa.',
  outside_contract: 'Fora da vigência do contrato.',
  before_effective_from: 'A data não pode ser anterior ao início da vigência do contrato.',
  before_valid_from: 'O fim da vigência não pode ser anterior ao início.',
  before_contract: 'A data não pode ser anterior ao início do contrato.',
  not_after_current: 'A nova versão deve começar depois do início da versão atual.',
  immutable: 'Este campo não muda entre versões.',
  empty_file: 'O arquivo está vazio.',
  excerpt_not_found: 'O trecho não foi encontrado no texto da página indicada.',
  too_precise: 'Casas decimais demais.',
  unknown_provider: 'Provedor desconhecido.',
  unknown_field: 'Campo desconhecido para este provedor.',
  invalid_reference: 'O registro indicado não pode ser usado aqui.',
  already_linked: 'A conta já está vinculada a outra integração.',
  account_closed: 'Conta encerrada não pode receber lançamentos.',
  before_period_start: 'O fim do período não pode ser anterior ao início.',
  period_too_long: 'O período é longo demais.',
  in_the_future: 'A data não pode ser futura.',
  before_authorization: 'A data não pode ser anterior à autorização.',
  proof_required: 'Sem comprovação não há valor recuperado: informe o crédito identificado ou o documento.',
  duplicated: 'O mesmo registro foi informado mais de uma vez.',
  many_to_many: 'Não é possível associar vários registros a vários.',
  direction_mismatch: 'Os registros têm sentidos diferentes (entrada e saída).',
  outdated_term: 'A versão do termo mudou. Recarregue a tela e leia o termo vigente.',
};

/** Traduz o código de erro de campo da API. Código desconhecido é exibido como veio, sem inventar causa. */
export function fieldMessage(code: string): string {
  return FIELD_MESSAGES[code] ?? `Valor recusado (${code}).`;
}

function defaults(status: number): { title: string; detail: string } {
  if (status === 0) {
    return { title: 'Sem conexão', detail: 'Não foi possível falar com o servidor. Verifique a conexão e tente de novo.' };
  }
  if (status === 400) {
    return { title: 'Requisição inválida', detail: 'O servidor não aceitou os dados enviados.' };
  }
  if (status === 401) {
    return { title: 'Sessão expirada', detail: 'Sua sessão terminou. Entre novamente.' };
  }
  if (status === 403) {
    return { title: 'Sem permissão', detail: 'Seu papel não tem permissão para esta ação.' };
  }
  if (status === 404) {
    return { title: 'Não encontrado', detail: 'O registro não existe ou está fora do seu escopo.' };
  }
  if (status === 409) {
    return { title: 'Conflito', detail: 'O estado atual do registro não permite esta ação. Recarregue e tente de novo.' };
  }
  if (status === 413) {
    return { title: 'Arquivo grande demais', detail: 'O envio excede o tamanho aceito pelo servidor.' };
  }
  if (status === 422) {
    return { title: 'Dados inválidos', detail: 'Revise os campos destacados.' };
  }
  if (status === 429) {
    return { title: 'Muitas requisições', detail: 'Limite de requisições atingido. Aguarde um instante e tente de novo.' };
  }
  if (status >= 500) {
    return { title: 'Falha no servidor', detail: 'O servidor falhou ao processar. Tente de novo; se persistir, consulte os logs.' };
  }
  return { title: 'Falha na requisição', detail: 'A requisição não pôde ser concluída.' };
}

function codeOf(type: unknown): string | null {
  if (typeof type !== 'string') {
    return null;
  }
  const parts = type.split('/');
  const last = parts[parts.length - 1].trim();
  return last === '' ? null : last;
}

function isProblem(body: unknown): body is Partial<Problem> {
  return typeof body === 'object' && body !== null && !(body instanceof Blob) && !(body instanceof ArrayBuffer);
}

/**
 * Converte qualquer erro de `HttpClient` em um `ApiProblem` exibível, em português.
 * Prefere sempre o `detail` (e o `title`) que o backend mandou; os textos padrão só cobrem a ausência.
 */
export function problemOf(error: unknown): ApiProblem {
  if (!(error instanceof HttpErrorResponse)) {
    return {
      status: 0,
      title: 'Erro inesperado',
      detail: 'Ocorreu um erro inesperado na interface.',
      fields: {},
      codes: [],
      code: null,
      requestId: null,
    };
  }

  const fallback = defaults(error.status);
  const body = isProblem(error.error) ? error.error : null;
  const fields: Record<string, string> = {};
  const codes: string[] = [];

  for (const item of Array.isArray(body?.errors) ? body.errors : []) {
    if (typeof item?.code !== 'string') {
      continue;
    }
    codes.push(item.code);
    if (typeof item.field === 'string' && item.field !== '' && !(item.field in fields)) {
      fields[item.field] = fieldMessage(item.code);
    }
  }

  const detail = typeof body?.detail === 'string' && body.detail.trim() !== '' ? body.detail : null;
  const title = typeof body?.title === 'string' && body.title.trim() !== '' ? body.title : null;

  return {
    status: error.status,
    title: error.status === 0 ? fallback.title : (title ?? fallback.title),
    detail: detail ?? fallback.detail,
    fields,
    codes,
    code: codeOf(body?.type),
    requestId:
      (typeof body?.request_id === 'string' && body.request_id) || error.headers?.get('X-Request-Id') || null,
  };
}

/** Atalho para o texto de erro de uma tela: `error.set(problemMessage(err))`. */
export function problemMessage(error: unknown): string {
  return problemOf(error).detail;
}
