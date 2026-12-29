# Política de Privacidade do Hermes

**Versão 2026-12-23.** Este texto é a minuta operacional inicial e **ainda não passou por revisão
jurídica**. Ele descreve com fidelidade técnica o que o sistema faz com os dados; a qualificação
jurídica final depende de revisão por advogado.

## 1. Quem trata os dados

| Papel | Quem | O que faz |
|---|---|---|
| Controladora | **LF Gestão Financeira** | Decide quais dados entram no Hermes e com que finalidade |
| Operadora | **Sylux Technologies** | Desenvolve e mantém o sistema, por conta e ordem da controladora |

O Hermes opera em **instância única** da LF Gestão Financeira. Não há compartilhamento de base entre
organizações distintas: não existe camada de multilocação neste produto.

## 2. Dados tratados

### 2.1 De quem usa o sistema

Nome, endereço de e-mail, senha (armazenada apenas como hash Argon2id, nunca em texto), segredo de
segundo fator (cifrado), papéis e permissões, carteira de clientes designada, sessões ativas,
endereço IP, agente do navegador e horário de cada ação relevante.

### 2.2 De clientes e empresas da carteira

Razão social, nome fantasia, CNPJ (numérico ou alfanumérico), CNAE, regime tributário, endereço,
contatos, contas financeiras (com o número da conta **cifrado**, exibido apenas mascarado),
lançamentos, extratos, taxas, documentos enviados e contratos.

### 2.3 Gerados pelo próprio sistema

Trilha de auditoria imutável, registros brutos de importação, resultados de conciliação, achados de
auditoria, indícios de vazamento de receita, propostas de inteligência artificial e tarefas de fila.

## 3. Bases legais

| Finalidade | Base legal |
|---|---|
| Execução do serviço contratado de gestão e auditoria financeira | Execução de contrato (art. 7º, V) |
| Guarda de documentos fiscais e contábeis | Cumprimento de obrigação legal (art. 7º, II; CTN arts. 173, 174 e 195) |
| Trilha de auditoria, controle de acesso e segurança | Legítimo interesse (art. 7º, IX), com registro mínimo necessário |
| Envio de dados ao provedor de inteligência artificial | Consentimento específico por cliente e finalidade (art. 7º, I), revogável |

## 4. Com quem os dados são compartilhados

Nenhum dado é vendido, cedido para publicidade ou usado para formação de perfil comercial. Há três
operadores subcontratados, cada um com finalidade restrita:

| Operador | Para quê | O que recebe |
|---|---|---|
| **Railway** | Hospedagem da aplicação, do banco e do acervo de documentos | Tudo que o sistema armazena, em repouso na infraestrutura |
| **Anthropic** | Análise assistida por inteligência artificial | Apenas o conteúdo da análise solicitada, apenas com consentimento ativo para aquele cliente e finalidade, e registrado integralmente na trilha |
| **Brevo** | Envio de e-mail transacional | Nome e endereço de e-mail do destinatário e o conteúdo da mensagem. O Hermes não guarda o corpo enviado, apenas o registro de que enviou: modelo, destinatário, resultado e identificador do provedor |

Plataformas financeiras externas (como Conta Azul e Asaas) só são acessadas quando a própria LF
fornece credenciais autorizadas, e o Hermes **apenas lê** delas.

## 5. Segurança aplicada

- senha com **Argon2id**; segredos e números de conta com **AES-256-GCM**;
- segundo fator obrigatório para papéis administrativos;
- isolamento entre carteiras em **duas camadas**: escopo na aplicação e *Row Level Security* no
  PostgreSQL, com a aplicação conectando por papel sem privilégio de superusuário — de modo que a
  política de isolamento realmente se aplique;
- a camada de inteligência artificial **não tem privilégio de escrita em tabela financeira**;
- registro bruto de importação, trilha de auditoria e originais de documento são **imutáveis por
  gatilho e por privilégio de banco**;
- nenhuma credencial aparece em log, em resposta de API ou em tela.

## 6. Retenção e eliminação

| Matéria | Prazo | Marco de contagem |
|---|---|---|
| Fiscal | 5 anos | Primeiro dia do exercício seguinte ao do fato gerador (CTN art. 173) |
| Contratual | 10 anos | Prescrição geral (Código Civil art. 205) |

O prazo é medido **por competência do documento**, não pela data em que ele foi enviado. Encerrado o
prazo e cumprida a finalidade, a eliminação é real e registrada (LGPD arts. 15 e 16). A base legal de
cada prazo está cadastrada no sistema com o texto do dispositivo, a fonte e revalidação automática
semestral.

## 7. Direitos do titular

Nos termos do art. 18 da LGPD, o titular pode pedir confirmação de tratamento, acesso, correção,
anonimização, portabilidade, informação sobre compartilhamento e revogação de consentimento.

Dois esclarecimentos honestos sobre os limites:

1. **Eliminação tem limite legal.** Dado sob guarda fiscal ou contábil obrigatória não é eliminado
   antes do prazo, ainda que solicitado — a obrigação legal prevalece sobre o pedido.
2. **A trilha de auditoria não é editável.** Ela é imutável por construção; corrigir um dado gera um
   novo registro, e o anterior permanece como histórico.

A revogação do consentimento de inteligência artificial é possível **a qualquer momento e sem
depender de o provedor estar disponível** — o caminho de revogação foi deliberadamente separado do
caminho de uso, para que uma falha técnica nunca bloqueie um direito do titular.

## 8. Transferência internacional

Os provedores de hospedagem e de inteligência artificial podem processar dados fora do Brasil. O
provedor de inteligência artificial só recebe dados mediante consentimento específico e ativo.

## 9. Decisões automatizadas

Não há decisão automatizada com efeito jurídico sobre pessoa. Toda saída de inteligência artificial é
proposta revisável e só produz efeito após decisão humana registrada, com justificativa.

## 10. Cookies

O uso de cookies e de armazenamento local está descrito na **Política de Cookies**, que relaciona
cada item, sua finalidade, sua duração e se ele é dispensável.

## 11. Alterações

Uma versão publicada nunca é alterada: o texto é selado pelo hash do próprio conteúdo. Mudança
significa nova versão, com novo aceite, e o aceite anterior permanece registrado com o hash do texto
exato que foi aceito.

## 12. Contato

Pedidos relativos a dados pessoais devem ser dirigidos à LF Gestão Financeira, na condição de
controladora. A Sylux Technologies atende exclusivamente mediante instrução da controladora.
