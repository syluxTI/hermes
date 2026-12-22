import { ChangeDetectionStrategy, Component, signal } from '@angular/core';

import {
  HxBadge,
  HxCopy,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxTimeline,
  HxTimelineEvent,
} from '../../../ui/display';
import {
  HxBreadcrumb,
  HxCrumb,
  HxFilterBar,
  HxLoadMore,
  HxMenu,
  HxMenuItem,
  HxTab,
  HxTabs,
  routeFilters,
} from '../../../ui/navigation';
import { HxCard, HxSection } from '../../../ui/structure';

@Component({
  selector: 'app-catalog-structure',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxSection,
    HxCard,
    HxTabs,
    HxBreadcrumb,
    HxFilterBar,
    HxLoadMore,
    HxMenu,
    HxKeyValue,
    HxKeyValueRow,
    HxTimeline,
    HxJsonView,
    HxCopy,
    HxBadge,
  ],
  template: `
    <hx-section label="Navegação · trilha e abas">
      <hx-card>
        <hx-breadcrumb [items]="crumbs" />
        <p class="eyebrow">Abas por rota</p>
        <hx-tabs [tabs]="routeTabs" [exact]="true" aria-label="Abas por rota" />
        <p class="eyebrow">Abas por estado · {{ tab() }}</p>
        <hx-tabs [tabs]="stateTabs" [(value)]="tab" aria-label="Abas por estado" />
        <p class="sample micro">amostra de catálogo · contagens ilustrativas</p>
      </hx-card>
    </hx-section>

    <hx-section label="Filtros sincronizados com a URL">
      <hx-card>
        <hx-filter-bar [activeCount]="filters.activeCount()" (cleared)="filters.reset()">
          <label class="field">
            <input type="search" placeholder=" " [value]="filters.value().q" (change)="setQuery($event)" />
            <span>Busca</span>
          </label>
          <label class="field">
            <select [class.filled]="filters.value().situacao !== ''" (change)="setStatus($event)">
              <option value="" [selected]="filters.value().situacao === ''"></option>
              <option value="aberta" [selected]="filters.value().situacao === 'aberta'">Aberta</option>
              <option value="fechada" [selected]="filters.value().situacao === 'fechada'">Fechada</option>
            </select>
            <span>Situação</span>
          </label>
        </hx-filter-bar>
        <p class="micro">Parâmetros enviados à API: <span class="mono">{{ paramsText() }}</span></p>
        <div class="gap">
          <hx-filter-bar [activeCount]="2" [busy]="true">
            <span class="micro">barra ocupada (lista recarregando)</span>
          </hx-filter-bar>
        </div>
      </hx-card>
    </hx-section>

    <hx-section label="Rodapé de lista por cursor">
      <div class="grid2">
        <hx-card>
          <p class="eyebrow">Há mais páginas</p>
          <hx-load-more [count]="loaded()" [hasMore]="loaded() < 150" [loading]="loadingMore()" (more)="loadMore()" />
        </hx-card>
        <hx-card>
          <p class="eyebrow">Carregando</p>
          <hx-load-more [count]="50" [hasMore]="true" [loading]="true" />
        </hx-card>
        <hx-card>
          <p class="eyebrow">Erro</p>
          <hx-load-more [count]="50" [hasMore]="true" error="Não foi possível carregar a próxima página." />
        </hx-card>
        <hx-card>
          <p class="eyebrow">Fim da lista</p>
          <hx-load-more [count]="1234" [hasMore]="false" noun="transação(ões)" />
        </hx-card>
      </div>
      <p class="sample micro">amostra de catálogo · contagens ilustrativas</p>
    </hx-section>

    <hx-section label="Menu de ações, selos e cópia">
      <hx-card>
        <div class="row">
          <hx-menu [items]="menuItems" label="Ações da linha" (picked)="lastAction.set($event)" />
          <hx-menu [items]="menuItems" [disabled]="true" label="Ações indisponíveis" />
          <span class="micro">última ação: {{ lastAction() ?? 'nenhuma' }}</span>
        </div>
        <div class="row gap">
          <hx-badge label="neutro" />
          <hx-badge label="importado" state="ok" />
          <hx-badge label="com avisos" state="warn" />
          <hx-badge label="falhou" state="hot" />
          <hx-badge label="em leitura" state="cold" />
          <hx-badge [dot]="false">sem ponto</hx-badge>
        </div>
        <div class="row gap">
          <hx-copy [value]="hash" [truncate]="17" label="Copiar SHA-256" />
          <hx-copy [value]="hash" display="identificador com rótulo próprio" [mono]="false" />
        </div>
        <p class="sample micro">amostra de catálogo · hash e rótulos ilustrativos</p>
      </hx-card>
    </hx-section>

    <hx-section label="Lista de descrição">
      <hx-card>
        <hx-key-value [items]="pairs" [columns]="3">
          <hx-kv label="Conteúdo projetado"><hx-badge label="validado" state="ok" /></hx-kv>
        </hx-key-value>
        <p class="sample micro">amostra de catálogo · registro ilustrativo</p>
      </hx-card>
    </hx-section>

    <hx-section label="Linha do tempo">
      <div class="grid2">
        <hx-card>
          <p class="eyebrow">Com eventos</p>
          <hx-timeline [events]="events" />
          <p class="sample micro">amostra de catálogo · eventos ilustrativos</p>
        </hx-card>
        <hx-card>
          <p class="eyebrow">Carregando</p>
          <hx-timeline [loading]="true" />
        </hx-card>
        <hx-card>
          <p class="eyebrow">Vazio</p>
          <hx-timeline />
        </hx-card>
        <hx-card>
          <p class="eyebrow">Erro</p>
          <hx-timeline error="A trilha de auditoria não respondeu." />
        </hx-card>
      </div>
    </hx-section>

    <hx-section label="Visualizador de JSON">
      <div class="grid2">
        <hx-card>
          <hx-json-view [value]="payload" label="raw_record · payload" [expandDepth]="2" />
          <p class="sample micro">amostra de catálogo · payload ilustrativo</p>
        </hx-card>
        <hx-card>
          <hx-json-view [value]="null" />
        </hx-card>
      </div>
    </hx-section>
  `,
  styles: `
    .row {
      display: flex;
      align-items: center;
      gap: var(--s-3);
      flex-wrap: wrap;
    }

    .gap {
      margin-top: var(--s-4);
    }

    .grid2 {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
      gap: var(--s-4);
    }

    .eyebrow {
      margin-bottom: var(--s-3);
    }

    .field {
      min-width: 200px;
    }

    .sample {
      margin-top: var(--s-4);
      max-width: none;
      text-transform: uppercase;
    }
  `,
})
export class CatalogStructure {
  protected readonly tab = signal('validas');
  protected readonly loaded = signal(50);
  protected readonly loadingMore = signal(false);
  protected readonly lastAction = signal<string | null>(null);

