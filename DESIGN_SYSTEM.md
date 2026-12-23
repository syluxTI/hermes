# DESIGN_SYSTEM.md

**Hermes · Aplicação do Design System Sylux**
Fonte: `sylux-design-system.pdf` — Sylux Design System v1.0, Novembro de 2026, 12 páginas.
Status: análise completa do documento original e definição de como o Hermes o aplica.

> O PDF declara: *"Este PDF resume; o repositório decide."* Como o repositório `sylux` não está disponível aqui, **o PDF é a autoridade vigente** e toda divergência futura com o código original da Sylux deve ser resolvida a favor do código.

---

## 1. Os cinco princípios (PDF, p. 3)

1. **Monocromia** — tudo vive entre Ink e Paper. Hierarquia por opacidade, nunca por uma terceira cor. Acentos são apenas sinal de estado.
2. **Editorial** — display em peso 200/300, tracking negativo forte, entrelinha abaixo de 1. Rótulos minúsculos em caixa alta com tracking largo fazem o contraponto.
3. **Tudo arredondado** — botões e chips em pílula (999px), ações em círculo, cards de 20 a 30px. Nenhum canto vivo em elemento interativo.
4. **Matéria** — vidro translúcido com blur e saturação, brilho interno de 1px no topo, grão animado em overlay, vinheta radial nas bordas.
5. **Movimento com intenção** — `cubic-bezier(.16, 1, .3, 1)` é a assinatura. Textos entram por máscara de linha, pílulas crescem a partir do ponto de clique, nada pisca.

---

## 2. Cor (PDF, p. 4)

### 2.1 Paleta base

| Token | Hex | Papel |
|---|---|---|
| Ink | `#070708` | Fundo padrão das superfícies escuras |
| Ink 2 | `#0D0D0C` | Texto e fundos sobre Paper |
| Paper | `#F0EEE6` | Texto sobre fundo escuro; fundo das superfícies claras |
| Paper 2 | `#E7E4DA` | Segundo plano em páginas claras |

Os tons de Ink variam levemente por edição (`050505` a `0D0D0C`). **Paper é sempre `#F0EEE6`.**

### 2.2 Escada de opacidade — a única fonte de hierarquia

| Papel | Sobre Ink | Sobre Paper |
|---|---|---|
| Título | 100% | 100% |
| Corpo | 62% | 62% |
| Rótulo | 30% | 34% |
| Linha | 13% | 12% |
| Vidro | 6% | branco a 50% |

Proibido criar cinzas novos (`#888`, `#ccc`). Sempre a mesma cor em alfa.

### 2.3 Acentos de estado

| Token | Hex | Uso |
|---|---|---|
| OK | `#1C7F4E` | Online, sucesso, ponto pulsante |
| Warn | `#9A6B12` | Atenção em dados e logs |
| Hot | `#E8503A` | Erro, falha |
| Cold | `#6FB6FF` | Sinal frio, diagnóstico |

Apenas em pontos pequenos. Nunca em áreas grandes nem em botões. **Nunca mais de um acento visível ao mesmo tempo** (checklist, p. 11).

---

## 3. Tipografia (PDF, p. 5)

| Família | Papel | Parâmetros |
|---|---|---|
| **Inter** | Base de tudo: corpo, títulos e UI | Pesos 200 a 800. Corpo 400, títulos 200/300, botões 500/600 |
| **Chakra Petch** | Eyebrows, metadados, loader, wordmark em texto | Sempre caixa alta, tracking .18 a .34em, 9 a 10,5px |
| **IBM Plex Mono** | Dados, terminal, logs, KPIs e tags | 11 a 12,5px, números tabulares |
| Syne | Display exclusivo da edição Echo | Fora do escopo do Hermes |
| Space Grotesk | Base da edição Flux | Fora do escopo do Hermes |
| Instrument Serif | Itálico de contraponto na edição Paper | Fora do escopo do Hermes |

**Decisão para o Hermes:** usa Inter, Chakra Petch e IBM Plex Mono. As outras três famílias **não serão carregadas** — misturá-las fora de sua edição é proibido pelo checklist (p. 11).

### 3.1 Escala tipográfica (contrato, PDF p. 6)

