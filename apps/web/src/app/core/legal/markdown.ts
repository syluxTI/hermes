export interface MarkdownSpan {
  readonly text: string;
  readonly strong: boolean;
  readonly emphasis: boolean;
  readonly code: boolean;
  readonly href: string | null;
}

export type MarkdownCell = readonly MarkdownSpan[];

export type MarkdownBlock =
  | { readonly kind: 'heading'; readonly level: 1 | 2 | 3; readonly spans: readonly MarkdownSpan[] }
  | { readonly kind: 'paragraph'; readonly spans: readonly MarkdownSpan[] }
  | { readonly kind: 'list'; readonly ordered: boolean; readonly items: readonly MarkdownCell[] }
  | { readonly kind: 'table'; readonly head: readonly MarkdownCell[]; readonly rows: readonly (readonly MarkdownCell[])[] };

type SpanStyle = Omit<MarkdownSpan, 'text'>;

const PLAIN: SpanStyle = { strong: false, emphasis: false, code: false, href: null };

const HEADING = /^(#{1,6})\s+(.*)$/;
const BULLET = /^\s*-\s+/;
const ORDERED = /^\s*\d+\.\s+/;
const BREAK = /^\s*(?:-{3,}|_{3,}|\*{3,})\s*$/;
const INDENTED = /^\s+\S/;

export function isSafeUrl(url: string): boolean {
  const value = url.trim();
  if (value === '' || value.startsWith('//')) {
    return false;
  }
  if (value.startsWith('/') || value.startsWith('#')) {
    return true;
  }
  return /^(?:https?:\/\/|mailto:)\S+$/i.test(value);
}

function append(out: MarkdownSpan[], text: string, style: SpanStyle): void {
  if (text === '') {
    return;
  }
  const last = out[out.length - 1];
  if (
    last &&
    last.strong === style.strong &&
    last.emphasis === style.emphasis &&
    last.code === style.code &&
    last.href === style.href
  ) {
    out[out.length - 1] = { ...last, text: last.text + text };
    return;
  }
  out.push({ text, ...style });
}

function scan(text: string, style: SpanStyle, out: MarkdownSpan[]): void {
  let buffer = '';
  let index = 0;

  const flush = (): void => {
    append(out, buffer, style);
    buffer = '';
  };

  while (index < text.length) {
    const rest = text.slice(index);

    const code = /^`([^`]+)`/.exec(rest);
    if (code) {
      flush();
      append(out, code[1], { ...style, code: true });
      index += code[0].length;
      continue;
    }

    const link = /^\[([^\]]*)\]\(([^)\s]+)\)/.exec(rest);
    if (link) {
      if (isSafeUrl(link[2])) {
        flush();
        scan(link[1], { ...style, href: link[2].trim() }, out);
        index += link[0].length;
        continue;
      }
      flush();
      append(out, link[1], style);
      index += link[0].length;
      continue;
    }

    if (!style.strong) {
      const strong = /^\*\*(?!\s)([\s\S]+?)\*\*/.exec(rest);
      if (strong) {
        flush();
        scan(strong[1], { ...style, strong: true }, out);
        index += strong[0].length;
        continue;
      }
    }

    if (!style.emphasis) {
      const emphasis = /^\*(?!\s|\*)([^*]+?)\*/.exec(rest);
      if (emphasis) {
        flush();
        scan(emphasis[1], { ...style, emphasis: true }, out);
        index += emphasis[0].length;
        continue;
      }
    }

    buffer += text[index];
    index += 1;
  }

  flush();
}

export function parseInline(text: string): readonly MarkdownSpan[] {
  const out: MarkdownSpan[] = [];
  scan(text, PLAIN, out);
  return out;
}

function isTableRow(line: string): boolean {
  return /^\s*\|/.test(line);
}

function isTableDivider(line: string): boolean {
  return /^\s*\|[\s:|-]*-[\s:|-]*\|?\s*$/.test(line);
}

function cellsOf(line: string): readonly MarkdownCell[] {
  const body = line.trim().replace(/^\|/, '').replace(/\|\s*$/, '');
  return body.split('|').map((cell) => parseInline(cell.trim()));
}

function startsBlock(line: string): boolean {
  const trimmed = line.trim();
  return trimmed === '' || BREAK.test(line) || HEADING.test(trimmed) || BULLET.test(line) || ORDERED.test(line) || isTableRow(line);
}

export function parseMarkdown(source: string | null | undefined): readonly MarkdownBlock[] {
  const lines = (source ?? '').replace(/\r\n?/g, '\n').split('\n');
  const blocks: MarkdownBlock[] = [];
  let index = 0;

  while (index < lines.length) {
    const line = lines[index];

    if (line.trim() === '' || BREAK.test(line)) {
      index += 1;
      continue;
    }

    const heading = HEADING.exec(line.trim());
    if (heading) {
      const level = Math.min(3, heading[1].length) as 1 | 2 | 3;
      blocks.push({ kind: 'heading', level, spans: parseInline(heading[2].trim()) });
      index += 1;
      continue;
    }

    if (isTableRow(line) && isTableDivider(lines[index + 1] ?? '')) {
      const head = cellsOf(line);
      index += 2;
      const rows: (readonly MarkdownCell[])[] = [];
      while (index < lines.length && isTableRow(lines[index]) && !isTableDivider(lines[index])) {
        rows.push(cellsOf(lines[index]));
        index += 1;
      }
      blocks.push({ kind: 'table', head, rows });
      continue;
    }

    const bullet = BULLET.test(line);
    if (bullet || ORDERED.test(line)) {
      const marker = bullet ? BULLET : ORDERED;
      const items: MarkdownCell[] = [];
      let current = line.replace(marker, '').trim();
      index += 1;
      while (index < lines.length) {
        const next = lines[index];
        if (next.trim() === '' || BREAK.test(next)) {
          break;
        }
        if (marker.test(next)) {
          items.push(parseInline(current));
          current = next.replace(marker, '').trim();
          index += 1;
          continue;
        }
        if (INDENTED.test(next) && !isTableRow(next)) {
          current = `${current} ${next.trim()}`;
          index += 1;
          continue;
        }
        break;
      }
      items.push(parseInline(current));
      blocks.push({ kind: 'list', ordered: !bullet, items });
      continue;
    }

    let text = line.trim();
    index += 1;
    while (index < lines.length && !startsBlock(lines[index])) {
      text = `${text} ${lines[index].trim()}`;
      index += 1;
    }
    blocks.push({ kind: 'paragraph', spans: parseInline(text) });
  }

  return blocks;
}
