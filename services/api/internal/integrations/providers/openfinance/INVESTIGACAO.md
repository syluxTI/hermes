# Ficha de investigação — Open Finance Brasil (participação direta)

**Provedor:** Open Finance Brasil — ecossistema regulado pelo Banco Central do Brasil e pelo Conselho Monetário Nacional (não é uma empresa fornecedora; "participação direta" significa o Hermes, ou quem o opera, ser instituição participante)
**Data da consulta:** 2026-12-22
**URL(s) da documentação oficial:**
- Portal: <https://openfinancebrasil.org.br/>
- Área do Desenvolvedor: <https://openfinancebrasil.atlassian.net/wiki/spaces/OF/>
- Resolução Conjunta nº 1/2020 (portal de normas do BCB): <https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=1>
- Resolução Conjunta nº 21/2026: <https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=21>

> **Como ler esta ficha.** Toda afirmação factual traz a referência `[OF-xx]`, que aponta para a URL de origem listada na seção "Fontes" ao final. O que não foi encontrado em fonte oficial aparece como **NÃO CONFIRMADO**; o que vem de conhecimento prévio aparece como "de memória, não verificado nesta consulta". As páginas web foram lidas por ferramenta de consulta que devolve conteúdo resumido; o texto da Resolução Conjunta nº 1/2020 foi lido no PDF compilado do BCB. **Esta ficha não é parecer jurídico.**
>
> **Ressalva sobre a versão da norma.** O PDF compilado lido (`Res_Conj_0001_v7_L.pdf`) incorpora alterações até a Resolução Conjunta nº 10/2024 `[OF-RC1]`. O portal do BCB lista alterações posteriores pelas Resoluções Conjuntas nº 15/2025 e nº 21/2026 `[OF-RC1-api]`. A nº 21 foi lida em separado `[OF-RC21]`; a **nº 15/2025 não foi lida — NÃO CONFIRMADO** o que ela altera. Não existe, entre os documentos lidos, um texto único consolidado até dezembro de 2026.

---

## Resumo crítico para o Hermes (leia primeiro)

1. **Só instituição autorizada pelo Banco Central participa.** A Resolução Conjunta nº 1/2020 trata da implementação do Open Finance "por parte de instituições financeiras, instituições de pagamento e demais instituições autorizadas a funcionar pelo Banco Central do Brasil" (art. 1º) `[OF-RC1]`. A Área do Desenvolvedor repete: para participar é necessário ser instituição autorizada pelo BCB (art. 6º), e **nem o cadastro em sandbox é possível sem essa autorização** `[OF-dir]`.
2. **Receber dados é papel de "instituição receptora de dados", que por definição é "instituição participante"** (art. 2º, IV) `[OF-RC1]`. Uma software house ou consultoria, não sendo instituição autorizada, **não tem como ocupar esse papel**.
3. **O caminho regulado para quem não é autorizado é ser "entidade parceira"** de uma instituição participante ("instituição integradora"), por contrato de parceria (art. 36 e seguintes, com a redação da Resolução Conjunta nº 21/2026) `[OF-RC1]` `[OF-RC21]`. É exatamente o modelo Pluggy/Belvo — ver as fichas desses provedores.
4. **Compatibilidade com a regra do Hermes:** o Open Finance é, por desenho, sem senha compartilhada — a autenticação do cliente ocorre na instituição transmissora/detentora de conta, e a norma manda assegurar que as demais instituições envolvidas "não tenham acesso às credenciais utilizadas pelo cliente para sua identificação e autenticação" (art. 40, § 2º, III) `[OF-RC1]`. O modelo respeita integralmente a regra "sem senha bancária, sem raspagem"; o impedimento é regulatório, não técnico.

---

## 1. Autenticação: tipo, fluxo, escopos, validade do token, renovação