| Nível | Tamanho | Peso · tracking · entrelinha |
|---|---|---|
| Hero | `clamp(40px, 8–11vw, 128–186px)` | 200 · -.055em · lh .9 |
| H1 | `clamp(34px, 5.6vw, 78px)` | 200/300 · -.045em · lh .98 |
| H2 | `clamp(28px, 4.4vw, 56px)` | 300 · -.04em · lh 1.02 |
| H3 card | `clamp(20px, 2.6vw, 32px)` | 300 · -.03em · lh 1.08 |
| Lead | 15–18px | 400 · lh 1.65–1.7 · cor 62% · até 52ch |
| Corpo | 13–14,5px | 400 · lh 1.6–1.68 · cor 62% · até 46ch |
| Botão | 12,5–14,5px | 500/600 · tracking 0 a .02em |
| Eyebrow | Chakra Petch 10–10,5px | caixa alta · .24–.34em · cor 30% |
| Micro | 9–11,5px | tracking .05–.2em · cor 30–40% |

Três regras acompanham a escala: negrito pontual (uma palavra em 600 dentro de um título 200, nunca o título inteiro), largura máxima (lead 52ch, corpo 46ch, citação 18–22ch) e revelação por linha (spans com `overflow:hidden`, entrada por `translateY` de 103 a 110%).

---

## 4. Raios, espaço e superfícies (PDF, p. 7)

### 4.1 Raios

| Valor | Aplicação |
|---|---|
| 999px | botões, chips, nav, tags |
| 50% | FAB, fechar, play, cursor |
| 44px | pílula do Hub fechada |
| 26–30px | modais, pílula aberta |
| 20–24px | cards (`--r`) |
| 14–16px | inputs, terminal, células |
| 7–11px | tags e botões da edição Grid |

### 4.2 Espaçamento

Escala interna fixa: **4, 8, 12, 16, 24, 32, 48**.
Gutter lateral: `clamp(18–22px, 5vw, 48–110px)`. Respiro entre seções: `clamp(80px, 12vw, 150–220px)`. Padding de card: 24 a 30px. Padding de modal: 34 a 36px. Gap entre cards: 12 a 26px.

### 4.3 Linhas

Sempre 1px, sempre em alfa, a 12–14% da cor de texto. Barras de progresso preenchem com cor sólida via `scaleX` a partir da esquerda. Barra de destaque: 3px, raio 2px, cor sólida. **Nunca bordas de 2px.**

### 4.4 Superfícies

**Vidro escuro (card tipo Orbit)** — gradiente 170° de 7,5% a 1,8%; borda 1px a 10–14%; `blur 14–26px saturate 170–190%`; brilho interno `0 1px 0` a 14–18%; sombra `0 20–60px 60–140px` preto a 50–85%.

**Vidro claro (card tipo Paper)** — Paper a 60% sobre textura; borda 1px branco a 70%; `blur 20px saturate 170%`; brilho interno branco a 90%; sombra `0 24px 60px` ink a 9%.

**Grão** — SVG `feTurbulence` (baseFrequency .8 a .9, 3 oitavas) em `mix-blend-mode: overlay`, 18–26% de opacidade, animado em `steps(3 ou 4)` a cada 1–1,2s.
**Vinheta** — `radial-gradient` transparente até 30–40%, escurecendo para 45–78% nas bordas.

---

## 5. Componentes (PDF, p. 8)

| Componente | Medidas | Hover |
|---|---|---|
| Botão primário | 15–17px × 28–32px · 999px · peso 500/600 | `scale 1.04–1.05`, glow `0 0 30–50px` a 25–30%, ou preenchimento vertical invertido |
| Botão ghost | mesmas medidas · borda 1px linha · texto 62% | borda e texto a 100%, `scale 1.03` |
| Nav flutuante | top 22px · padding 7px 7px 7px 20px · fundo 50% + blur 26px | pílula deslizante de 10% atrás do link ativo |
| Tag | Chakra 9,5–10px · 4px 9px · 999px · borda linha | borda e texto sobem para 62% |
| FAB | 48–56px círculo · sombra `0 16px 40px` a 30–60% | `scale 1.08`, ícone gira 45° |
| Ação circular | 30–34px · borda 1px · ícone 11–13px stroke 1.5 | fundo preenche, gira 90° |
| Input | padding 16px · raio 14–15px · label sobe 9px e escala .74 | foco: borda a 100% ou 45%, fundo clareia |
| Modal / sheet | `min(100%, 560px)` · máx. 88svh · blur 18px | — |

