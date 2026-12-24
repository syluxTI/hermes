# Termos de Uso do Hermes

**Versão 2026-12-23.** Este texto é a minuta operacional inicial e **ainda não passou por revisão
jurídica**. Enquanto o campo de revisão estiver vazio no painel de documentos legais, trate-o como
descrição técnica fiel do funcionamento do sistema, não como parecer.

## 1. O que é o Hermes

O Hermes é um sistema de gestão, auditoria e conciliação financeira operado pela **LF Gestão
Financeira** em instância única, desenvolvido pela **Sylux Technologies**. Não é um serviço aberto
ao público: o acesso é nominal, concedido pela própria LF a operadores autorizados.

O sistema não movimenta dinheiro. Ele lê, organiza, confere e documenta informação financeira já
existente. Nenhuma funcionalidade do Hermes transfere valores, emite cobrança ou quita obrigação.

## 2. Quem pode usar

O acesso depende de conta nominal criada por um administrador da instância. É vedado:

- compartilhar credenciais, inclusive com colegas da mesma organização;
- usar a conta de outra pessoa, ainda que com autorização verbal dela;
- tentar acessar dados de cliente fora da sua carteira designada;
- contornar, testar ou explorar os controles de permissão e isolamento;
- extrair dados em massa para finalidade alheia ao trabalho contratado.

Cada conta responde pelo que faz. Toda ação relevante fica registrada em trilha de auditoria
imutável, com autor, data, endereço de origem e o conteúdo antes e depois da alteração.

## 3. Autenticação e segundo fator

Papéis com poder administrativo exigem segundo fator (TOTP) de forma obrigatória. Os códigos de
recuperação são exibidos uma única vez, no momento da matrícula, e não podem ser recuperados depois.
A perda dos códigos e do dispositivo exige intervenção de um administrador.

## 4. O que o sistema garante sobre os números

O Hermes foi construído sobre uma regra central: **nenhum número é exibido sem origem
identificável.** Em termos práticos:

- todo valor apresentado aponta para o registro bruto do qual foi extraído, e esse registro é
  imutável;
- o sistema nunca mostra zero no lugar de dado ausente — mostra estado vazio declarado;
- importar o mesmo arquivo duas vezes não duplica lançamento;
- arquivo inválido não entra na base: ele é recusado com o motivo;
- precisão decimal é preservada, nunca arredondada em silêncio.

## 5. O que o sistema não garante

O Hermes **não substitui** parecer contábil, jurídico ou tributário. Em especial:

- achados de auditoria e indícios de cobrança indevida são **apontamentos com evidência anexada**,
  sujeitos a revisão humana, e não declaração de ilegalidade;
- análises tributárias são apoio à decisão e dependem de regras cadastradas com vigência válida;
- a base de regras tributárias nasce vazia: sem regra cadastrada, não há conclusão, por projeto;
- o sistema **não envia contestações**. Quando um achado vira contestação, o envio é feito por uma
  pessoa autorizada, fora do sistema, e o Hermes apenas registra que foi enviado, por quem, por qual
  canal e sob qual protocolo.

## 6. Integrações com plataformas de terceiros

O Hermes pode se conectar a plataformas financeiras externas quando a LF fornecer credenciais
próprias e autorizadas. Sobre isso:

- a conexão só é marcada como ativa depois de um teste real contra o provedor;
- nenhuma operação de escrita em plataforma de terceiro é executada pelo Hermes;
- capacidade não suportada por um provedor aparece como indisponível, com a razão, em vez de
  silenciosamente não funcionar;
- credenciais de provedor são cifradas e nunca retornam em tela, em resposta de API ou em log.

A responsabilidade pela legitimidade do acesso às plataformas é de quem fornece as credenciais.

## 7. Inteligência artificial

O Hermes usa inteligência artificial como camada auxiliar, nunca decisória. As regras são estritas e
estão implementadas no banco de dados, não apenas na aplicação:

- a camada de IA **não tem permissão de escrita em nenhuma tabela financeira** — isso é privilégio de
  banco, verificado por teste automatizado;
- toda saída de IA entra como **proposta revisável**, com origem, evidências, critérios, confiança e
  limitações declaradas, e só vira fato após decisão humana registrada;
- o envio de dados ao provedor depende de consentimento prévio por cliente e por finalidade,
  revogável a qualquer momento;
- toda chamada fica registrada na trilha de auditoria.

Não há decisão automatizada com efeito sobre pessoa no sentido do art. 20 da LGPD.

## 8. Disponibilidade

O Hermes é software em operação, sujeito a manutenção, indisponibilidade e falha. Não há garantia de
disponibilidade contínua neste documento; eventuais compromissos de nível de serviço, se existirem,
constam do contrato firmado entre a LF Gestão Financeira e a Sylux Technologies.

## 9. Retenção e eliminação

Documentos e lançamentos são retidos por prazos determinados pela legislação aplicável — cinco anos
para matéria fiscal e dez anos para matéria contratual, contados por competência do documento e não
pela data de envio. Encerrado o prazo e a finalidade, o expurgo é real e registrado.

## 10. Alteração destes termos

Uma versão publicada nunca é alterada: o texto é selado pelo hash do próprio conteúdo. Mudança
significa **nova versão**, que passa a exigir novo aceite. O aceite anterior permanece registrado,
vinculado exatamente ao texto que estava em tela quando foi dado.

## 11. Contato

Dúvidas sobre estes termos devem ser dirigidas à LF Gestão Financeira, controladora dos dados
tratados nesta instância, pelos canais informados na Política de Privacidade.
