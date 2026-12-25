# Runbook · RPO e RTO do Hermes

Este documento existe porque o checklist de go-live ([`go-live.md`](go-live.md)) tinha um item aberto
— "RPO e RTO definidos com a Sylux e registrados" — e sem número não dá para dimensionar backup.
Ele traz, nesta ordem: o que as normas exigem e o que elas deliberadamente **não** dizem; a prática de
mercado, com fonte; a recomendação para o Hermes separada por classe de dado, com o impacto real de
perder cada uma; o custo de cada nível de proteção; e o confronto com o que a plataforma consegue
hoje, medido em 24/12/2026.

**Três avisos de honestidade, que valem para o documento inteiro.**

1. Onde está escrito **norma**, há dispositivo citado e link. Onde está escrito **prática de
   mercado**, há fonte de fornecedor ou de entidade setorial, e isso não é norma. Onde está escrito
   **opinião**, é julgamento deste documento, aberto a ser derrubado por quem decide.
2. **Nenhum número de RPO/RTO vem de norma.** Nenhuma das normas abaixo prescreve valor: todas
   mandam a organização derivar os seus da análise de impacto. Quem quiser um número com selo de
   norma não vai encontrar — nem aqui, nem na ISO.
3. Os valores recomendados na seção 5 são **proposta**, não decisão. A decisão é da Sylux com a LF
   Gestão Financeira, e deve ser registrada no item correspondente de [`go-live.md`](go-live.md).

---

## 1. O que RPO e RTO querem dizer

As duas definições mais citadas do setor são as do NIST, e são elas que este documento usa.