Ícones: sempre **stroke 1.5 na cor do texto**. Nunca coloridos nem preenchidos.

---

## 6. Movimento (PDF, p. 9)

### 6.1 Curvas

- `--ease: cubic-bezier(.16, 1, .3, 1)` — padrão. Transforms, hovers, revelações, loaders, cursor.
- `--pe: cubic-bezier(.22, 1, .36, 1)` — suave, para aberturas lentas e variações.

### 6.2 Durações

| Uso | Duração | Padrão |
|---|---|---|
| Cor, borda, opacidade | .3–.45s | ease do navegador ou linear, sem transform |
| Hover com transform | .4–.55s | `scale` 1.03–1.08 ou `translateY` -3 a -10px com `--ease` |
| Pílula abrindo | .75s | raio 44→28px, `clip-path` circular do ponto de clique, conteúdo com delay de .06s |
| Revelação de título | .9–1.2s | máscara por linha, `translateY` 103–110%→0, stagger .06–.1s |
| Loader | 1.6–2.4s | barra 1px `scaleX`, wordmark subindo, cortina ou íris |
| Transição de página | .7–1s | cortina em 5 faixas, dobra em 2 metades ou círculo expandindo, wordmark ao centro |
| Texto acendendo | .35s por palavra | opacidade .14→1 conforme o scroll |
| Grão | 1–1,2s em loop | `steps(3 ou 4)`, translate até 3% |

### 6.3 Cursor, scroll e acessibilidade

Cursor: anel de 34–52px com borda 1px a 30–60% e ponto de 5–6px; cresce para 84–110px em elementos interativos, com rótulo Chakra 9–10px; escondido em `hover: none`.
Scroll: cenas pinadas com ScrollTrigger, parallax leve, contadores disparados ao entrar na viewport.
**`prefers-reduced-motion`: transições caem para .01ms; cursor custom e hovers de transform são desligados em dispositivos sem ponteiro.**

---

## 7. Aplicação no Hermes

### 7.1 Edição de referência: Grid

Das sete superfícies da Sylux (Hub, Orbit, Paper, Flux, Grid, Echo, 404), o Hermes é um **dashboard financeiro denso** — exatamente o território da edição **Grid**, descrita no PDF (p. 10) como: *"Dashboard em fundo Paper. Terminal, KPIs tabulares, logs, raios menores (7 a 16px) e acentos OK e Warn em dados. Inter + IBM Plex Mono."*

O Hermes adota a Grid como base e acrescenta o que ela não cobre: navegação de 19 módulos, formulários extensos, tabelas com seleção e fluxos de aprovação.

### 7.2 Os dois temas exigidos

A especificação pede "os temas preto e branco". Mapeamento literal no sistema Sylux:

| Tema | Fundo | Texto | Superfície | Marca |
|---|---|---|---|---|
| **Hermes Ink** (preto) | `--ink #070708` | Paper `#F0EEE6` | vidro escuro | logo branca (`image_a688b37c.jpg`) |
| **Hermes Paper** (branco) | `--paper #F0EEE6` | Ink 2 `#0D0D0C` | vidro claro | logo preta (`image_a688b37c - Cópia.jpg`) |

A forma dos componentes **não muda** entre temas; apenas as cores se invertem (PDF, p. 8). Branco puro como fundo de página é proibido — Paper é `#F0EEE6`. Padrão do produto: **Hermes Paper**, coerente com a edição Grid; alternância persistida por usuário e respeitando `prefers-color-scheme` na primeira visita.

### 7.3 Tokens — nomes obrigatórios (checklist, p. 11)

```css
:root {
  --ink: #070708;   --ink-2: #0D0D0C;
  --paper: #F0EEE6; --p2: #E7E4DA;
  --line: ;         /* cor de texto a 12–13% */
  --glass: ;        /* 6% sobre Ink · branco 50% sobre Paper */
  --ok: #1C7F4E;    --warn: #9A6B12;
  --hot: #E8503A;   --cold: #6FB6FF;
  --ease: cubic-bezier(.16, 1, .3, 1);
  --pe: cubic-bezier(.22, 1, .36, 1);
  --r: 20px;        /* card; 7–16px na densidade Grid */
}
```