- **Etapas regulatórias:** a solicitação de compartilhamento compreende **consentimento, autenticação e confirmação** (art. 8º) `[OF-RC1]`. O consentimento é obtido pela receptora; autenticação e confirmação ocorrem no ambiente da transmissora/detentora de conta (arts. 10 e 16 a 22) `[OF-RC1]`.
- **Perfil técnico de segurança:** as certificações exigidas referem-se ao perfil **FAPI-BR v2** — para transmissoras/detentoras, "BR-OF Adv. OP w/ Private Key, PAR" e DCR; para receptoras, certificação de *Relying Party* (RP Accounts ou RP Payments) `[OF-cert]`. O certificado cliente autentica o canal **mTLS** e a aplicação via **`private_key_jwt`** `[OF-certpad]`.
- **Certificados digitais:** emitidos por autoridades certificadoras da **ICP-Brasil** (CertiSign, Serasa, Serpro, Soluti, Valid), usados só entre participantes; tipos: servidor, cliente/transporte (cadeia V10), assinatura (cadeia V5, para assinar cargas em JWS) e front-end (EV); RSA 2048 bits, SHA-256 `[OF-certpad]`. O certificado cliente carrega o CNPJ, o **Código de Participante** do Diretório e o **Software Statement ID**; depende do processo de *Software Statement Assertion* no Diretório `[OF-certpad]`.
- **Registro dinâmico de cliente (DCR)** em cada transmissora, a partir do Diretório `[OF-cert]` `[OF-certpad]`.
- **Escopos OAuth, validade de access/refresh token e regras de renovação de token:** **NÃO CONFIRMADO** — as especificações de segurança e de API não foram lidas nesta consulta. (De memória, não verificado nesta consulta: fluxo *authorization code* com PAR, escopos por API como `accounts` e `consent:{id}`, e refresh token atrelado à vigência do consentimento.)
- **Validade do consentimento:** deve ter "prazo de validade compatível com as finalidades" (art. 10, § 1º, III, redação da Resolução Conjunta nº 7/2023) `[OF-RC1]`. O teto de doze meses do texto original de 2020 `[OF-RC1-api]` não consta mais do texto compilado; o § 6º do art. 10 foi revogado `[OF-RC1]`. Alterar a instituição transmissora exige novo consentimento (art. 10, § 2º); alterar finalidade, prazo ou dados exige informar o cliente e obter concordância (art. 10, § 7º) `[OF-RC1]`.
- **Revogação:** a qualquer tempo, por solicitação do cliente, ao menos pelo mesmo canal em que foi concedido (art. 15) `[OF-RC1]`.

## 2. Endpoints relevantes (transações, cobranças, taxas, liquidações, contas)

- As interfaces são **dedicadas e padronizadas** conforme a convenção entre participantes (arts. 23 e 44) `[OF-RC1]`. Cada instituição transmissora expõe as mesmas APIs em seu próprio servidor; os endereços são descobertos no Diretório de Participantes `[OF-certpad]`.
- O escopo normativo inclui dados de cadastro e de transações de clientes (art. 5º, I, alíneas "c" e "d") e o serviço de iniciação de transação de pagamento (art. 5º, II, "a") `[OF-RC1]`.
- As certificações funcionais são exigidas por grupo de API — "Fase 2 (consentimento, contas, cartão, crédito etc.)" e "Fase 3 (pagamentos)" `[OF-cert]`.
- **Caminhos exatos, versões e campos das APIs (contas, saldos, transações, cartões, operações de crédito):** **NÃO CONFIRMADO** — a especificação das APIs não foi lida nesta consulta. (De memória, não verificado: `GET /accounts/v2/accounts`, `/accounts/{accountId}/balances`, `/accounts/{accountId}/transactions` e `/transactions-current`.)
- **Cobranças (boletos emitidos), taxas de adquirência e liquidações de cartão:** não fazem parte do que foi encontrado; ver item 14.

## 3. Webhooks: eventos, assinatura, retentativa, garantias de entrega

- **NÃO CONFIRMADO** para dados cadastrais e transacionais: não foi encontrada, nas páginas lidas, previsão de webhook de novas transações da transmissora para a receptora. O que os agregadores documentam é consulta periódica dentro de limites operacionais mensais (ver fichas Pluggy e Belvo).
- (De memória, não verificado nesta consulta: existem webhooks no ecossistema para eventos de pagamento, não para extrato.)
- Consequência para o Hermes: em participação direta, a detecção de novas transações seria por consulta, não por notificação.

