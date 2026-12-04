// Restricted markdown for assistant prose (D38). The parser returns a token list and the
// component renders React elements from it, so no HTML string is ever built and raw HTML
// in model output is shown as literal text. The allowlist is: fenced code, inline code,
// bold, italic, bullet and numbered lists, and headings. Links, images, tables and raw
// HTML are deliberately not rendered.

export type MdBlock =
  | { kind: 'para'; text: string }
  | { kind: 'heading'; text: string }
  | { kind: 'ul'; items: string[] }
  | { kind: 'ol'; items: string[] }
  | { kind: 'code'; text: string; lang: string };

export type MdInline = { kind: 'text' | 'code' | 'strong' | 'em'; text: string };

const FENCE = /^```(.*)$/;
const HEADING = /^#{1,6}\s+(.*)$/;
const BULLET = /^[-*]\s+(.*)$/;
const NUMBERED = /^\d+[.)]\s+(.*)$/;

export function parseMarkdown(source: string): MdBlock[] {
  const lines = source.replace(/\r\n/g, '\n').split('\n');
  const blocks: MdBlock[] = [];
  let paragraph: string[] = [];
  let list: { ordered: boolean; items: string[] } | null = null;

  const flushParagraph = () => {
    if (paragraph.length > 0) {
      blocks.push({ kind: 'para', text: paragraph.join('\n').trim() });
      paragraph = [];
    }
  };
  const flushList = () => {
    if (list) {
      blocks.push(list.ordered ? { kind: 'ol', items: list.items } : { kind: 'ul', items: list.items });
      list = null;
    }
  };
  const flushAll = () => {
    flushParagraph();
    flushList();
  };

  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    const fence = FENCE.exec(line);
    if (fence) {
      // A fenced block is copied verbatim: a "#" or "*" inside it is code, not markup.
      flushAll();
      const lang = fence[1].trim();
      const body: string[] = [];
      i += 1;
      while (i < lines.length && !lines[i].startsWith('```')) {
        body.push(lines[i]);
        i += 1;
      }
      blocks.push({ kind: 'code', text: body.join('\n'), lang });
      continue;
    }

    if (line.trim() === '') {
      flushAll();
      continue;
    }

    const heading = HEADING.exec(line);
    if (heading) {
      flushAll();
      blocks.push({ kind: 'heading', text: heading[1].trim() });
      continue;
    }

    const bullet = BULLET.exec(line);
    if (bullet) {
      flushParagraph();
      if (!list || list.ordered) {
        flushList();
        list = { ordered: false, items: [] };
      }
      list.items.push(bullet[1].trim());
      continue;
    }

    const numbered = NUMBERED.exec(line);
    if (numbered) {
      flushParagraph();
      if (!list || !list.ordered) {
        flushList();
        list = { ordered: true, items: [] };
      }
      list.items.push(numbered[1].trim());
      continue;
    }

    flushList();
    paragraph.push(line);
  }
  flushAll();

  // Collapse empty paragraphs produced by trailing blank lines.
  return blocks.filter((block) => block.kind !== 'para' || block.text !== '');
}

/** Scans inline spans. Bold is matched before italic so `**x**` is not `*` + `*x*` + `*`. */
export function parseInline(source: string): MdInline[] {
  const parts: MdInline[] = [];
  let rest = source;

  const push = (kind: MdInline['kind'], text: string) => {
    if (text === '') return;
    const last = parts[parts.length - 1];
    if (kind === 'text' && last && last.kind === 'text') {
      last.text += text;
      return;
    }
    parts.push({ kind, text });
  };

  while (rest.length > 0) {
    const code = rest.indexOf('`');
    const strong = rest.indexOf('**');
    const em = rest.indexOf('*');
    // The earliest opener wins; code has priority when two start at the same place.
    const candidates = [code, strong, em].filter((at) => at !== -1);
    if (candidates.length === 0) {
      push('text', rest);
      break;
    }
    const at = Math.min(...candidates);
    if (at > 0) {
      push('text', rest.slice(0, at));
      rest = rest.slice(at);
      continue;
    }
    if (rest.startsWith('`')) {
      const end = rest.indexOf('`', 1);
      if (end === -1) {
        push('text', rest);
        break;
      }
      push('code', rest.slice(1, end));
      rest = rest.slice(end + 1);
      continue;
    }
    if (rest.startsWith('**')) {
      const end = rest.indexOf('**', 2);
      if (end === -1) {
        push('text', rest);
        break;
      }
      push('strong', rest.slice(2, end));
      rest = rest.slice(end + 2);
      continue;
    }
    // A single asterisk.
    const end = rest.indexOf('*', 1);
    if (end === -1) {
      push('text', rest);
      break;
    }
    push('em', rest.slice(1, end));
    rest = rest.slice(end + 1);
  }

  return parts.length > 0 ? parts : [{ kind: 'text', text: '' }];
}