Os nomes `--ink --paper --p2 --p3 --line --glass --ease --r --ok --warn` são copiados do checklist e **não devem ser renomeados**.

### 7.4 Visualização de dados em sistema monocromático

O Design System proíbe cor de marca e gradientes coloridos, mas o Hermes precisa distinguir séries em gráficos. Regras do produto, derivadas dos princípios:

1. Séries diferenciadas por **degraus da escada de opacidade** (100 / 62 / 30 / 13%), nunca por matiz.
2. Além de três séries, diferenciar por **traço** (sólido, tracejado, pontilhado) e **textura** (hachura em áreas).
3. Acentos de estado aparecem **somente** marcando estado: OK para conciliado, Warn para divergência pendente, Hot para inconsistência crítica, Cold para diagnóstico. Nunca como "cor da série".
4. Um acento visível por vez por contexto visual.
5. Valores monetários em IBM Plex Mono com números tabulares, alinhados à direita.
6. Sinal de variação por símbolo e posição, nunca apenas por cor (requisito de acessibilidade).

### 7.5 Semântica financeira dos acentos

| Estado do dado | Acento | Onde aparece |
|---|---|---|
| Conciliado automaticamente | OK | ponto de status em tabela |
| Conciliado com ressalvas | Warn | ponto de status |
| Divergência / duplicado / sem correspondência | Warn | ponto de status |
| Inconsistência crítica | Hot | ponto de status, alerta |
| Sincronização em diagnóstico, log técnico | Cold | central de integrações, logs |

---

## 8. Biblioteca de componentes · construída na Fase 3 (18/12/2026)

**Base:** Button (primary/ghost/circular/FAB), Tag, Input com rótulo flutuante, Select, DatePicker, Checkbox, Radio, Toggle, Textarea, Tooltip, Badge de status.
**Estrutura:** AppShell, nav flutuante em pílula, sidebar de módulos, breadcrumb, PageHeader, Card de vidro, Section, Divider 1px, Grain overlay, Vignette.
**Dados:** DataTable (ordenação, filtro, seleção, paginação, densidade Grid), KPI tile, Terminal/LogView, Chart (linha, barra, área, donut em alfa), Sparkline, MoneyValue, DiffValue, EvidenceList, Timeline.
**Fluxo:** Modal/Sheet, Drawer, ConfirmDialog, Stepper, FileDropzone, ColumnMapper, ProgressBar 1px, Toast, EmptyState, SkeletonLoader, ErrorState, PermissionGate.

Todo componente entrega obrigatoriamente: estado de carregamento, estado vazio, estado de erro, estado desabilitado, foco visível por teclado e as duas variantes de tema.

### 8.1 O que existe em código

Primitivos em CSS (`src/styles/controls.css`): botão primário, ghost, compacto, circular e FAB; tag padrão e Grid; campo com rótulo flutuante, textarea e select; checkbox, radio e toggle; ponto de status nos quatro acentos com variante pulsante; alerta; barra de 1px; skeleton.

Componentes em `src/app/ui/`: `HxGrain`, `HxVignette`, `HxCard`, `HxSection`, `HxPageHeader`, `HxEmpty`, `HxError`, `HxSkeleton`, `HxProgress`, `HxMoney`, `HxDiff`, `HxStatus`, `HxSparkline`, `HxKpi`, `HxDataTable`, `HxModal`, `HxConfirm`, `HxDrawer`, `HxToastHost`, `HxStepper`, `HxDropzone`, `HxLogView`, mais as diretivas `hxPermission` e `hxTooltip`.

Revisão visual em `/catalogo`, que renderiza a biblioteca inteira e permite alternar Ink e Paper na própria página.

### 8.2 O que ficou de fora, e por quê

