import { useMemo, type ReactNode } from 'react';
import { Button, message } from 'antd';
import {
  parseInline,
  parseMarkdown,
  type MdAlign,
  type MdBlock,
  type MdInline,
  type MdList,
} from './markdown';
import { countOccurrences } from './highlight';
import { useT } from '../i18n';
import MarkedText from './MarkedText';

interface MarkdownProps {
  source: string;
  /** Search term to mark inside the prose, or ''. */
  highlight?: string;
  /** The occurrence of the term to mark as active, if it is in this message. */
  activeOccurrence?: number | null;
}

/**
 * Walks the rendered text in order so each hit gets its global occurrence number. The
 * numbering must match the message text the search index counted, which is the blocks in
 * order; headings, list items and code all advance the cursor.
 */
class MarkCursor {
  private index = 0;

  constructor(
    private readonly term: string,
    private readonly active: number | null,
  ) {}

  render(text: string): ReactNode {
    if (this.term.trim() === '') return text;
    const first = this.index;
    this.index += countOccurrences(text, this.term);
    return (
      <MarkedText
        text={text}
        term={this.term}
        firstOccurrence={first}
        active={this.active}
      />
    );
  }
}

/**
 * Renders assistant prose from the restricted-markdown token list. It never builds an HTML
 * string and never uses dangerouslySetInnerHTML, so model output cannot inject markup; a
 * `<img onerror=…>` arrives as text and React escapes it.
 */
export default function Markdown({
  source,
  highlight = '',
  activeOccurrence = null,
}: MarkdownProps) {
  const blocks = useMemo(() => parseMarkdown(source), [source]);
  // A fresh cursor each render: it counts hits in render order, so it must not persist.
  const cursor = new MarkCursor(highlight, activeOccurrence);

  return (
    <div className="md">
      {blocks.map((block, index) => (
        <Block key={index} block={block} cursor={cursor} />
      ))}
    </div>
  );
}

function Block({ block, cursor }: { block: MdBlock; cursor: MarkCursor }) {
  const t = useT();
  switch (block.kind) {
    case 'heading':
      return <h4 className="md-heading">{cursor.render(block.text ?? '')}</h4>;
    case 'ul':
    case 'ol':
      return <ListBlock list={block} cursor={cursor} />;
    case 'table':
      return (
        <div className="md-table-wrap">
          <table className="md-table">
            <thead>
              <tr>
                {block.header.map((cell, index) => (
                  <th key={index} style={alignStyle(block.align[index])}>
                    {inline(cell, cursor)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((row, rowIndex) => (
                <tr key={rowIndex}>
                  {row.map((cell, cellIndex) => (
                    <td key={cellIndex} style={alignStyle(block.align[cellIndex])}>
                      {inline(cell, cursor)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    case 'code':
      return (
        <div className="md-code">
          <div className="md-code-head">
            <span>{block.lang || 'text'}</span>
            <Button
              size="small"
              type="link"
              onClick={() => {
                void navigator.clipboard
                  .writeText(block.text ?? '')
                  .then(() => message.success(t.common.copied))
                  .catch(() => undefined);
              }}
            >
              {t.common.copy}
            </Button>
          </div>
          <pre>
            <code>{cursor.render(block.text ?? '')}</code>
          </pre>
        </div>
      );
    default:
      return <p className="md-para">{inline(block.text ?? '', cursor)}</p>;
  }
}

/** A list and its nested children. Cells are visited parent-first, then children. */
function ListBlock({ list, cursor }: { list: MdList; cursor: MarkCursor }) {
  const items = list.items.map((item, index) => (
    <li key={index}>
      {inline(item.text, cursor)}
      {item.children?.map((child, childIndex) => (
        <ListBlock key={childIndex} list={child} cursor={cursor} />
      ))}
    </li>
  ));
  if (list.kind === 'ol') {
    return (
      <ol className="md-list" start={list.start}>
        {items}
      </ol>
    );
  }
  return <ul className="md-list">{items}</ul>;
}

function alignStyle(align: MdAlign): { textAlign: 'left' | 'center' | 'right' } | undefined {
  return align ? { textAlign: align } : undefined;
}

function inline(text: string, cursor: MarkCursor) {
  return parseInline(text).map((part: MdInline, index: number) => {
    if (part.kind === 'code') return <code key={index}>{cursor.render(part.text)}</code>;
    if (part.kind === 'strong') return <strong key={index}>{cursor.render(part.text)}</strong>;
    if (part.kind === 'em') return <em key={index}>{cursor.render(part.text)}</em>;
    return <span key={index}>{cursor.render(part.text)}</span>;
  });
}