## 4. Permissões e níveis de acesso

**Papéis regulados** (art. 2º) `[OF-RC1]`:
- **Instituição transmissora de dados:** participante que compartilha os dados com a receptora (inc. III).
- **Instituição receptora de dados:** participante que solicita o compartilhamento à transmissora (inc. IV).
- **Instituição detentora de conta:** participante que mantém conta de depósitos à vista, de poupança ou de pagamento pré-paga (inc. V).
- **Instituição iniciadora de transação de pagamento:** participante que presta serviço de iniciação sem deter os fundos (inc. VI).
- **Entidade parceira:** "entidade que celebra contrato de parceria com instituição integradora para a recepção de dados oriundos do Open Finance" (art. 2º, XVII, incluído pela Resolução Conjunta nº 21/2026) `[OF-RC21]`.

**Quem participa** (art. 6º) `[OF-RC1]`:
- Dados — obrigatório: instituições dos segmentos S1 e S2 e instituições (ou conglomerados) com mais de cinco milhões de clientes (desde 1º/1/2025, Resolução Conjunta nº 10/2024); voluntário: as demais instituições do art. 1º, o que pressupõe oferecer interface dedicada **na condição de transmissora** (§ 3º).
- Iniciação de pagamento — obrigatório: participantes obrigatórios do Pix, detentoras de conta de conglomerados com participante obrigatório do Pix e iniciadoras de transação de pagamento.
- As participantes devem registrar-se no repositório de participantes (art. 7º) `[OF-RC1]`.

**Permissões do consentimento:** o consentimento deve discriminar a transmissora e os dados ou serviços compartilhados, podendo estes ser agrupados (arts. 10 e 11) `[OF-RC1]`. A lista de permissões/agrupamentos técnicos: **NÃO CONFIRMADO** (especificação não lida).

**Papéis técnicos no Diretório** (siglas de papel regulatório): **NÃO CONFIRMADO** — a página "Papéis regulatórios" não foi lida `[OF-como]`.

## 5. Limites de requisição e política de 429

- **Base normativa:** a convenção entre participantes define "limites de chamadas de interface por cliente, por instituição, por dia e por assinatura de método" para dados de cadastro e de transações (art. 42, parágrafo único, II, "a") `[OF-RC1]`.
- **Números oficiais do ecossistema: NÃO CONFIRMADO.** O documento oficial de limites operacionais não foi localizado nesta consulta.
- **Indício por fontes secundárias (documentação dos agregadores, não do Open Finance Brasil):** limites **mensais por CPF/CNPJ, por instituição e por recurso** — por exemplo, saldo 420/mês, transações recentes 240/mês, transações de até 365 dias 4/mês (Pluggy) ou 8/mês (Belvo) `[OF-pluggy-lim]` `[OF-belvo-lim]`. A Belvo acrescenta que os limites valem também **por certificado** `[OF-belvo-widget]`. Os números divergem entre os dois agregadores em alguns recursos, o que reforça a necessidade de ler o documento oficial.
- A Pluggy relata dois comportamentos distintos: `423` quando a cota mensal acaba e `429` quando a instituição limita por minuto `[OF-pluggy-lim]`.

## 6. Dados efetivamente acessíveis (campo a campo)

- **Campo a campo: NÃO CONFIRMADO** — o dicionário de dados das APIs não foi lido.
- **O que se pode afirmar por norma:** dados de cadastro e de transações de clientes relativos a contas, cartão e operações de crédito, entre outros (art. 5º, I, "c" e "d") `[OF-RC1]`; grupos funcionais "consentimento, contas, cartão, crédito etc." `[OF-cert]`.
- **O que os agregadores expõem a partir da rede** (indício secundário do que a rede entrega): contas, saldos (disponível, bloqueado, investido automaticamente), transações com tipo de operação e, em parte dos casos, CPF/CNPJ da contraparte, faturas de cartão, operações de crédito, investimentos e dados cadastrais — ver item 6 das fichas Pluggy e Belvo.