  protected readonly filters = routeFilters({ q: '', situacao: '' });

  protected readonly crumbs: readonly HxCrumb[] = [
    { label: 'Visão geral', route: '/visao-geral' },
    { label: 'Catálogo', route: '/catalogo' },
    { label: 'Navegação e exibição' },
  ];

  protected readonly routeTabs: readonly HxTab[] = [
    { label: 'Catálogo', route: '/catalogo' },
    { label: 'Visão geral', route: '/visao-geral' },
    { label: 'Desabilitada', route: '/catalogo', value: 'desabilitada', disabled: true },
    { label: 'Oculta sem permissão', route: '/catalogo', value: 'oculta', permission: 'catalogo.permissao.inexistente' },
  ];

  protected readonly stateTabs: readonly HxTab[] = [
    { label: 'Válidas', value: 'validas', count: 482 },
    { label: 'Avisos', value: 'avisos', count: 3 },
    { label: 'Inválidas', value: 'invalidas', count: 0 },
    { label: 'Sem contagem', value: 'sem-contagem' },
    { label: 'Desabilitada', value: 'off', disabled: true },
  ];

  protected readonly menuItems: readonly HxMenuItem[] = [
    { key: 'abrir', label: 'Abrir detalhe' },
    { key: 'reprocessar', label: 'Reprocessar' },
    { key: 'bloqueada', label: 'Ação indisponível', disabled: true },
    { key: 'oculta', label: 'Oculta sem permissão', permission: 'catalogo.permissao.inexistente' },
    { key: 'descartar', label: 'Descartar', danger: true },
  ];

  protected readonly hash = '9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08';

  protected readonly pairs: readonly HxKeyValueItem[] = [
    { label: 'Arquivo', value: 'extrato-11-2026.ofx' },
    { label: 'Checksum SHA-256', value: this.hash, mono: true, copy: true },
    { label: 'Formato detectado', value: 'ofx', mono: true, hint: 'detectado pelo conteúdo, não pela extensão' },
    { label: 'Motivo da falha', value: null },
    { label: 'Importado em', value: '' },
  ];

  protected readonly events: readonly HxTimelineEvent[] = [
    {
      id: 'e3',
      at: '2026-12-01T17:02:16Z',
      actor: 'Operador de exemplo',
      action: 'Promoveu a ingestão ao núcleo',
      state: 'ok',
      detail: '482 linhas promovidas; 3 duplicadas permaneceram em staging.',
      data: { promoted: 482, skipped_duplicates: 3 },
    },
    {
      id: 'e2',
      at: '2026-12-01T17:02:12Z',
      actor: null,
      action: 'Validação concluída com avisos',
      state: 'warn',
      detail: 'Três linhas sem contraparte identificada.',
    },
    { id: 'e1', at: '2026-12-01T17:02:11Z', actor: 'Operador de exemplo', action: 'Enviou o arquivo' },
  ];

  protected readonly payload: unknown = {
    row_number: 2,
    cells: ['01/12/2026', 'PIX RECEBIDO', '1.234,56'],
    normalized: { occurred_at: '2026-12-01', amount: '1234.560000', currency: 'BRL', fee_amount: null },
    ocr_applied: false,
  };

  protected paramsText(): string {
    return JSON.stringify(this.filters.params());
  }

  protected setQuery(event: Event): void {
    this.filters.set({ q: (event.target as HTMLInputElement).value });
  }

  protected setStatus(event: Event): void {
    this.filters.set({ situacao: (event.target as HTMLSelectElement).value });
  }

  // Simula a chegada de uma página para demonstrar a transição de estados do rodapé.
  protected loadMore(): void {
    this.loadingMore.set(true);
    setTimeout(() => {
      this.loaded.update((n) => n + 50);
      this.loadingMore.set(false);
    }, 600);
  }
}
