import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Button, message } from 'antd';
import { copyText } from '../api';
import { useT } from '../i18n';
import { isAtBottom } from './followScroll';
import MarkedText from './MarkedText';

interface OutputBodyProps {
  /** The pre-formatted text the box shows. */
  text: string;
  /** Search forces a matching body open; the toggle collapses it again by hand. */
  forceOpen?: boolean;
  /** The search term to mark inside the text, already trimmed. */
  highlight?: string;
  /** Index of this text's first hit within the whole search item (a card may show a
   * summary before its body, which the search counts first). */
  firstOccurrence?: number;
  /** The hit to focus, relative to this text. */
  activeOccurrence?: number | null;
  /** Shown in place of the text when it is empty. */
  emptyLabel?: string;
  /** Open before the reader touches the toggle (a running log search). */
  defaultOpen?: boolean;
  /** Follow the box's own bottom as the text grows (a live follow). */
  follow?: boolean;
  /** Whether Copy output applies; defaults to the text being non-empty. */
  copyable?: boolean;
  /** The text Copy takes; defaults to `text`. */
  copyValue?: string;
  /** Rendered before the actions in the card footer (bytes, read-by-AI note). */
  leading?: ReactNode;
  /** Extra actions before Copy in the footer (Ask the AI about this). */
  actions?: ReactNode;
  /** The reader's own Expand made a sideways-cut box need the card's full width. */
  onWideChange?: (wide: boolean) => void;
}

/**
 * The output box and its actions, shared by the command and log search cards. Expand
 * is only useful when the collapsed box actually hides part of the output; both axes
 * are measured and the last result is kept while the reader has the box expanded, so
 * the link stays available as Collapse. A reader who expands a sideways-cut box gets a
 * wider card, not wrapped lines: the `pre` formatting is the point of this output.
 * Only the reader's own Expand widens the card out of the 960 column; a search-forced
 * open or a running log search keeps the conversation's edges.
 */
export default function OutputBody({
  text,
  forceOpen = false,
  highlight = '',
  firstOccurrence = 0,
  activeOccurrence = null,
  emptyLabel,
  defaultOpen = false,
  follow = false,
  copyable,
  copyValue,
  leading,
  actions,
  onWideChange,
}: OutputBodyProps) {
  const t = useT();
  // null means "follow the default": the reader has not pinned a choice, so a running
  // log search opens and folds when it finishes without overriding a manual toggle.
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  const expanded = forceOpen || (userOpen ?? defaultOpen);
  const outRef = useRef<HTMLDivElement | null>(null);
  const [clipped, setClipped] = useState({ vertical: false, horizontal: false });

  // Search forces a matching body open in the same render, so its mark is in the DOM
  // before the transcript tries to scroll to it. While the reader has it expanded, keep
  // the collapsed measurement: measuring the open box would hide Collapse again.
  useEffect(() => {
    if (userOpen === true || forceOpen) return;
    const box = outRef.current;
    if (!box) return;
    const measure = () =>
      setClipped({
        vertical: box.scrollHeight > box.clientHeight + 1,
        horizontal: box.scrollWidth > box.clientWidth + 1,
      });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, [expanded, userOpen, forceOpen, text]);

  const hidden = clipped.vertical || clipped.horizontal;
  const wide = userOpen === true && clipped.horizontal;
  // The card owns the width class, so the Expand click must widen it before the browser
  // paints. A passive effect would let the reader (and the tests) see the old width for
  // one frame.
  useLayoutEffect(() => {
    onWideChange?.(wide);
  }, [wide, onWideChange]);

  const term = highlight.trim();
  // The output box follows its own bottom while the reader stays at the bottom. A live
  // follow starts following; every other stored card opens at its top.
  const followBottom = useRef(follow);
  useEffect(() => {
    const box = outRef.current;
    if (!box || !followBottom.current) return;
    box.scrollTop = box.scrollHeight;
  }, [text, expanded]);

  const canCopy = (copyable ?? true) && text !== '';

  return (
    <>
      <div
        className={`cmd-out${expanded ? ' open' : ''}`}
        ref={outRef}
        // Scrolling up detaches from the end; returning to the bottom re-attaches.
        onScroll={(event) => {
          const box = event.currentTarget;
          followBottom.current = isAtBottom(box.scrollTop, box.scrollHeight, box.clientHeight);
        }}
      >
        <pre>
          {text ? (
            <MarkedText
              text={text}
              term={term}
              firstOccurrence={firstOccurrence}
              active={activeOccurrence}
            />
          ) : (
            emptyLabel ?? t.output.noOutput
          )}
        </pre>
      </div>
      <div className="cmd-foot">
        {leading}
        <span className="cmd-acts">
          {actions}
          {canCopy ? (
            <Button
              size="small"
              type="link"
              onClick={() => {
                // The output is the artifact people take out of a card.
                void copyText(copyValue ?? text)
                  .then(() => message.success(t.output.copied))
                  .catch(() => message.error(t.output.copyFailed));
              }}
            >
              {t.output.copyOutput}
            </Button>
          ) : null}
          {hidden ? (
            <Button
              size="small"
              type="link"
              aria-expanded={expanded}
              onClick={() => setUserOpen(!expanded)}
            >
              {expanded ? t.output.collapse : t.output.expand}
            </Button>
          ) : null}
        </span>
      </div>
    </>
  );
}
