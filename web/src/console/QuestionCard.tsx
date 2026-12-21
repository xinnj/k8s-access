import { useEffect, useRef, useState } from 'react';
import { Button } from 'antd';
import { useT } from '../i18n';

interface QuestionCardProps {
  question: string;
  options?: string[];
  busy?: boolean;
  onAnswer: (answer: string) => void;
}

/**
 * The assistant's ask_user question, waiting for the user's answer. Every option,
 * including "Other", is one full-width radio row; the Other row holds the inline text
 * input. The card waits with no timer: until the user answers, clicks Stop, or closes
 * the tab. Picking a radio chooses the answer; typing in Other selects the Other radio.
 */
export default function QuestionCard({
  question,
  options = [],
  busy = false,
  onAnswer,
}: QuestionCardProps) {
  const t = useT();
  const otherIndex = options.length;
  const hasOptions = options.length > 0;
  const [selected, setSelected] = useState<number | null>(hasOptions ? 0 : otherIndex);
  const [otherText, setOtherText] = useState('');
  const otherInput = useRef<HTMLInputElement | null>(null);
  const cardRef = useRef<HTMLDivElement | null>(null);

  // A new question resets the choice; without options the Other row is the only way in.
  useEffect(() => {
    setSelected(hasOptions ? 0 : otherIndex);
    setOtherText('');
    cardRef.current?.focus();
  }, [question, hasOptions, otherIndex]);

  const answer = selected === otherIndex ? otherText.trim() : selected === null ? '' : (options[selected] ?? '');
  const canAnswer = !busy && answer !== '';

  const submit = () => {
    if (!canAnswer) return;
    onAnswer(answer);
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    // The digit shortcut must not fire while the user types a number in Other.
    if ((event.target as HTMLElement).tagName === 'INPUT' && (event.target as HTMLInputElement).type !== 'radio') {
      return;
    }
    if (event.key >= '1' && event.key <= '9') {
      const index = Number(event.key) - 1;
      if (index < options.length) {
        event.preventDefault();
        setSelected(index);
      }
    }
  };

  return (
    <div
      className="console-question"
      role="group"
      aria-label={t.questionCard.aria}
      tabIndex={-1}
      ref={cardRef}
      onKeyDown={onKeyDown}
    >
      <div className="console-question-title">{t.questionCard.title}</div>
      <div className="console-question-text">{question}</div>
      <div className="console-question-options">
        {options.map((option, index) => (
          <label
            key={option}
            className={`console-question-option${selected === index ? ' selected' : ''}`}
          >
            <input
              type="radio"
              name="console-question"
              checked={selected === index}
              disabled={busy}
              onChange={() => setSelected(index)}
            />
            <span className="console-question-option-label">{option}</span>
          </label>
        ))}
        <label
          className={`console-question-option other${selected === otherIndex ? ' selected' : ''}`}
        >
          <input
            type="radio"
            name="console-question"
            checked={selected === otherIndex}
            disabled={busy}
            onChange={() => {
              setSelected(otherIndex);
              otherInput.current?.focus();
            }}
          />
          <span className="console-question-option-label other">{t.questionCard.other}</span>
          <input
            ref={otherInput}
            className="console-question-other-input"
            aria-label={t.questionCard.otherInputAria}
            placeholder={t.questionCard.otherPlaceholder}
            value={otherText}
            disabled={busy}
            onChange={(event) => {
              setOtherText(event.target.value);
              setSelected(otherIndex);
            }}
            onFocus={() => setSelected(otherIndex)}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault();
                submit();
              }
            }}
          />
        </label>
      </div>
      <div className="console-question-actions">
        <Button type="primary" loading={busy} disabled={!canAnswer} onClick={submit}>
          {t.questionCard.answer}
        </Button>
      </div>
    </div>
  );
}
