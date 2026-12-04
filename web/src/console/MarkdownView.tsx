import { useMemo } from 'react';
import { Button, message } from 'antd';
import { parseInline, parseMarkdown, type MdBlock, type MdInline } from './markdown';

/**
 * Renders assistant prose from the restricted-markdown token list. It never builds an HTML
 * string and never uses dangerouslySetInnerHTML, so model output cannot inject markup; a
 * `<img onerror=…>` arrives as text and React escapes it.
 */
export default function Markdown({ source }: { source: string }) {
  const blocks = useMemo(() => parseMarkdown(source), [source]);

  return (
    <div className="md">
      {blocks.map((block, index) => (
        <Block key={index} block={block} />
      ))}
    </div>
  );
}

function Block({ block }: { block: MdBlock }) {
  switch (block.kind) {
    case 'heading':
      return <h4 className="md-heading">{inline(block.text)}</h4>;
    case 'ul':
      return (
        <ul className="md-list">
          {block.items.map((item, index) => (
            <li key={index}>{inline(item)}</li>
          ))}
        </ul>
      );
    case 'ol':
      return (
        <ol className="md-list">
          {block.items.map((item, index) => (
            <li key={index}>{inline(item)}</li>
          ))}
        </ol>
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
                  .writeText(block.text)
                  .then(() => message.success('Copied.'))
                  .catch(() => undefined);
              }}
            >
              Copy
            </Button>
          </div>
          <pre>
            <code>{block.text}</code>
          </pre>
        </div>
      );
    default:
      return <p className="md-para">{inline(block.text)}</p>;
  }
}

function inline(text: string) {
  return parseInline(text).map((part: MdInline, index: number) => {
    if (part.kind === 'code') return <code key={index}>{part.text}</code>;
    if (part.kind === 'strong') return <strong key={index}>{part.text}</strong>;
    if (part.kind === 'em') return <em key={index}>{part.text}</em>;
    return <span key={index}>{part.text}</span>;
  });
}
