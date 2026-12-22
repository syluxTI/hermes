import { Component, computed } from '@angular/core';

import { HxPageHeader, HxTab, HxTabs, routeFilters } from '../../ui';
import { TaxAnalysisTab } from './tax-analysis-tab';
import { TaxProfileTab } from './tax-profile-tab';
import { TaxRulesTab } from './tax-rules-tab';
import { TaxUpdatesTab } from './tax-updates-tab';
import { tabOf } from './tax.models';

/** Tributação: perfil por empresa, base de regras versionadas, alterações e análise de apoio. */
@Component({
  selector: 'app-tax',
  imports: [HxPageHeader, HxTabs, TaxProfileTab, TaxRulesTab, TaxUpdatesTab, TaxAnalysisTab],
  template: `
    <hx-page-header
      title="Tributação"
      eyebrow="Apoio à análise"
      lead="Perfil tributário por empresa, regras cadastradas a partir de fonte oficial e análise de apoio. Nada aqui é parecer."
    />
    <hx-tabs [tabs]="tabs" [value]="tab()" (valueChange)="pick($event)" aria-label="Seções de tributação" />

    @switch (tab()) {
      @case ('regras') { <app-tax-rules-tab /> }
      @case ('alteracoes') { <app-tax-updates-tab /> }
      @case ('analise') { <app-tax-analysis-tab /> }
      @default { <app-tax-profile-tab /> }
    }
  `,
  styles: `
    :host {
      display: grid;
      gap: var(--s-4);
    }
  `,
})
export class Tax {
  protected readonly tabs: readonly HxTab[] = [
    { label: 'Perfil por empresa', value: 'perfil' },
    { label: 'Regras', value: 'regras' },
    { label: 'Alterações', value: 'alteracoes' },
    { label: 'Análise', value: 'analise' },
  ];

  private readonly route = routeFilters({ aba: '' });
  protected readonly tab = computed(() => tabOf(this.route.value().aba));

  protected pick(tab: string | undefined): void {
    this.route.set({ aba: tab === 'perfil' ? '' : (tab ?? '') });
  }
}
