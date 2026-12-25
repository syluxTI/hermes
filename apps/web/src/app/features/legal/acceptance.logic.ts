import { AcceptanceContext, LegalPending } from '../../core/legal/legal.models';

export interface ScrollBox {
  readonly scrollTop: number;
  readonly clientHeight: number;
  readonly scrollHeight: number;
}

export function reachedEnd(box: ScrollBox, slack = 8): boolean {
  if (box.scrollHeight <= 0 || box.clientHeight <= 0) {
    return false;
  }
  if (box.scrollHeight <= box.clientHeight) {
    return true;
  }
  return box.scrollTop + box.clientHeight >= box.scrollHeight - slack;
}

export function contextFor(reason: LegalPending['reason']): AcceptanceContext {
  return reason === 'new_version' ? 'new_version' : 'first_access';
}

export function withoutAccepted(pending: readonly LegalPending[], kind: string): readonly LegalPending[] {
  return pending.filter((item) => item.kind !== kind);
}