## 7. Profundidade do histórico disponível

- **Fonte oficial: NÃO CONFIRMADO.**
- Indício secundário: os dois agregadores trabalham com **12 meses / 365 dias** de transações `[OF-pluggy-lim]` `[OF-belvo-lim]`.

## 8. Dados de taxas: existem? em que granularidade?

- **Dados abertos de produtos e serviços** (tarifas divulgadas pelas instituições) fazem parte do escopo em formato de acesso público (art. 6º, § 1º, I, referindo-se ao art. 5º, I, "a" e "b") `[OF-RC1]`. Granularidade e conteúdo das APIs de dados abertos: **NÃO CONFIRMADO** (especificação não lida).
- **Tarifas efetivamente cobradas do cliente:** aparecem como lançamentos no extrato, classificados por tipo de operação (indício pelas fichas dos agregadores).
- **Taxas de adquirência (MDR), antecipação e tarifas por venda em cartão:** não encontradas no escopo lido — ver item 14.

## 9. Dados bancários: existem? sob que condição?

**Existem**, sob as seguintes condições cumulativas:
1. O solicitante é **instituição participante** (autorizada pelo BCB e registrada no Diretório) `[OF-RC1]` `[OF-dir]`.
2. **Consentimento** prévio do cliente, em linguagem clara, com finalidade determinada, prazo compatível, identificação da transmissora e dos dados; vedado por contrato de adesão, por opção pré-marcada ou de forma presumida (art. 10) `[OF-RC1]`.
3. **Autenticação e confirmação** no ambiente da instituição transmissora (arts. 8º e 16 a 22) `[OF-RC1]`.
4. **Certificações** de segurança e funcionais emitidas e publicadas no Diretório Central antes da produção `[OF-cert]`.
5. Responsabilidade da participante pela confiabilidade, integridade, disponibilidade, segurança e sigilo do compartilhamento (art. 31) e designação de **diretor responsável** (art. 32) `[OF-RC1]`.

## 10. Limitações comerciais (plano mínimo, contrato, parceria)

Não há "plano": há requisitos de entrada.

- **Autorização de funcionamento pelo Banco Central** — pré-requisito absoluto `[OF-dir]`. Tipos de autorização, capital mínimo e prazo do processo de autorização: **NÃO CONFIRMADO** (não pesquisados; exigem assessoria especializada).
- **Adesão à Associação Open Finance:** o processo de entrada envolve chamado no Service Desk com autorização de funcionamento do BCB, estatuto social, ata de eleição e documentos do representante legal, categoria de representação perante a Associação (Instrução Normativa BCB nº 485), e assinatura do **termo de adesão à Associação** e do termo de aceite da plataforma de resolução de disputas `[OF-como]` (página marcada como rascunho pela própria Área do Desenvolvedor).
- **Reciprocidade:** a participação voluntária em dados pressupõe disponibilizar interface dedicada como **transmissora** (art. 6º, § 3º) `[OF-RC1]` — ou seja, não se entra só para receber.
- **Alternativa por parceria (entidade parceira), após a Resolução Conjunta nº 21/2026** `[OF-RC21]`:
  - contrato de parceria com instituição integradora; vedado entre instituições autorizadas, vedado atuar em nome da integradora, vedada nomenclatura com termos característicos do sistema financeiro (art. 36, § 5º);
  - consentimento "de forma expressa e relativamente a cada entidade parceira", dado no ambiente da integradora (art. 36, §§ 8º e 9º), com identificação clara da entidade parceira (art. 38-A, I);
  - capacidade da entidade parceira **atestada por auditor independente registrado na CVM** (art. 37, § 5º), com verificação no mínimo anual (art. 38, XX);
  - vedado compartilhar com terceiros os dados obtidos (art. 38, XIII), substabelecer o contrato (art. 38, XII) e fazer engenharia reversa (art. 38, XVII);
  - tratamento dos dados só pelo tempo necessário à finalidade, com eliminação ao término (art. 36, § 7º);
  - a entidade parceira deve informar ao cliente que não atua em nome da integradora (art. 38, § 2º);
  - instituições com contratos vigentes deviam apresentar ao BCB a relação de entidades parceiras até 1º/12/2026; a adequação segue cronograma a definir pelo BCB (art. 52-A);
  - vigência na data de publicação (DOU de 26/10/2026).

