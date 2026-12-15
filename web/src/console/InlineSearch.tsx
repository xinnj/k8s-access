import { useCallback, useEffect, useRef } from 'react';
import { Button, Input, Tooltip, type InputRef } from 'antd';
import { CloseOutlined, DownOutlined, SearchOutlined, UpOutlined } from '@ant-design/icons';
import type { SearchState } from './useTranscriptSearch';
import { useT } from '../i18n';

interface InlineSearchProps {
  search: SearchState;
  /** "pill" is the legacy always-visible search; "icon" is the toolbar control. */
  variant?: 'pill' | 'icon';
}

/** The shortcut shown in the icon tooltip. */
export function searchShortcutLabel(): string {
  const platform = typeof navigator !== 'undefined' ? navigator.platform : '';
  return /Mac|iPhone|iPad|iPod/.test(platform) ? '⌘F' : 'Ctrl F';
}

/**
 * The conversation search. In icon mode it is a 40×32 control in the toolbar that expands
 * into the same input/count/arrows pill. Ctrl/Cmd+F opens it; Escape clears it. Closing
 * from inside the pill returns focus to where the search was opened from.
 */
export default function InlineSearch({ search, variant = 'pill' }: InlineSearchProps) {
  const t = useT();
  const inputRef = useRef<InputRef>(null);
  const pillRef = useRef<HTMLDivElement>(null);
  // The element focus returns to when the search closes. The pill stays mounted, but the
  // close button does not, and an unmounted focused button drops focus to the body.
  const previousFocus = useRef<HTMLElement | null>(null);

  const rememberFocus = useCallback((element: Element | null) => {
    // Focus events for the search input itself must not replace the element to return to.
    if (element === inputRef.current?.input) return;
    previousFocus.current =
      element instanceof HTMLElement && element !== document.body ? element : null;
  }, []);

  const openSearch = useCallback(() => {
    rememberFocus(document.activeElement);
    search.open();
    // open() is a no-op while already open, so focus explicitly: Ctrl/Cmd+F must reach
    // the input even after focus moved to the transcript or the composer.
    inputRef.current?.focus();
  }, [rememberFocus, search.open]);

  const closeSearch = useCallback(
    (forceRestore = false) => {
      // Restore only when closing from inside the pill; Escape pressed while reading
      // elsewhere must leave that focus alone. The close button always restores: browsers
      // do not all focus a button on click.
      const restore =
        forceRestore || (pillRef.current?.contains(document.activeElement) ?? false);
      const target = previousFocus.current;
      previousFocus.current = null;
      search.close();
      if (!restore) return;
      if (target?.isConnected) {
        target.focus();
        return;
      }
      document.querySelector<HTMLElement>('.console-composer textarea')?.focus();
    },
    [search.close],
  );

  useEffect(() => {
    if (search.isOpen) inputRef.current?.focus();
  }, [search.isOpen]);

  // Ctrl/Cmd+F belongs to the search: handling it here is what lets the input remember
  // where focus came from.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'f') return;
      event.preventDefault();
      openSearch();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [openSearch]);

  // Escape clears the query even after focus has moved to a match or the transcript.
  useEffect(() => {
    if (!search.isOpen) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing) return;
      event.preventDefault();
      closeSearch();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [search.isOpen, closeSearch]);

  const hasQuery = search.query.trim() !== '';
  // Open on focus or Ctrl/Cmd+F, so the shortcut has a visible effect even before typing.
  const active = search.isOpen || hasQuery;
  const total = search.matches.length;
  const shown = total === 0 ? 0 : search.current + 1;

  const pill = (
    <div
      ref={pillRef}
      className={`console-search-pill${active ? ' active' : ''}`}
      role="search"
      onPointerDown={() => {
        // Runs before the input takes focus, so this is the element to return to.
        if (document.activeElement !== inputRef.current?.input) {
          rememberFocus(document.activeElement);
        }
      }}
    >
      <Input
        ref={inputRef}
        aria-label={t.inlineSearch.search}
        placeholder={t.inlineSearch.placeholder}
        prefix={<SearchOutlined />}
        variant="borderless"
        value={search.query}
        onChange={(event) => search.setQuery(event.target.value)}
        onFocus={(event) => {
          // Tab can reach the input without a pointerdown.
          if (event.relatedTarget instanceof HTMLElement) rememberFocus(event.relatedTarget);
          search.open();
        }}
        onBlur={() => {
          // With nothing typed, leaving the pill folds it back to its closed state; the
          // click that took focus already chose where focus goes.
          if (!hasQuery) search.close();
        }}
        onKeyDown={(event) => {
          if (event.key !== 'Enter') return;
          event.preventDefault();
          if (event.shiftKey) search.previous();
          else search.next();
        }}
        allowClear={false}
      />
      {hasQuery ? (
        <>
          <span className="console-search-count" aria-live="polite">
            {shown} / {total}
          </span>
          <Button
            aria-label={t.inlineSearch.previous}
            size="small"
            type="text"
            icon={<UpOutlined />}
            onClick={search.previous}
          />
          <Button
            aria-label={t.inlineSearch.next}
            size="small"
            type="text"
            icon={<DownOutlined />}
            onClick={search.next}
          />
          <Button
            aria-label={t.inlineSearch.close}
            size="small"
            type="text"
            icon={<CloseOutlined />}
            onClick={() => closeSearch(true)}
          />
        </>
      ) : null}
    </div>
  );

  if (variant === 'icon') {
    if (!active) {
      return (
        <div className="console-search-wrap">
          <Tooltip title={t.inlineSearch.tooltip(searchShortcutLabel())}>
            <button
              type="button"
              className="console-search-button"
              aria-label={t.inlineSearch.placeholder}
              onClick={openSearch}
            >
              <SearchOutlined />
            </button>
          </Tooltip>
        </div>
      );
    }
    return <div className="console-search-wrap open">{pill}</div>;
  }

  return pill;
}
