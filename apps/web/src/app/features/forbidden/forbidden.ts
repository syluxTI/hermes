import { Component } from '@angular/core';
import { RouterLink } from '@angular/router';

@Component({
  selector: 'app-forbidden',
  imports: [RouterLink],
  template: `
    <section class="surface panel">
      <p class="eyebrow">403</p>
      <h3>Sem permissão</h3>
      <p>Seu papel não possui a permissão exigida por este módulo.</p>
      <a routerLink="/visao-geral">Voltar à visão geral</a>
    </section>
  `,
  styles: `
    :host {
      display: block;
    }

    .panel {
      padding: clamp(24px, 4vw, 34px);
      display: grid;
      gap: 12px;
      max-width: 520px;
    }

    a {
      color: var(--fg);
      font-size: 13px;
    }
  `,
})
export class Forbidden {}