## 11. Necessidade de homologação / certificação

**Sim, extensa** `[OF-cert]`:

| Certificação | Emissor | Quem deve obter |
|---|---|---|
| Segurança FAPI (BR-OF Adv. OP, FAPI-BR v2) | OpenID Foundation | Transmissoras e detentoras de conta |
| Segurança DCR | OpenID Foundation | Transmissoras e detentoras de conta |
| Conformidade funcional (todas as APIs) | Open Finance Brasil | Transmissoras e detentoras |
| FIDO Server | FIDO Alliance | Detentoras com jornada sem redirecionamento |
| **RP Accounts ou RP Payments (FAPI-BR v2)** | OpenID Foundation | **Receptoras de dados** |
| RP Payments | OpenID Foundation | Iniciadoras de pagamento |

- Para entrar em produção, **todas** as certificações devem estar emitidas e publicadas no Diretório Central `[OF-cert]`.
- **Recertificação de segurança obrigatória a cada 12 meses**, além de mudanças de versão ou de infraestrutura `[OF-cert]`.
- Testes funcionais exigem 100% de sucesso no motor hospedado pelo Open Finance Brasil `[OF-cert]`.
- Certificados ICP-Brasil e registro de software no Diretório (item 1) `[OF-certpad]`.
- A página "Certificado de conformidade" do portal institucional devolveu erro de acesso (403) — conteúdo **NÃO CONFIRMADO** `[OF-certportal]`.

## 12. Custos de utilização, quando públicos

- **Chamadas entre participantes:** admite-se ressarcimento de despesas entre participantes (art. 42), com valores e forma de cobrança definidos na convenção; é **vedado** cobrar por chamadas de iniciação de pagamento e por, no mínimo, duas chamadas ao mês por cliente e por assinatura de método para dados de cadastro e **cento e vinte chamadas ao mês por participante e por cliente para dados de transações** (art. 43) `[OF-RC1]`. Os valores cobrados acima dessas franquias: **NÃO CONFIRMADO** (convenção não lida).
- **Certificações OpenID Foundation:** pagas diretamente à fundação, com valores tabelados e preço diferente para membros; a certificação funcional não tem custo `[OF-cert]`. **Valores atuais: NÃO CONFIRMADO** (um guia de 2021, desatualizado, visto apenas em resultado de busca, citava US$ 1.000 — não usar como preço).
- **Rateio/contribuição à Associação Open Finance, custo dos certificados ICP-Brasil, custo de obter e manter autorização do BCB:** **NÃO CONFIRMADO** (não encontrados nas páginas lidas).

## 13. Ambiente de sandbox: existe? como obter?

- **Existe**, mas **só para instituições autorizadas**: "Não é possível efetuar o cadastro em Sandbox sem que a instituição seja uma instituição autorizada pelo BCB" `[OF-dir]`.
- Caminho: confirmar a autorização, enviar comprovante para `cadastro@openfinancebrasil.org.br` / abrir chamado no Service Desk `[OF-dir]` `[OF-como]`.
- Para o Hermes, o único sandbox de Open Finance alcançável hoje é o oferecido pelos agregadores (ver fichas Pluggy e Belvo).

## 14. O que este provedor NÃO fornece (obrigatório)

