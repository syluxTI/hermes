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
    requestId:
      (typeof body?.request_id === 'string' && body.request_id) || error.headers?.get('X-Request-Id') || null,
  };
}

/** Atalho para o texto de erro de uma tela: `error.set(problemMessage(err))`. */
export function problemMessage(error: unknown): string {
  return problemOf(error).detail;
}