| Termo | Definição | Fonte |
|---|---|---|
| **RPO** (*recovery point objective*) | "The point in time to which data must be recovered after an outage." | [NIST, glossário, verbete *Recovery Point Objective*](https://csrc.nist.gov/glossary/term/recovery_point_objective), que remete a [NIST SP 800-34 Rev. 1](https://nvlpubs.nist.gov/nistpubs/Legacy/SP/nistspecialpublication800-34r1.pdf) |
| **RTO** (*recovery time objective*) | "The overall length of time an information system's components can be in the recovery phase before negatively impacting the organization's mission or mission/business processes." | [NIST, glossário, verbete *Recovery Time Objective*](https://csrc.nist.gov/glossary/term/recovery_time_objective), mesma publicação de origem |

Em português chão: **RPO é quanto de dado se aceita perder** (mede-se em tempo, para trás, a partir
da falha) e **RTO é quanto tempo se aceita ficar sem o sistema** (mede-se para a frente, a partir da
falha). São independentes: dá para ter RPO de segundos e RTO de um dia, e o contrário também.

Há um terceiro número, menos usado e mais importante do que parece: o **MTD** (*maximum tolerable
downtime*), o tempo total de indisponibilidade que a direção aceita, contando todos os impactos. O
RTO tem de ser **menor** que o MTD, porque depois que o sistema volta ainda há trabalho represado a
recuperar. A formulação é do mesmo NIST SP 800-34 Rev. 1. A AWS diz a mesma coisa com outras
palavras ao definir RTO como "the maximum acceptable delay between the interruption of service and
restoration of service" e RPO como "the maximum acceptable time after the last data recovery point"
([AWS Well-Architected, REL13-BP01](https://docs.aws.amazon.com/wellarchitected/latest/reliability-pillar/rel_planning_for_recovery_objective_defined_recovery.html)).

---

## 2. O que a norma exige — e o que ela não diz

### 2.1 Normas de continuidade

| Fonte | Natureza | O que exige | O que **não** diz |
|---|---|---|---|
| [ISO 22301:2019](https://www.iso.org/standard/75106.html) — *Security and resilience — Business continuity management systems — Requirements* | Norma certificável | Que a organização faça análise de impacto no negócio e, a partir dela, defina prazos priorizados para retomar cada atividade; e que exercite e avalie a capacidade de cumpri-los | **Nenhum valor.** O RTO sai da análise de impacto, não da norma. Segundo leituras secundárias da norma, o requisito de prazos priorizados está na cláusula 8.2.2 (análise de impacto) e o de exercício e avaliação nas cláusulas 8.5 e 8.6 — a numeração vem de fonte secundária ([RIGCERT](https://rigcert.education/resources/business-impact-analysis-bia-iso-22301), [GRCIDE](https://grcide.com/playbooks/bcm-under-iso-22301)), porque o texto da norma é pago e não foi consultado aqui |
| [ISO/IEC 27031:2025](https://www.iso.org/standard/27031) — *Cybersecurity — Information and communication technology readiness for business continuity*, 2ª edição, maio/2025, substitui a de 2011 | Norma de diretrizes (não certificável) | Como traduzir os objetivos de continuidade do negócio em prontidão de TIC: o RTO/RPO **técnico** é derivado do RTO/RPO **do negócio**, nunca o contrário | Também nenhum valor |
| [NIST SP 800-34 Rev. 1](https://nvlpubs.nist.gov/nistpubs/Legacy/SP/nistspecialpublication800-34r1.pdf) — *Contingency Planning Guide for Federal Information Systems* | Guia (obrigatório só para órgãos federais dos EUA) | Define MTD, RTO e RPO; manda derivá-los da análise de impacto e escolher a estratégia de recuperação pelo ponto de equilíbrio entre o custo da capacidade de recuperação e o custo da interrupção | Nenhum valor. É um método, não uma tabela |

**A consequência prática é desconfortável e precisa ser dita:** quem exigir "o RPO que a norma
manda" está pedindo algo que não existe. A norma manda **ter** um RPO justificado, testado e
revisado. É isso que este documento entrega.

### 2.2 Marco regulatório brasileiro

O Hermes **não é instituição financeira regulada** — é um sistema de gestão e auditoria usado pela LF
Gestão Financeira. A regulação do Banco Central não se aplica a ele. Entra aqui como **referência
orientadora**, porque descreve o padrão de cuidado que o setor financeiro brasileiro considera
mínimo, e porque um cliente auditado pode perguntar.

| Fonte | Natureza | O que diz |
|---|---|---|
| [Resolução CMN nº 4.557/2017, art. 20](https://normativos.bcb.gov.br/Lists/Normativos/Attachments/50344/Res_4557_v1_O.pdf) (gestão integrada de riscos) | Norma, inaplicável ao Hermes | Exige, na seção de continuidade de negócios: processo de análise de impacto com identificação dos processos críticos (inciso I); estratégias para assegurar a continuidade (II); **"planos de continuidade de negócios que estabeleçam procedimentos e prazos estimados para reinício e recuperação das atividades em caso de interrupção dos processos críticos"** (III); e testes e revisões com periodicidade adequada (IV). O § 1º manda considerar serviços de terceiros relevantes; o § 2º manda levar o resultado dos testes ao relatório gerencial. Transcrição dos incisos conferida em [versão consolidada secundária](https://www.normasbrasil.com.br/norma/?id=427747) |
| [Resolução CMN nº 4.893/2021](https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20CMN&numero=4893) (segurança cibernética e contratação de nuvem) | Norma, inaplicável ao Hermes | Exige que a política de segurança cibernética trate de cópias de segurança e de recuperação de dados, e que a contratação de processamento e armazenamento em nuvem preveja alternativas para a continuidade do negócio em caso de interrupção ou extinção do contrato com o prestador. O texto oficial não abriu por fetch automatizado; o conteúdo acima está resumido de fontes secundárias ([Global Suite](https://www.globalsuitesolutions.com/pt/resolucao-cmn-4893-5274-seguranca-cibernetica/), [Baptista Luz](https://baptistaluz.com.br/institucional/bacen-servicos-computacao-nuvem)) e **não foi conferido contra a fonte primária** |
| [BCBS, *Principles for Operational Resilience* (mar/2021)](https://www.bis.org/publications/202103-guidelines-revisions-principles-sound-management-operational-risk.pdf) | Princípios internacionais, não vinculantes aqui | Introduz a "tolerância à disrupção": o nível de interrupção que a instituição aceita para cada **operação crítica**, sob cenários severos mas plausíveis, aprovado pelo conselho. É a mesma ideia de MTD, aplicada por operação e não por sistema |

**Leitura honesta dessas três fontes:** nenhuma dá número; todas dão **método** e todas convergem no
mesmo ponto — o alvo é por processo crítico, aprovado por quem responde pelo negócio, e **testado**.
Essa convergência é o argumento mais forte para separar o alvo do Hermes por classe de dado, como a
seção 5 faz.

### 2.3 Retenção não é RPO

Vale separar, porque confunde: a retenção legal do Hermes já está definida e versionada — 5 anos
fiscal (CTN arts. 173 e 174) e 10 anos contratual (CC art. 205), medidos por competência do
documento, conforme ADR-013 em `ARCHITECTURE.md`. **Retenção diz por quanto tempo o dado precisa
continuar existindo; RPO diz quanto do dado recente se aceita perder.** Um sistema pode ter 10 anos
de retenção e RPO de 24 h: guarda tudo por uma década e perde o último dia. É exatamente a situação
em que o Hermes está hoje, com o agravante de que não há nem o backup que garantiria o dia.

---

## 3. Prática de mercado, por classe de sistema

Aqui não há norma: há fornecedor publicando o que o seu produto alcança, e entidade pública
publicando mínimos. Tratado como prática, não como exigência.

### 3.1 O mínimo de higiene: 3-2-1

A [CISA](https://www.cisa.gov/audiences/small-and-medium-businesses/secure-your-business/back-up-business-data)
(agência de cibersegurança do governo dos EUA) publica como orientação a regra 3-2-1: "3 copies of
important files, 2 different types of storage media (like a hard drive and the cloud), 1 copy stored
off-site". E, sobre teste: "Test backup procedure to make sure your team can rapidly restore data
both fully and partially, and to ensure you can roll back data at least seven days if needed".

Dois pontos desta fonte importam para o Hermes:

- **"1 copy stored off-site"** condena, sozinho, a ideia de deixar o backup dentro do mesmo projeto
  Railway. ADR-008 decidiu "toda a infraestrutura na Railway"; um backup no mesmo projeto não
  protege contra a perda do projeto ou da conta.
- **"roll back at least seven days"** é um piso de janela de restauração, não de RPO. Backup de
  ontem só não basta: é preciso poder voltar a uma semana atrás, porque corrupção lógica e
  apagamento indevido costumam ser descobertos dias depois.

### 3.2 Escalonamento por criticidade

A prática consolidada é escalonar por criticidade em vez de dar um alvo único. A
[AWS Well-Architected, REL13-BP01](https://docs.aws.amazon.com/wellarchitected/latest/reliability-pillar/rel_planning_for_recovery_objective_defined_recovery.html)
manda montar uma matriz com faixas de criticidade ("critical, high, medium, and low") e, para cada
faixa, um RTO e um RPO; e lista como **antipadrões** exatamente os erros que este documento tenta
evitar:

- "You select arbitrary recovery objectives."
- "You select unrealistic recovery objectives, such as zero time to recover or zero data loss, which
  may not be achievable for your workload configuration."
- "You select recovery objectives that are more stringent than actual business objectives. This
  forces recovery implementations that are costlier and more complicated than what the workload
  needs."

A mesma página faz a pergunta que vale ouro para o Hermes: *"Can lost data be recreated from other
sources (also known as derived data)? If so, also consider the RPOs of all source data used to
recreate the workload data."* É essa pergunta que separa, no Hermes, o que é caro de perder do que é
só trabalhoso de refazer.

### 3.3 Quatro estratégias, quatro ordens de grandeza

O whitepaper
[*Disaster Recovery of Workloads on AWS*](https://docs.aws.amazon.com/whitepapers/latest/disaster-recovery-workloads-on-aws/disaster-recovery-options-in-the-cloud.html)
organiza as estratégias em quatro, "ranging from the low cost and low complexity of making backups to
more complex strategies using multiple active Regions":

| Estratégia | O que é | O que o texto afirma sobre recuperação |
|---|---|---|
| *Backup and restore* | cópias periódicas, infraestrutura recriada na hora | "How often you run your backup will determine your achievable recovery point (which should align to meet your RPO)" — ou seja, o RPO **é** o intervalo entre cópias |
| *Pilot light* | dado replicado continuamente, infraestrutura mínima desligada | "continuous data replication to live databases and data stores in the DR region is the best approach for low RPO" |
| *Warm standby* | cópia reduzida porém funcional, sempre no ar | "decreases the time to recovery because your workload is always-on in another Region" |
| *Multi-site active/active* | tráfego atendido em mais de uma região | "can reduce your recovery time to near zero for most disasters", mas "is the most complex and costly approach" |

**Ressalva de honestidade:** as faixas numéricas que circulam associadas a essas quatro estratégias
(horas / dezenas de minutos / minutos / quase zero) estão na figura 6 do whitepaper, que é imagem e
**não foi lida** — o texto acima é o que está escrito em prosa na página. Quem quiser os números
precisa abrir a figura.

E uma ressalva que a própria AWS faz e que vale repetir, porque é contraintuitiva: nem a replicação
contínua nem o *multi-site* protegem contra corrupção ou apagamento — "recovery times for a data
disaster involving data corruption, deletion, or obfuscation will always be greater than zero".
Contra erro humano e contra apagamento malicioso, só backup pontual serve. Replicação copia o
apagamento junto, na velocidade da replicação.

### 3.4 Banco transacional e acervo documental imutável são problemas diferentes

Este é o ponto que o produto pediu para destacar, e é onde a maior parte dos planos de backup erra
por tratar os dois como um só.

**Banco transacional.** Tem *estado*: cada linha é a versão atual de um fato que muda. Restaurar é
reconstruir um instante coerente. Daí decorre quase tudo: o despejo precisa ser consistente (no
Hermes, `pg_dump` dentro de uma transação `REPEATABLE READ` com instantâneo exportado); o RPO
depende da frequência de cópia ou do arquivamento contínuo de WAL; e existe conflito real entre o
estado antigo e o novo — restaurar por cima é perder o que veio depois, e por isso
`infra/backup/restore.sh` recusa restaurar em banco existente.

**Acervo documental imutável e endereçado por conteúdo.** Não tem estado: tem *conjunto*. No Hermes o
nome de cada objeto **é** o SHA-256 do seu conteúdo (ADR-010 e ADR-016), um objeto gravado nunca é
reescrito, e a leitura reconfere o hash antes de devolver o arquivo. Cinco consequências mudam o
cálculo:

1. **Não há instante a capturar.** Não existe "acervo inconsistente": qualquer subconjunto de objetos
   é válido. Não é preciso parar escrita nem tirar instantâneo para copiar.
2. **O RPO do acervo não mede perda de trabalho — mede janela de exposição.** Objeto já copiado está
   seguro para sempre, porque nunca muda. O intervalo entre cópias determina apenas *quantos
   documentos novos existem em uma cópia só* num dado momento. É uma grandeza diferente, e mais
   benigna, do que "quanto de dado se perde".
3. **O incremental é exato e barato.** Como a identidade é o hash, saber o que já foi copiado é
   comparação de conjunto, não heurística de data de modificação. Medido no ensaio D
   ([`backup-restore.md`](backup-restore.md#ensaio-d--acervo-em-diretório-volume-massa-grande-em-linux)):
   300 arquivos novos sobre 2 011 existentes geraram pacote de 8,0 MB em vez de 58 MB, em 0,4 s.
4. **"Restaurado" é fato verificável, não crença.** Qualquer um recalcula os hashes e compara. Isso
   encurta o RTO de verdade: a conferência custa ≈ 4,5 ms por arquivo em Linux (ensaios D e E), é
   linear e é paralelizável.
5. **O RTO que importa é o de um documento, não o do acervo.** Numa contestação, o que se pede é *um*
   original. Recuperar um objeto de um pacote é localizar um hash e copiar um arquivo — segundos.
   Restaurar o acervo inteiro é outro problema, e só acontece em perda total.

**A contrapartida, que ADR-016 registra e não se deve esquecer:** desde que o acervo saiu do volume
para o bucket, banco e acervo têm **pontos de recuperação independentes**. Isso não é detalhe de
implementação, é requisito de procedimento — e o sentido do desalinhamento importa. Banco de ontem
com acervo de hoje deixa originais órfãos, o que é inofensivo. Banco de hoje com acervo de ontem
deixa **referências apontando para originais que não existem**, e é esse o caso que machuca.
Assimetria com consequência direta: na dúvida, o acervo deve estar **à frente** do banco, nunca atrás.

---

## 4. O que perder cada classe custa, neste produto

Antes dos números, o impacto. A pergunta do REL13-BP01 — o dado perdido pode ser recriado de outra
fonte? — respondida caso a caso.

| O que se perde | Dá para refazer? | Como, e a que custo |
|---|---|---|
| Uma importação de extrato | **Sim** | O arquivo está em duas mãos: no acervo, sob o prefixo `operational/` (`cmd/api/main.go:131` e `cmd/worker/main.go:82`), e com o cliente, que o enviou. Reimportar é trabalho de operador, não perda de informação |
| Achados de auditoria, conciliações, cálculo de taxa | **Sim** | São determinísticos por decisão de arquitetura (ADR-007): mesma entrada, mesma saída. Reprocessa |
| Renderizações de página e resultado de OCR | **Sim** | Recomputáveis a partir do original (ADR-010), ao custo de CPU do worker |
| Fila de tarefas e cache no Redis | **Sim** | Os handlers são idempotentes e a sincronização de integração retoma do cursor gravado ([`backup-restore.md`](backup-restore.md#restauração-de-verdade-passo-a-passo)) |
| **Confirmação humana de importação** (R-05: nenhum valor de OCR entra no núcleo financeiro sem revisão) | **Não** | É julgamento de pessoa. Refazer significa pedir a um operador que revise de novo tudo o que ele já revisou, sem saber exatamente o quê |
| **Contestações abertas, eventos de contestação, decisões registradas** | **Não** | `dispute_events` é append-only; são atos, não derivados |
| **Trilha de auditoria** (`activity_logs`, `*_history`, `encryption_key_rotations`) | **Não, de jeito nenhum** | Quem fez, de qual IP, com qual `request_id`, em que instante, com qual estado antes e depois. Não há como recomputar. Perder é perder **a prova**, que é o produto |
| **Original de documento** | **Não** | Se o objeto sumiu do bucket e não há cópia, acabou. O banco guarda só o endereço (o SHA-256) e os metadados: a referência passa a apontar para o vazio |
| Chave de criptografia (`HERMES_ENCRYPTION_KEY`) | **Não** | Fora de escopo de RPO: não está no backup, por decisão. Sem ela, banco restaurado não decifra segredo de MFA, credencial de integração nem número de conta. Mora em cofre |

**A conclusão que esta tabela impõe, e é opinião deste documento:** o argumento para RPO curto no
Hermes **não é** a transação financeira — essa é recomputável. É a **trilha de auditoria** e a
**decisão humana registrada**. Um sistema de auditoria que perde seis horas de trilha não perdeu seis
horas de trabalho: perdeu a capacidade de provar seis horas de trabalho. Em um produto cuja entrega é
exatamente a prova, isso é dano desproporcional ao volume de bytes.

E, do outro lado, o argumento para RPO curto **do acervo** é diferente em natureza: não é perda de
trabalho nem de prova recente, é **irrecuperabilidade**. É a única classe em que a perda é definitiva
e nenhuma quantidade de reprocessamento resolve.

---

## 5. Recomendação de RPO e RTO por classe de dado

Proposta para `production`. Ambiente `development` fica deliberadamente sem alvo, e `staging` com
alvo frouxo, porque dado reproduzível não merece gasto de proteção.

| # | Classe de dado | Onde mora | **RPO** | **RTO** | MTD sugerido |
|---|---|---|---|---|---|
| a | **Banco transacional** (movimentações, taxas, contratos, importações, achados, contestações) | PostgreSQL `Postgres-hM4y` | **15 min** | **4 h** | 8 h |
| b | **Acervo de documentos originais** | bucket `files-production`, prefixo `documents/` | **0 de perda tolerada** em objeto com duas cópias; **24 h** de janela máxima em cópia única | **1 h** para um documento específico; **24 h** para o acervo inteiro | 72 h para o acervo inteiro |
| c | **Trilha de auditoria** (`activity_logs`, `dispute_events`, `*_history`, `encryption_key_rotations`) | mesmo PostgreSQL da classe (a) | **15 min**, herdado de (a) — e é esta classe que justifica o número | **8 h** | 24 h |
| d | Acervo operacional (arquivos importados, relatórios gerados) | bucket, prefixo `operational/` | 24 h | 24 h | 72 h |
| e | Fila, cache e derivados | Redis `Redis-yqJz`; renderizações e OCR no acervo | 24 h (recomputável) | sobe junto com a aplicação | — |

### Por que 15 min, e não 5 min nem 24 h, no banco

- **24 h é inaceitável** não pelas transações — essas se reimportam — e sim por (c). Um dia de trilha
  de auditoria perdido é um dia de prova perdido, e a prova é o produto.
- **5 min seria arbitrário.** O arquivamento contínuo de WAL não entrega "zero": entrega "o último
  segmento fechado". O limite residual real depende do fechamento de segmento e do `archive_timeout`
  efetivo da imagem da Railway, que **não foi medido** — medi-lo exige ligar o PITR. Prometer 5 min
  antes de medir seria exatamente o antipadrão que a AWS lista ("unrealistic recovery objectives").
- **15 min é alvo que o mecanismo bate com folga e que dá para verificar.** Com WAL contínuo, o ponto
  recuperável fica tipicamente a segundos ou poucos minutos de agora; 15 min é a promessa conservadora
  que sobra margem para um engasgo de rede até o bucket de arquivamento. Depois de ligado, o número
  deve ser medido e, se couber, apertado — com a medição registrada em
  [`backup-restore.md`](backup-restore.md).

### Por que o RPO do acervo é escrito em duas partes

Porque a grandeza é outra, pelos motivos da seção 3.4. "RPO de 24 h" para um acervo imutável não
significa "perde-se até um dia de documentos": significa "existe, no máximo, um dia de documentos
vivendo em cópia única". A meta que de fato importa é **zero perda de objeto já replicado**, e ela é
alcançável porque objeto imutável, uma vez copiado e conferido pelo próprio hash, não precisa ser
copiado de novo nunca mais.

Há um agravante específico da plataforma que torna esse alvo obrigatório, e não opcional: o bucket da
Railway **não tem versionamento nem *object lock***, e a própria Railway afirma que "Railway doesn't
currently offer automatic backups or snapshots for buckets"
([documentação de *Storage Buckets*](https://docs.railway.com/storage-buckets)). Logo, um `DELETE`
indevido num objeto do acervo é **irreversível** se não houver pacote. A durabilidade do provedor
protege contra falha de disco; não protege contra apagamento. ADR-014 já dizia isso; a medição de
hoje confirma.

### Por que o RTO da trilha é mais frouxo que o do banco

Porque trilha de auditoria é **consultada**, não operada. Ficar 8 h sem conseguir listar
`activity_logs` atrasa uma investigação; não impede o negócio. O que não se admite é **perder**. RPO
apertado, RTO folgado — e é por isso que faz sentido listá-la como classe própria mesmo compartilhando
o banco com (a): o alvo de tempo é diferente, ainda que o de ponto seja o mesmo.

### Por que não existe RPO independente para a trilha

Esta é uma limitação estrutural que vale registrar: a trilha mora **nas mesmas tabelas do mesmo
banco** que tudo o mais. Não há ponto de recuperação próprio para ela, e não há como lhe dar um sem
exportá-la para fora do PostgreSQL — o que seria subsistema novo, está fora de escopo, e tem o seu
próprio custo de integridade (uma cópia da trilha que diverge da original é pior do que não ter
cópia). Enquanto for assim, **o RPO da prova é o RPO do banco**, e qualquer afrouxamento no banco
afrouxa a prova junto.

---

## 6. O que cada nível de proteção custa

Preços da Railway, da documentação pública, em 24/12/2026:
volume **$0,15/GB-mês**, egresso de rede **$0,05/GB**, assinatura Pro **$20/mês**
([planos e preços](https://docs.railway.com/pricing/plans)); bucket **$0,015/GB-mês**, com operações
de API e egresso do bucket gratuitos e ilimitados
([*Storage Buckets*](https://docs.railway.com/storage-buckets)).

### 6.1 Banco

| Nível | RPO alcançado | RTO alcançado | Como | Custo adicional | Complexidade |
|---|---|---|---|---|---|
| **0 — o de hoje** | indefinido: não há backup nenhum | indefinido | nada | $0 | nenhuma |
| **1 — agenda de backup de volume** | até 24 h (diária), com janelas de 6 / 27 / 89 dias conforme a agenda | minutos a horas: restauração é cópia de volume, em lugar ou em serviço novo | `railway postgres pitr schedule set --daily --weekly --monthly` | só o incremental das cópias, a $0,15/GB-mês; com o banco de produção em **0,0 GB** hoje, é ruído | **nenhuma**: é um comando |
| **2 — PITR (WAL contínuo)** | segundos a poucos minutos, em qualquer instante dentro da janela de ≈ 4 semanas | o de provisionar um serviço novo e reproduzir o WAL: **não medido** | `railway postgres pitr enable` | bucket de arquivamento a $0,015/GB-mês + egresso de $0,05/GB do WAL comprimido (zstd) | **baixa**, com três amarras: a imagem tem de ficar em tag maior (`postgres-ssl:18`, nunca `:18.3`); a restauração cria serviço irmão e a virada é manual; a credencial do bucket de arquivamento é de leitura **e escrita**, sem variante só-leitura |
| **3 — cópia lógica para fora da Railway** | igual ao nível escolhido acima, **mais** resistência à perda do projeto ou da conta | 4 a 12 h: servidor novo, papéis, restauração, conferência | `infra/backup/backup.sh` em modo `direct`, com destino externo e cifragem | egresso + armazenamento externo | **média a alta**: exige cliente PostgreSQL ≥ 18, credencial, destino, cifragem e retenção |
| **4 — alta disponibilidade** | ≈ 0 para falha de nó | minutos, por eleição de líder | `railway postgres ha convert` | 2 a 3 vezes o custo do banco | **alta** — e **não é backup**: HA replica o `DROP TABLE` junto, no mesmo segundo |

Os níveis 1 e 2 moram **dentro** do mesmo projeto Railway que o banco. Protegem contra falha do
banco, contra migração ruim e contra erro humano. **Não** protegem contra perda do projeto ou da
conta, e é por isso que a regra 3-2-1 da CISA pede o nível 3.

### 6.2 Acervo

| Nível | RPO alcançado | Como | Custo adicional | Complexidade |
|---|---|---|---|---|
| **0 — o de hoje** | indefinido: nenhum pacote é gerado em lugar nenhum | nada | $0 | nenhuma |
| **1 — pacote periódico em bucket de outro ambiente** | 24 h de janela em cópia única | serviço de cron rodando `documents-bucket-mirror.sh pull` → `documents-backup.sh --base auto` → `push` para o bucket de outro ambiente | segunda cópia a $0,015/GB-mês; egresso do bucket é gratuito, mas o **envio** a partir de um serviço conta como egresso de serviço a $0,05/GB | **média**: exige um serviço de cron e uma imagem com cliente `aws`, `tar`, `gzip`, `cmp` e `diff` — **nenhuma imagem do Hermes tem isso hoje** |
| **2 — cópia para fora da Railway** | 24 h, resistente à perda do projeto | o mesmo pacote, com destino externo e cifrado | armazenamento externo + egresso | **alta**: cifragem, credencial, retenção, e um lugar fora que ainda não existe |
| **3 — versionamento / *object lock* no próprio bucket** | seria o mais barato de todos | — | — | **indisponível**: a Railway lista "Object versioning" e "Object locks" como *not yet supported* ([*Storage Buckets*](https://docs.railway.com/storage-buckets)) |

Um detalhe barato e que vale sempre, independente do nível: a Railway mantém um bucket excluído
**restaurável por 52 horas** antes de destruir os objetos. É rede de proteção contra exclusão do
bucket inteiro, e **não** contra exclusão de objeto.

### 6.3 Recomendação de nível

**Opinião deste documento, para decisão:**

- **Banco: nível 2 (PITR) mais nível 1 (agenda diária + semanal + mensal).** Juntos, cobrem a falha de
  plataforma, a migração ruim e o apagamento descoberto dias depois — e custam, na escala de hoje,
  alguns centavos por mês. É o maior ganho de RPO por real gasto em toda esta tabela: de "nenhum
  backup" para "qualquer instante das últimas quatro semanas" com dois comandos.
- **Acervo: nível 1 agora**, com o pacote indo para o bucket de **outro ambiente** (não do mesmo), e o
  **nível 2 como condição para dado real em produção**. A razão de não começar pelo nível 2 é que ele
  depende de decisões que ninguém tomou ainda (qual destino externo, quem guarda a chave de cifragem,
  quem paga); a razão de não parar no nível 1 é que ele viola o "1 copy stored off-site" da CISA.
- **Nível 4 (HA): não agora.** Instância única, um cliente, RTO de 4 h. HA resolve o problema errado
  e triplica o custo do banco.

---

## 7. Capacidade real hoje — medida em 24/12/2026

Tudo nesta seção foi obtido com a CLI da Railway 5.75.0, **somente em leitura**. Nenhuma restauração
foi executada em ambiente nenhum da Railway, e nenhuma configuração foi alterada. A saída real está
no relatório que acompanha esta entrega.

### 7.1 Inventário

| Ambiente | PostgreSQL | Região | PITR | Agenda de backup de volume | Cópias existentes | Bucket |
|---|---|---|---|---|---|---|
| `development` | `Postgres` ● Online | — | **desabilitado** | **nenhuma** | **nenhuma** | `files` (sjc, 0 B, 0 objetos) |
| `staging` | `Postgres` ● Online | — | **desabilitado** | **nenhuma** | **nenhuma** | `files-staging` (sjc, 0 B, 0 objetos) |
| `production` | `Postgres-hM4y` ● Online, `ghcr.io/railwayapp-templates/postgres-ssl:18` | `sfo`, volume `postgres-volume-yGlL` 0,0 / 4,9 GB | **desabilitado** | **nenhuma** | **nenhuma** | `files-production` (sjc, 0 B, 0 objetos) |

Dois fatos que mudaram desde o último registro do checklist e que precisam constar: **`production` já
tem PostgreSQL e Redis no ar** (`Postgres-hM4y` e `Redis-yqJz`, região `sfo`), e **cada ambiente tem
bucket próprio** — `files`, `files-staging` e `files-production`, todos em `sjc`, todos vazios, cada
um com credencial própria, como ADR-016 previa. Existe, portanto, banco de produção para o qual
dimensionar RPO/RTO. Ainda sem dado dentro.

### 7.2 O que a Railway oferece de fato

Levantado da documentação pública, não suposto.

**Backup de volume** ([documentação](https://docs.railway.com/volumes/backups)) — é cópia do volume,
não despejo lógico:

- três agendas combináveis: diária (guardada 6 dias), semanal (27 dias) e mensal (89 dias);
- bancos criados por modelo da Railway em *workspace* Pro ou Enterprise **já nascem** com as três
  ligadas; qualquer outro caso nasce **sem nenhuma** — e é o caso aqui, confirmado pela CLI;
- restauração em lugar (o volume antigo é desmontado, não apagado) ou **em serviço novo**, que é o
  modo seguro para ensaiar;
- cobrança incremental, *copy-on-write*, à tarifa de volume;
- limites: 10 cópias manuais por volume, cópia manual limitada a 50 % do tamanho do volume, apagar o
  volume apaga as cópias, e **restauração só dentro do mesmo projeto e ambiente**.

**Recuperação a ponto no tempo (PITR)**
([documentação](https://docs.railway.com/volumes/point-in-time-recovery)) — existe para PostgreSQL e é
melhor do que o registro anterior do runbook supunha:

- arquiva **cada segmento de WAL** num bucket da Railway, via [pgBackRest](https://pgbackrest.org/),
  com backup base completo semanal e diferencial diário;
- guarda os **4 últimos completos**, o que dá janela de restauração de **cerca de 4 semanas**;
- "Archiving never blocks writes. If the bucket is unreachable for a long time, Postgres keeps
  running and your restore window gets a gap" — falha aberta no arquivamento, não na escrita;
- restaurar provisiona **serviço novo ao lado**, reproduz o WAL até o instante pedido e **nunca toca
  no serviço de origem**;
- exige imagem oficial `postgres-ssl` com **tag de versão maior** (`:18` serve; `:18.3` não);
- a janela **começa no primeiro backup base depois de ligado**: "If you enable PITR today, you can't
  restore to yesterday";
- a virada para o serviço restaurado é **manual**;
- a credencial do bucket de arquivamento tem leitura **e** escrita, sem variante só-leitura: quem vê
  as variáveis do serviço restaurado pode escrever no arquivo de origem.

**Bucket** ([documentação](https://docs.railway.com/storage-buckets)) — **não** tem versionamento,
**não** tem *object lock*, **não** tem criptografia no servidor (é cifrado em repouso pelo provedor,
que roda sobre [Tigris](https://www.tigrisdata.com/)), e **não** tem backup nem instantâneo
automático. Tem regra de ciclo de vida que **apaga** por idade — útil para `tmp/`, perigoso para
acervo, e a própria documentação avisa: "A deleted file can't be recovered". Bucket excluído fica
restaurável por 52 h.

### 7.3 RPO e RTO que o sistema consegue hoje

| Classe | RPO hoje | RTO hoje |
|---|---|---|
| Banco transacional | **indefinido** — nenhum backup, de nenhum tipo, em nenhum ambiente | **indefinido** — não há de onde restaurar |
| Acervo de originais | **indefinido** — nenhum pacote é gerado em nenhum ambiente, e o bucket não tem versionamento nem instantâneo | **indefinido** |
| Trilha de auditoria | **indefinido** — é o do banco | **indefinido** |

O único número real que existe hoje é **da rotina, não da plataforma**: restauração local do banco em
47,1 s a 112,9 s mais conferência de 2,1 s a 3,5 s, e restauração do acervo a ≈ 4,5 ms por arquivo em
Linux ([`backup-restore.md`](backup-restore.md#rpo-e-rto)). São tempos de ferramenta medidos em
máquina de desenvolvimento; não são RTO de produção, porque falta o backup de onde partir.

---

## 8. A lacuna, item a item

| # | Recomendação | Capacidade hoje | Lacuna | Fecha com |
|---|---|---|---|---|
| 1 | RPO de 15 min no banco | nenhum backup | **total** | ligar PITR em `production` |
| 2 | Janela de restauração de ≥ 7 dias (piso da CISA) | nenhuma | **total** | PITR dá ≈ 4 semanas; a agenda de volume dá 6 / 27 / 89 dias |
| 3 | RTO de 4 h no banco | indefinido | **desconhecida**, não zero: a restauração por PITR cria serviço novo e reproduz WAL, e **esse tempo nunca foi medido** | um ensaio de restauração, que **ainda não foi executado** |
| 4 | Zero perda de original com duas cópias | cópia única, sem versionamento, sem *object lock*, sem instantâneo | **total, e é a mais grave**: hoje um `DELETE` num objeto do acervo é definitivo | pacote periódico para um segundo bucket (nível 1 da seção 6.2) |
| 5 | Janela de 24 h em cópia única no acervo | não existe agendamento em ambiente nenhum | **total** | serviço de cron + imagem com cliente `aws` |
| 6 | Uma cópia fora da Railway (3-2-1) | tudo no mesmo projeto, por ADR-008 | **total** | decisão de produto: destino, custo e guarda da chave |
| 7 | Cifragem do pacote | o pacote é diretório em claro, com original de cliente dentro | **total** | decisão + implementação |
| 8 | Banco e acervo restaurados para o mesmo instante | procedimento escrito, nunca exercitado junto | **parcial** | ensaio conjunto |
| 9 | Ensaio trimestral (`SECURITY.md` §9) | ensaios locais e no CI existem; contra a Railway, **nenhum** | **parcial** | agendar o ensaio |
| 10 | Versão do cliente PostgreSQL ≥ servidor | servidor em `postgres-ssl:18`; local e CI em 17 | **aberta** (bloqueio B10) | decidir a versão e alinhar |

**Nota sobre a lacuna 3, que é a mais fácil de subestimar.** Ligar o PITR fecha o RPO num comando.
Não fecha o RTO: o RTO só é conhecido depois que alguém restaura e cronometra. Enquanto esse ensaio
não acontecer, o RTO de produção é **desconhecido** e nenhuma das duas metas desta recomendação pode
ser declarada atendida — o que é exatamente o que ISO 22301 cobra quando manda exercitar e avaliar a
capacidade, e o que `SECURITY.md` §9 já diz com outras palavras: backup não testado não conta como
backup.

---

## 9. Agendamento proposto

Concreto, com o que existe. Nada aqui foi executado.

### 9.1 Banco, em `production`

| O quê | Frequência | Destino | Retenção | Comando |
|---|---|---|---|---|
| Arquivamento contínuo de WAL + base semanal/diferencial diário | contínuo | bucket `Postgres-PITR`, criado pela própria Railway | ≈ 4 semanas (4 completos) | `railway postgres pitr enable --service Postgres-hM4y --environment production` |
| Cópia de volume | diária, semanal e mensal | volume, dentro do projeto | 6 / 27 / 89 dias | `railway postgres pitr schedule set --daily --weekly --monthly --service Postgres-hM4y --environment production` |
| Cópia pontual antes de migração destrutiva | por evento | volume | até ser apagada à mão | `railway postgres pitr backup create --service Postgres-hM4y --name pre-<migração>` |
| Despejo lógico com manifesto, para fora da Railway | semanal | **a definir** — precisa estar fora do projeto | **a definir** | `infra/backup/backup.sh` em modo `direct` |

Ordem importa: ligar o PITR **antes** de haver dado real, porque a janela não é retroativa.

### 9.2 Acervo, em `production`

O despejo do banco não contém documento nenhum, então esta rotina é independente e tem de andar
junto — e, pela assimetria da seção 3.4, de preferência **um pouco à frente** do ponto do banco.

| O quê | Frequência | Destino | Retenção |
|---|---|---|---|
| `documents-backup.sh --base auto` (incremental por hash) | diária | bucket de **outro** ambiente, sob prefixo `backup/` | 90 dias de cadeia |
| `documents-backup.sh --full` | semanal | o mesmo | limita o comprimento da cadeia |
| Pacote para fora da Railway | semanal | **a definir** | **a definir** |

Sequência de cada execução, com os scripts que já existem e já foram ensaiados contra o bucket real
(ensaio H):

```
documents-bucket-mirror.sh pull  --dir <espelho> --prefix documents
documents-backup.sh --documents <espelho> --dest <saída> --base auto
BUCKET_NAME=<bucket de destino> documents-bucket-mirror.sh push --dir <saída> --prefix backup/<carimbo>
```

A terceira linha é a que não tem ensaio: espelhar **entre dois buckets** é o mesmo comando com
`BUCKET_NAME` diferente, e isso nunca foi exercitado.

O expurgo de retenção merece um alerta, porque é contraintuitivo e já está registrado como limitação:
documento apagado da origem some do manifesto do pacote seguinte, mas **continua nos pacotes antigos
da cadeia**. Para que um documento expurgado desapareça do backup é preciso descartar os pacotes
antigos. Isso é política de retenção, não função de script — e ADR-013 exige expurgo **real**, com
lápide em `activity_logs` e nada de conteúdo. A retenção dos pacotes tem de ser compatível com o
prazo de guarda, ou o expurgo é só aparente.

### 9.3 Onde a rotina do acervo roda

Três caminhos, nenhum pronto:

1. **Serviço de cron da Railway** ([documentação](https://docs.railway.com/cron-jobs)): um serviço com
   expressão de crontab, que executa e **termina**. É o encaixe natural. Exige imagem com `aws`,
   `tar`, `gzip`, `cmp` e `diff` — e a própria `amazon/aws-cli` traz só o `aws`, como o ensaio H
   mediu. Serviço novo, custo novo.
2. **Rotina de *housekeeping* do worker**: o worker já tem o mecanismo, com rotinas de intervalo
   declaradas em `services/api/cmd/worker/main.go:220-231` (a de expurgo de retenção roda a cada 24 h).
   Encaixaria sem infraestrutura nova, mas significa código Go novo chamando script de shell, e o
   worker é um serviço de longa duração — não é o lugar de uma rotina pesada de I/O. **Opinião: não
   fazer isso.**
3. **Execução manual por `railway ssh`**: é o que dá para fazer hoje, sem gastar nada, e não é
   agendamento. Serve como ponte até a decisão, e deixa o RPO em "desde a última vez que alguém
   lembrou".

---

## 10. O que depende de decisão humana ou de dinheiro

| # | Depende de | O quê | Custo |
|---|---|---|---|
| 1 | **Decisão da Sylux com a LF** | Aprovar ou corrigir os números da seção 5. Sem isso o item do checklist continua aberto por definição — a norma cobra alvo **aprovado por quem responde pelo negócio**, não alvo proposto por quem implementa | nenhum |
| 2 | **Decisão + dinheiro** | Ligar PITR em `production`. É o maior ganho isolado de RPO e o mais barato: bucket a $0,015/GB-mês mais egresso de $0,05/GB do WAL comprimido. A Railway estima "a few GB of compressed WAL per day under steady write load"; para a carga do Hermes isso é **não medido**, e provavelmente ordens de grandeza menos | centavos a poucos dólares por mês, na escala de hoje |
| 3 | **Decisão** | Ligar as três agendas de cópia de volume. Um comando, custo incremental a $0,15/GB-mês sobre um volume hoje em 0,0 GB | desprezível hoje |
| 4 | **Decisão + janela de manutenção** | Executar o primeiro ensaio de restauração por PITR contra a Railway e **cronometrar**. É o que converte "RTO desconhecido" em "RTO medido". Restaurar cria serviço irmão e não toca na origem, então pode ser feito em `development` sem risco — mas cria serviço e volume cobrados, e **não deve ser disparado sem aviso**, porque `development` e `staging` estão no ar e em uso | custo de um serviço e um volume temporários |
| 5 | **Dinheiro + escolha de fornecedor** | Destino do pacote **fora da Railway**. É o que falta para cumprir o "1 copy stored off-site" da CISA e o que ADR-008 deixou em aberto. Contraria a decisão de produto de 18/12/2026 de manter tudo na Railway, e por isso é decisão de produto, não de engenharia | depende do destino |
| 6 | **Decisão de segurança** | Cifragem do pacote em trânsito e em repouso, e onde mora essa chave. O pacote contém original de cliente em claro | nenhum direto; trabalho |
| 7 | **Decisão de engenharia + imagem** | Pôr um cliente S3 numa imagem do Hermes, ou criar o serviço de cron com imagem própria. Nenhuma imagem tem `aws` hoje | pequeno; aumenta a imagem |
| 8 | **Decisão** | Versão do PostgreSQL: servidor em 18, local e CI em 17 (bloqueio B10). O cliente de despejo precisa ser ≥ servidor, então o nível 3 depende disto | nenhum |
| 9 | **Decisão** | Retenção dos pacotes do acervo, que precisa ser compatível com ADR-013 — guardar pacote antigo demais mantém vivo o que foi expurgado | nenhum |
| 10 | **Decisão** | Periodicidade do ensaio. `SECURITY.md` §9 já diz trimestral e antes de toda migração destrutiva; falta alguém agendar e alguém responder por ele | nenhum |

---

## 11. Quando revisar

- Ao ligar o PITR: medir o ponto recuperável real e, se couber, apertar o RPO de 15 min.
- Ao executar o primeiro ensaio contra a Railway: substituir o RTO proposto pelo medido.
- A cada mudança de ordem de grandeza do acervo ou do banco: os tempos do acervo são **por arquivo**,
  não por byte, e o número de arquivos é o que manda.
- No mínimo a cada seis meses, junto da revalidação de base legal (ADR-015), ou sempre que a Railway
  mudar o que oferece de backup — este documento depende disso em quase tudo.


---

## Adendo de 24/12/2026 · o plano bloqueia o mecanismo recomendado

Tentei ligar o PITR e as agendas em `production`, porque era o maior ganho isolado de RPO apontado por
este documento. **Os dois comandos falham no plano atual:**

```
$ railway postgres pitr enable --service Postgres-hM4y --environment production
Failed to enable PITR
Caused by:
    0: Failed to deploy template "postgres-pitr"
    1: Point-in-time recovery is only available for Pro workspaces

$ railway postgres pitr schedule set --daily --weekly --monthly --service Postgres-hM4y --environment production
Failed to update the backup schedule
Caused by:
    Manual backups and backup schedules are only available for Pro workspaces
```

O workspace está no plano **Hobby** (confirmado também no `plan: hobby` do deployment do Redis). Isso
muda a conclusão da Parte 3 em um ponto decisivo: **o mecanismo nativo recomendado não está disponível**,
e não por configuração, e sim por plano.

Consequência honesta: **`production` está no ar com zero capacidade de backup**, nativa ou própria. Não é
"backup não agendado"; é "não há backup possível pelo provedor neste plano".

Os dois caminhos, ambos com custo:

| Caminho | O que resolve | O que custa |
|---|---|---|
| **Assinar o Pro** | PITR (RPO de minutos, janela de ~4 semanas), backups manuais e as três agendas, tudo gerido pelo provedor e restaurável em serviço irmão | Mensalidade do plano, por workspace |
| **Agendar os scripts próprios** | `pg_dump` lógico com destino no bucket de outro ambiente, mais o pacote verificável do acervo | Tempo de engenharia, um serviço a mais para executar a agenda, uma imagem com cliente S3, e um RPO pior (de horas, não minutos) |

A recomendação deste documento não muda — os números continuam válidos como alvo. O que muda é que
atingi-los deixou de ser questão de ligar uma opção.
