import { Component, computed, inject } from '@angular/core';
import { RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import { PLATFORM_MODULES, PlatformModule } from '../../core/modules/modules.registry';
import { HxCard, HxKpi, HxPageHeader, HxSection } from '../../ui';

@Component({
  selector: 'app-overview',
  imports: [RouterLink, HxPageHeader, HxSection, HxCard, HxKpi],
  templateUrl: './overview.html',
  styleUrl: './overview.css',
})
export class Overview {
  private readonly auth = inject(AuthService);

  readonly principal = this.auth.principal;

  readonly scopeLabel = computed(() => {
    const current = this.principal();
    if (!current) {
      return '';
    }
    return current.unrestricted_scope
      ? 'Acesso a todos os clientes.'
      : `Carteira restrita a ${current.client_ids.length} cliente(s).`;
  });

  readonly modules = PLATFORM_MODULES;

  readonly availableCount = computed(() => PLATFORM_MODULES.filter((m) => m.route !== null).length);

  isAvailable(module: PlatformModule): boolean {
    return module.route !== null;
  }

  canSee(module: PlatformModule): boolean {
    if (module.permission === null) {
      return true;
    }
    return (this.principal()?.permissions ?? []).includes(module.permission);
  }

  statusLabel(module: PlatformModule): string {
    if (!this.isAvailable(module)) {
      return `Fase ${module.phase}`;
    }
    return this.canSee(module) ? 'disponível' : 'sem permissão';
  }
}
