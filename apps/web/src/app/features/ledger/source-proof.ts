import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';

import { AuthService } from '../../core/auth/auth.service';
import {
  HxCopy,
  HxEmpty,
  HxError,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxSkeleton,
  HxStatus,
  formatDateTime,
} from '../../ui';
import { integritySeal } from './ledger.filters';
import { SOURCE_KIND_LABELS, Source, labelOf } from './ledger.models';

/**
 * Prova de origem (BR-010): o registro bruto imutável, o hash gravado na importação, o arquivo e a
 * linha de onde veio, e o selo de integridade. `mismatch` aparece como alerta crítico.
 */
@Component({
  selector: 'app-source-proof',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxStatus, HxKeyValue, HxKeyValueRow, HxCopy, HxJsonView, HxSkeleton, HxError, HxEmpty],
  template: `
    @if (loading()) {
      <hx-skeleton [count]="4" />
    } @else if (error(); as message) {
      <hx-error title="Prova de origem indisponível" [detail]="message"><ng-content /></hx-error>
    } @else if (source(); as s) {
      <div class="stack">
        @if (seal().critical) {
          <div class="alert critical" role="alert">
            <p><strong>{{ seal().label }}.</strong> {{ seal().detail }}</p>
          </div>
        } @else {
          <div>
            <hx-status [label]="seal().label" [state]="seal().state" />
            <p class="micro">{{ seal().detail }}</p>
          </div>
        }

        <hx-key-value [items]="facts()" [columns]="2">
          <hx-kv label="Hash gravado na importação (SHA-256)">
            <hx-copy [value]="s.raw_record.payload_hash" [truncate]="24" label="Copiar hash gravado" />
          </hx-kv>
          <hx-kv label="Hash recalculado agora">
            <hx-copy [value]="s.computed_hash" [truncate]="24" label="Copiar hash recalculado" />
          </hx-kv>
          @if (s.ingestion; as ing) {
            <hx-kv label="Arquivo de origem">
              @if (canOpenIngestion) {
                <a [routerLink]="['/importacao', ing.id]">{{ ing.file_name }}</a>
              } @else {
                <span>{{ ing.file_name }}</span>
              }
              <span class="micro block">
                {{ ing.detected_format.toUpperCase() }}
                @if (ing.row_number !== null) {
                  · linha {{ ing.row_number }}
                }
                @if (ing.table_index !== null) {
                  · tabela {{ ing.table_index + 1 }}
                }
                · importado em {{ dateTime(ing.imported_at) }}
              </span>
            </hx-kv>
            <hx-kv label="SHA-256 do arquivo">
              <hx-copy [value]="ing.checksum_sha256" [truncate]="24" label="Copiar hash do arquivo" />
            </hx-kv>
          } @else {
            <hx-kv label="Arquivo de origem">
              <span class="micro">Este registro não veio de arquivo importado.</span>
            </hx-kv>
          }
        </hx-key-value>

        <hx-json-view [value]="s.raw_record.payload" label="Registro bruto · como veio da origem" [expandDepth]="2" />
      </div>
    } @else {
      <hx-empty label="Sem prova de origem" message="A API não devolveu o registro bruto deste lançamento." />
    }
  `,
  styles: `
    .block {
      display: block;
    }

    .alert.critical {
      border-color: var(--hot);
      color: var(--fg);
    }

    .micro {
      margin-top: 4px;
    }
  `,
})
export class SourceProof {
  protected readonly canOpenIngestion = inject(AuthService).can('ingestion.read');

  readonly source = input<Source | undefined>(undefined);
  readonly loading = input(false);
  readonly error = input<string | null>(null);

  protected readonly seal = computed(() => integritySeal(this.source()?.integrity, this.source()?.integrity_method));

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const raw = this.source()?.raw_record;
    return raw
      ? [
          { label: 'Registro bruto', value: raw.id, mono: true, copy: true },
          { label: 'Origem', value: labelOf(SOURCE_KIND_LABELS, raw.source_kind) },
          { label: 'Provedor', value: raw.provider_key, mono: true },
          { label: 'Tipo de registro', value: raw.record_type, mono: true },
          { label: 'Identificador externo', value: raw.external_id, mono: true },
          { label: 'Obtido em', value: formatDateTime(raw.fetched_at) },
        ]
      : [];
  });

  protected readonly dateTime = formatDateTime;
}
