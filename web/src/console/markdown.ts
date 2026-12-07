// Restricted markdown for assistant prose (D38). The parser returns a token list and the
// component renders React elements from it, so no HTML string is ever built and raw HTML
// in model output is shown as literal text. The allowlist is: fenced code, inline code,
// bold, italic, bullet and numbered lists, headings, and pipe tables. Links, images and
// raw HTML are deliberately not rendered.

export type MdAlign = 'left' | 'center' | 'right' | null;

/** One list item: its text, plus any lists nested under it. */
export type MdListItem = { text: string; children?: MdList[] };

export type MdList = {
  kind: 'ul' | 'ol';
  items: MdListItem[];
  /** The first number of an ordered list; omitted when it starts at 1. */
  start?: number;
};

export type MdBlock =
  | { kind: 'para'; text: string }
  | { kind: 'heading'; text: string }
  | MdList
  | { kind: 'code'; text: string; lang: string }
  | { kind: 'table'; header: string[]; align: MdAlign[]; rows: string[][] };

export type MdInline = { kind: 'text' | 'code' | 'strong' | 'em'; text: string };

const FENCE = /^```(.*)$/;
const HEADING = /^#{1,6}\s+(.*)$/;
// Leading whitespace is the nesting level; the marker chooses the list kind.
const LIST_ITEM = /^([ \t]*)([-*]|\d+[.)])\s+(.*)$/;
const SEPARATOR_CELL = /^:?-{3,}:?$/;

function indentWidth(whitespace: string): number {
  let width = 0;
  for (const ch of whitespace) width += ch === '\t' ? 4 : 1;
  return width;
}

/** One open list: its marker indentation and the item whose children hold it. */
type ListFrame = {
  indent: number;
  list: MdList;
  /** Unset for a list at the top level of the message. */
  parentItem?: MdListItem;
};

/** Splits one table row on pipes, dropping the optional outer pipes. */
function splitTableRow(line: string): string[] {
  let text = line.trim();
  if (text.startsWith('|')) text = text.slice(1);
  if (text.endsWith('|')) text = text.slice(0, -1);
  return text.split('|').map((cell) => cell.trim());
}

/** The alignment row under a header, or null when the line is not one. */
function tableAlignments(line: string): MdAlign[] | null {
  if (!line.includes('|')) return null;
  const cells = splitTableRow(line);
  if (cells.length === 0) return null;
  const align: MdAlign[] = [];
  for (const cell of cells) {
    if (!SEPARATOR_CELL.test(cell)) return null;
    if (cell.startsWith(':') && cell.endsWith(':')) align.push('center');
    else if (cell.endsWith(':')) align.push('right');
    else if (cell.startsWith(':')) align.push('left');
    else align.push(null);
  }
  return align;
}

export function parseMarkdown(source: string): MdBlock[] {
  const lines = source.replace(/\r\n/g, '\n').split('\n');
  const blocks: MdBlock[] = [];
  let paragraph: string[] = [];
  // The lists currently open, outermost first. Each list is appended to `blocks` (top
  // level) or to its parent item's `children` the moment it starts, then filled in place.
  const listStack: ListFrame[] = [];

  const flushParagraph = () => {
    if (paragraph.length > 0) {
      blocks.push({ kind: 'para', text: paragraph.join('\n').trim() });
      paragraph = [];
    }
  };
  const flushList = () => {
    listStack.length = 0;
  };
  const flushAll = () => {
    flushParagraph();
    flushList();
  };

  const newList = (kind: 'ul' | 'ol', start?: number): MdList => {
    const list: MdList = { kind, items: [] };
    if (kind === 'ol' && start !== undefined && start !== 1) list.start = start;
    return list;
  };
  const startRootList = (kind: 'ul' | 'ol', indent: number, start?: number): ListFrame => {
    const list = newList(kind, start);
    blocks.push(list);
    return { indent, list };
  };
  const startChildList = (
    parentItem: MdListItem,
    kind: 'ul' | 'ol',
    indent: number,
    start?: number,
  ): ListFrame => {
    const list = newList(kind, start);
    if (!parentItem.children) parentItem.children = [];
    parentItem.children.push(list);
    return { indent, list, parentItem };
  };
  const appendItem = (frame: ListFrame, text: string) => {
    frame.list.items.push({ text });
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

    // A table is a header row followed by an alignment row with the same width. Body rows
    // run until a blank line or a line without a pipe.
    const header = line.includes('|') ? splitTableRow(line) : [];
    const align = header.length > 0 && i + 1 < lines.length ? tableAlignments(lines[i + 1]) : null;
    if (align && align.length === header.length) {
      flushAll();
      i += 1;
      const rows: string[][] = [];
      while (i + 1 < lines.length) {
        const next = lines[i + 1];
        if (next.trim() === '' || !next.includes('|')) break;
        i += 1;
        const cells = splitTableRow(next);
        rows.push(header.map((_, index) => cells[index] ?? ''));
      }
      blocks.push({ kind: 'table', header, align, rows });
      continue;
    }

    const heading = HEADING.exec(line);
    if (heading) {
      flushAll();
      blocks.push({ kind: 'heading', text: heading[1].trim() });
      continue;
    }

    const marker = LIST_ITEM.exec(line);
    if (marker) {
      flushParagraph();
      const indent = indentWidth(marker[1]);
      const kind: 'ul' | 'ol' = marker[2].length === 1 ? 'ul' : 'ol';
      const ordered = /^\d+/.exec(marker[2]);
      const start = ordered ? Number(ordered[0]) : undefined;
      // Close every list this item is not nested under.
      while (listStack.length > 0 && indent < listStack[listStack.length - 1].indent) {
        listStack.pop();
      }
      let top = listStack[listStack.length - 1];
      if (!top) {
        listStack.push(startRootList(kind, indent, start));
      } else if (indent > top.indent) {
        const parentItem = top.list.items[top.list.items.length - 1];
        listStack.push(startChildList(parentItem, kind, indent, start));
      } else if (top.list.kind !== kind) {
        // A different marker at one level starts a new list under the same parent.
        listStack.pop();
        const parent = listStack[listStack.length - 1];
        listStack.push(
          parent
            ? startChildList(parent.list.items[parent.list.items.length - 1], kind, indent, start)
            : startRootList(kind, indent, start),
        );
      }
      top = listStack[listStack.length - 1];
      appendItem(top, marker[3].trim());
      continue;
    }

    // An indented line under the current item continues that item.
    const indent = indentWidth(/^[ \t]*/.exec(line)?.[0] ?? '');
    const open = listStack[listStack.length - 1];
    if (open && indent > open.indent) {
      const lastItem = open.list.items[open.list.items.length - 1];
      lastItem.text = `${lastItem.text} ${line.trim()}`;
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