| Item | Razão |
|---|---|
| DatePicker, ColumnMapper, EvidenceList, Timeline, Chart, Breadcrumb | Dependem da forma do dado das Fases 4 a 7. Construí-los agora seria desenhar contra requisito imaginado |
| Three.js | Nenhuma superfície pontual justifica ~600 KB hoje; R-09 adverte contra custo em dashboard denso |
| Cursor custom de 34–52px (PDF §6.3) | **Implementado** (`HxCursor`). Geometria em `CURSOR_GEOMETRY`, publicada no host como `--c-ring`, `--c-grow`, `--c-point` e `--c-label`; ativo só sob `(hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference)` |

`HxMoney` recebe o valor como **string**, nunca `number`: a precisão decimal é requisito financeiro (R-08) e `formatDecimalString` é testado com valor acima de `Number.MAX_SAFE_INTEGER`.

---

## 9. Marca — vetorizada em 18/12/2026

Os arquivos de origem eram **JPEG raster** (527×576 e 512×581), com compressão visível nas bordas das lâminas. A marca foi vetorizada a partir do raster positivo (`image_a688b37c - Cópia.jpg`) por traçado de contorno sobre a máscara binária, com simplificação de colineares, Ramer–Douglas–Peucker (ε = 1,5px) e alinhamento de segmentos quase ortogonais.

**Fidelidade medida, não estimada:** rasterizando o SVG resultante de volta a 486×539 e comparando pixel a pixel com a máscara de origem, divergem **310 de 261.954 pixels — 0,118% da área e 0,24% da tinta**. A geometria é a do original.

### 9.1 Arquivos

| Arquivo | Uso |
|---|---|
| `apps/web/public/brand/hermes-mark.svg` | Padrão. `fill="currentColor"` — herda a cor do tema, serve Ink e Paper com um só arquivo |
| `apps/web/public/brand/hermes-mark-ink.svg` | Lâminas Paper, para fundo Ink |
| `apps/web/public/brand/hermes-mark-paper.svg` | Lâminas Ink, para fundo Paper |
| `apps/web/public/brand/hermes-favicon.svg` | Quadrado Ink, raio 13/64, marca Paper centralizada |

`viewBox` de 901,67 × 1000, sem `width`/`height` intrínsecos, sem fundo opaco — a marca assenta sobre vidro sem retângulo visível. 2,8 KB por arquivo, uma única `path` com `fill-rule="evenodd"`.

### 9.2 Observação de legibilidade

Verificado no Chrome em 15, 17, 24 e 92px nos dois temas: as lâminas do **H** ficam nítidas em todos os tamanhos, mas o letreiro `HERMES` dentro da moldura central **deixa de ser legível abaixo de ~24px** e vira um borrão horizontal. Isso é propriedade da composição da marca, não do traçado — o mesmo acontece com o JPEG original.

Consequência para a nav, que o PDF (p. 10) especifica em 15–17px: ou se aceita o letreiro ilegível nesse tamanho, ou se adota uma **variante reduzida** com apenas as quatro lâminas do H e a barra central sólida, reservando a marca completa para loader, rodapé e telas de autenticação. A variante reduzida **ainda não foi produzida** — exige decisão da Sylux, por alterar a marca.

---

## 10. Checklist de conformidade (PDF, p. 11)

**Fazer:** começar com Ink e Paper e fazer hierarquia só por opacidade; Inter como base e Chakra Petch em caixa alta nos rótulos; títulos 200/300 com tracking negativo e uma palavra em 600; pílulas e círculos; linhas de 1px em alfa; superfícies com blur, brilho interno e sombra longa; grão e vinheta sobre fundo plano; `--ease` em todo transform; títulos por máscara de linha com stagger; loader com wordmark e barra de 1px; respeitar `prefers-reduced-motion` e `hover:none`; rodapé com © 2026 Sylux Technologies.

**Evitar:** introduzir cor de marca; criar cinzas novos; branco puro como fundo; títulos inteiros em bold ou peso 400; cantos vivos ou raios de 4px; bordas de 2px ou sombras curtas e duras; misturar Syne, Space Grotesk ou Instrument Serif; curvas `ease-in-out` genéricas ou bounce; fade simples em títulos; ícones coloridos ou preenchidos; gradientes coloridos; mais de um acento de estado visível ao mesmo tempo.

Este checklist vira item obrigatório de revisão em todo PR de interface.