1. **Acesso a quem não é instituição autorizada pelo BCB** — nem em sandbox `[OF-dir]`.
2. **Liquidações de adquirentes, agenda de recebíveis de cartão, MDR e antecipação** — não encontrados no escopo lido (art. 5º trata de dados de clientes em contas, cartão e crédito) `[OF-RC1]`. Confirmação negativa definitiva exige ler a lista completa de APIs — **NÃO CONFIRMADO** em sentido estrito. (De memória, não verificado: recebíveis de cartão são tratados em outra infraestrutura regulada, as registradoras, fora do Open Finance.)
3. **Boletos emitidos e DDA** — não encontrados no escopo lido; **NÃO CONFIRMADO** em sentido estrito.
4. **Notificação em tempo real de novas transações** — não encontrada (item 3).
5. **Consultas ilimitadas** — há limites operacionais mensais por titular (indício secundário, item 5).
6. **Um ponto único de integração** — cada transmissora é um servidor distinto, com registro dinâmico próprio `[OF-certpad]` `[OF-cert]`; o portal informa 743 instituições e cooperativas cadastradas (dado de junho de 2026) `[OF-quem]`.
7. **Instituições não participantes** — participação em dados é obrigatória só para S1, S2 e instituições acima de cinco milhões de clientes; as demais entram voluntariamente `[OF-RC1]`.
8. **Dispensa de consentimento ou acesso "do lado da empresa" sem o titular** — vedado consentimento presumido ou por adesão (art. 10, § 3º) `[OF-RC1]`.
9. **Suporte comercial, SLA contratual ou painel de gestão** — é infraestrutura regulada, não produto.

---

## Por que uma software house / consultoria provavelmente não acessa diretamente

1. **Não é instituição do art. 1º.** A norma se dirige a instituições financeiras, de pagamento e demais autorizadas pelo BCB `[OF-RC1]`; a Área do Desenvolvedor exige prova da autorização já no cadastro `[OF-dir]`.
2. **O papel de receptora é reservado a participante** (art. 2º, IV) `[OF-RC1]`.
3. **Entrar voluntariamente exige também transmitir** (art. 6º, § 3º) `[OF-RC1]` — uma empresa de software de conciliação não tem contas de clientes para transmitir.
4. **Carga de conformidade:** diretor responsável (art. 32), responsabilidade pelo compartilhamento (art. 31), certificações anuais FAPI/RP, certificados ICP-Brasil, registro no Diretório, adesão à Associação `[OF-RC1]` `[OF-cert]` `[OF-certpad]` `[OF-como]`.
5. **A própria norma oferece o caminho alternativo:** contrato de parceria como entidade parceira de instituição integradora `[OF-RC21]`.

Se obter autorização como instituição de pagamento (por exemplo, na modalidade iniciadora) habilitaria o Hermes a ser receptora de dados, e a que custo e prazo: **NÃO CONFIRMADO** — questão para assessoria regulatória; as fichas dos agregadores mostram que Pluggy e Belvo se declaram autorizadas como iniciadoras de transação de pagamento.

---

## Lista do que ficou NÃO CONFIRMADO

- Conteúdo da Resolução Conjunta nº 15/2025 e texto único consolidado até dezembro de 2026.
- Escopos OAuth, validade e renovação de tokens (especificação de segurança não lida).
- Caminhos, versões e dicionário de dados das APIs (contas, transações, cartões, crédito, dados abertos).
- Existência de webhooks para dados transacionais.
- Documento oficial de limites operacionais (só indícios pelos agregadores, que divergem entre si).
- Profundidade oficial de histórico.
- Lista técnica de permissões e papéis no Diretório.
- Valores atuais das certificações OpenID Foundation; rateio da Associação; custo de certificados ICP-Brasil.
- Valores cobrados entre participantes acima das franquias do art. 43.
- Requisitos, custo e prazo de autorização do BCB; se a licença de iniciadora basta para atuar como receptora.
- Conteúdo das páginas `openfinancebrasil.org.br/criterios-de-participacao/` e `/certificado-de-conformidade/` (erro 403) e da página do BCB sobre Open Finance (conteúdo dinâmico não lido).
- Ausência definitiva de liquidações de cartão, boletos emitidos e DDA no escopo (não foi lida a lista completa de APIs).

---

