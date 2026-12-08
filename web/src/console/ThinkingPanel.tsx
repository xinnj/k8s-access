import { useEffect, useRef } from 'react';

interface ThinkingPanelProps {
  lines: string[];
}

/**
 * The model's live progress, centered over the transcript. Plain text only and no close
 * button: Stop closes it, and it disappears when the final follow command starts.
 */
export default function ThinkingPanel({ lines }: ThinkingPanelProps) {
  const boxRef = useRef<HTMLDivElement | null>(null);

  // A long turn can overflow the panel; keep the newest purpose visible.
  useEffect(() => {
    const box = boxRef.current;
    if (box) box.scrollTop = box.scrollHeight;
  }, [lines]);

  return (
    <div
      ref={boxRef}
      className="console-thinking"
      role="status"
      aria-live="polite"
      aria-label="Thinking progress"
    >
      <div className="console-thinking-head">
        <span className="console-thinking-dots" aria-hidden="true">
          <i />
          <i />
          <i />
        </span>
        Thinking
      </div>
      {lines.length > 0 ? (
        <div className="console-thinking-body">
          {lines.map((line, index) => (
            <p key={`${index}:${line}`}>{line}</p>
          ))}
        </div>
      ) : null}
    </div>
  );
}
