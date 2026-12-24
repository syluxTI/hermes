# Política de Cookies do Hermes

**Versão 2026-12-23.** Este texto é a minuta operacional inicial e **ainda não passou por revisão
jurídica**. A relação de itens abaixo, porém, é exaustiva e verificável: ela corresponde exatamente ao
que o sistema grava no navegador, e há teste automatizado conferindo que não existe item fora desta
lista.

## 1. O princípio adotado

O Hermes é uma ferramenta de trabalho de acesso nominal, não um site de conteúdo. Ele **não usa
cookies de publicidade, de rede social, de rastreamento entre sites nem de medição de audiência.**
Não há pixel de terceiro, não há *tag manager*, não há analítica externa.

Por isso esta política é curta: há quatro itens, três deles indispensáveis ao funcionamento.

## 2. O que é gravado no seu navegador

| Item | Onde | Categoria | Para que serve | Duração |
|---|---|---|---|---|
| `hermes_refresh` | Cookie | Estritamente necessário | Mantém a sessão autenticada e permite renovar o acesso sem pedir a senha de novo. É `HttpOnly`, `Secure` e `SameSite=Strict`, restrito ao caminho de autenticação — não é legível por JavaScript nem enviado a outro site | Igual ao prazo da sessão configurado na instância |
| `hermes_visitor` | Cookie | Estritamente necessário | Identifica **este navegador** apenas para registrar e recuperar a sua própria manifestação sobre cookies. É um identificador aleatório, sem qualquer dado pessoal embutido | 12 meses |
| `hermes_consent` | Cookie | Estritamente necessário | Guarda a decisão tomada e a versão desta política, para que o aviso não seja exibido de novo a cada acesso | 12 meses |
| `hermes_theme` | Armazenamento local | Preferências | Lembra o tema escolhido (Hermes Ink ou Hermes Paper) entre visitas | Até ser removido pelo usuário |

## 3. Por que três itens não são opcionais

Seria desonesto oferecer uma escolha que não existe.

- Sem `hermes_refresh` **não há sessão**: recusá-lo equivale a não conseguir usar o sistema.
- `hermes_visitor` e `hermes_consent` existem **para cumprir esta própria política**. Sem eles, não há
  como registrar a decisão nem como lembrar dela, e o aviso reapareceria indefinidamente.

Nenhum dos três é usado para perfilamento, medição ou compartilhamento com terceiros. O sistema
registra isso de forma verificável: a coluna que marca a categoria necessária tem restrição de banco
que a mantém sempre verdadeira, justamente para que ninguém possa, no futuro, fingir que ela é
opcional.

## 4. O que é opcional de verdade

Apenas a categoria **Preferências**, hoje composta por um único item (`hermes_theme`).

Recusar preferências tem efeito real e observável: o tema deixa de ser gravado, o sistema passa a
seguir a preferência de cor do seu sistema operacional a cada acesso, e qualquer valor já gravado é
apagado do navegador no momento da recusa. Não é uma caixa decorativa.

## 5. Como manifestar e mudar a decisão

Na primeira visita, um aviso apresenta três caminhos: aceitar tudo, recusar o que é opcional, ou
escolher categoria por categoria. A decisão pode ser alterada a qualquer momento em
**Configurações → Privacidade e cookies**, sem necessidade de apagar nada manualmente.

Cada manifestação é registrada como linha nova em trilha imutável, com a versão desta política, a
data, o endereço de origem e o agente do navegador. Mudar de ideia **não apaga** a decisão anterior:
ela é aposentada e permanece como histórico, que é o que torna o consentimento auditável.

## 6. Bloqueio pelo navegador

Você pode bloquear ou apagar cookies pelas configurações do seu navegador. Bloquear os itens
estritamente necessários impedirá a autenticação. Apagar `hermes_consent` fará o aviso ser exibido
novamente, e a decisão anterior continuará registrada no servidor, vinculada ao identificador de
visitante anterior.

## 7. Alterações

Uma versão publicada nunca é alterada: o texto é selado pelo hash do próprio conteúdo. Se a relação de
itens mudar, haverá nova versão desta política e o aviso será exibido de novo, para que a manifestação
corresponda ao texto vigente.