## Conclusão de viabilidade para o Hermes

**INVIÁVEL como participação direta** nas condições atuais (Hermes operado por software house/consultoria sem autorização do Banco Central).

**CONDICIONADO como entidade parceira**, por meio de instituição integradora (Pluggy, Belvo ou outra participante), que é o caminho previsto na própria regulação.

O que falta:
1. **Assessoria regulatória** (obrigatória antes de qualquer contrato): enquadramento como entidade parceira sob a Resolução Conjunta nº 21/2026; impacto da vedação de repasse de dados a terceiros no modelo de operação do Hermes (consultoria atendendo vários clientes); leitura da Resolução Conjunta nº 15/2025; LGPD.
2. **Contrato de parceria** com instituição integradora, com as cláusulas do art. 38.
3. **Atestado anual de capacidade** por auditor independente registrado na CVM — orçar.
4. **Decisão de negócio** sobre perseguir autorização própria do BCB — só faria sentido em outra escala; hoje, descartar.
5. **Credenciais:** não há credenciais a obter diretamente; viriam do agregador contratado.

## Estado no Hermes

somente investigação; nenhum adaptador implementado; nenhuma credencial disponível; nada foi testado contra o provedor.

---

## Fontes

- `[OF-RC1]` Resolução Conjunta nº 1, de 4/5/2020 — PDF compilado do BCB (com alterações até a Resolução Conjunta nº 10/2024): https://normativos.bcb.gov.br/Lists/Normativos/Attachments/51028/Res_Conj_0001_v7_L.pdf
- `[OF-RC1-api]` Resolução Conjunta nº 1/2020 — portal de normas do BCB (texto original e lista de normas alteradoras): https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=1 (lido via https://www.bcb.gov.br/api/conteudo/app/normativos/exibenormativo?p1=Resolu%C3%A7%C3%A3o%20Conjunta&p2=1)
- `[OF-RC21]` Resolução Conjunta nº 21, de 22/10/2026: https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=21 (lido via https://www.bcb.gov.br/api/conteudo/app/normativos/exibenormativo?p1=Resolu%C3%A7%C3%A3o%20Conjunta&p2=21)
- `[OF-dir]` Área do Desenvolvedor — "02. Registrando uma organização no Diretório": https://openfinancebrasil.atlassian.net/wiki/spaces/OF/pages/134283265/02.+Registrando+uma+organiza+o+no+Diret+rio
- `[OF-como]` Área do Desenvolvedor (rascunho) — "Como participar do Open Finance": https://openfinancebrasil.atlassian.net/wiki/spaces/DraftOF/pages/935919780/Como+participar+do+Open+Finance
- `[OF-cert]` Área do Desenvolvedor — certificação de conformidade: https://openfinancebrasil.atlassian.net/wiki/spaces/OF/pages/155910145
- `[OF-certpad]` Área do Desenvolvedor — "Padrão de Certificados Open Finance Brasil 2.1": https://openfinancebrasil.atlassian.net/wiki/spaces/OF/pages/245694518/PT+Padr+o+de+Certificados+Open+Finance+Brasil+2.1
- `[OF-quem]` Portal — "Quem Participa": https://openfinancebrasil.org.br/quem-participa/
- `[OF-certportal]` Portal — "Certificado de conformidade" (erro 403 na consulta): https://openfinancebrasil.org.br/certificado-de-conformidade/
- Portal — "Critérios de Participação" (erro 403 na consulta): https://openfinancebrasil.org.br/criterios-de-participacao/
- Banco Central — página "Open Finance" (conteúdo dinâmico, não lido): https://www.bcb.gov.br/estabilidadefinanceira/openfinance
- `[OF-pluggy-lim]` Fonte secundária (agregador) — limites operacionais: https://docs.pluggy.ai/en/docs/open-finance/rate-limits.md
- `[OF-belvo-lim]` Fonte secundária (agregador) — limites de recuperação de dados: https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-data-retrieval-limits.md
- `[OF-belvo-widget]` Fonte secundária (agregador): https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-integration-widget.md
