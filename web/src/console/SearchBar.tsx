import { useEffect, useRef } from 'react';
import { Button, Input, type InputRef } from 'antd';
import { CloseOutlined, DownOutlined, SearchOutlined, UpOutlined } from '@ant-design/icons';

interface SearchBarProps {
  query: string;
  onQuery: (query: string) => void;
  current: number;
  total: number;
  onNext: () => void;
  onPrevious: () => void;
  onClose: () => void;
}

/** In-conversation search. Opens from the title-bar magnifier or Ctrl/Cmd+F. */
export default function SearchBar({
  query,
  onQuery,
  current,
  total,
  onNext,
  onPrevious,
  onClose,
}: SearchBarProps) {
  const inputRef = useRef<InputRef>(null);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  // Escape dismisses the bar even after focus moves to a match or the transcript.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing) return;
      event.preventDefault();
      onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);

  const shown = total === 0 ? 0 : current + 1;

  return (
    <div className="console-search" role="search">
      <Input
        ref={inputRef}
        aria-label="Search this conversation"
        prefix={<SearchOutlined />}
        placeholder="Search this conversation"
        value={query}
        onChange={(event) => onQuery(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === 'Enter') {
            event.preventDefault();
            if (event.shiftKey) onPrevious();
            else onNext();
          }
        }}
        allowClear={false}
      />
      <span className="console-search-count" aria-live="polite">
        {shown} / {total}
      </span>
      <Button aria-label="Previous match" size="small" icon={<UpOutlined />} onClick={onPrevious} />
      <Button aria-label="Next match" size="small" icon={<DownOutlined />} onClick={onNext} />
      <Button aria-label="Close search" size="small" type="text" icon={<CloseOutlined />} onClick={onClose} />
    </div>
  );
}
