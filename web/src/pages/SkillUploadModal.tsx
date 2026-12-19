import { useEffect, useState } from 'react';
import { Alert, Button, Input, Modal, Radio } from 'antd';
import type { SkillUploadInput } from '../api';
import { useT } from '../i18n';

interface SkillUploadModalProps {
  open: boolean;
  mode: 'create' | 'replace';
  skillName?: string;
  onCancel: () => void;
  onSubmit: (input: SkillUploadInput) => Promise<void>;
}

/**
 * One upload dialog for pasted Markdown and .md/.zip bundles. Upload never chooses a
 * scope or a cluster; those live on the skill settings page and the Clusters page.
 */
export default function SkillUploadModal({
  open,
  mode,
  skillName = '',
  onCancel,
  onSubmit,
}: SkillUploadModalProps) {
  const t = useT();
  const [tab, setTab] = useState<'paste' | 'file'>('paste');
  const [content, setContent] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!open) return;
    setTab('paste');
    setContent('');
    setFile(null);
    setError('');
    setSaving(false);
  }, [open, mode, skillName]);

  const submit = async () => {
    let input: SkillUploadInput;
    if (tab === 'paste') {
      if (content.trim() === '') {
        setError(t.skills.contentRequired);
        return;
      }
      input = { content };
    } else {
      if (!file) {
        setError(t.skills.contentRequired);
        return;
      }
      input = { file };
    }
    setSaving(true);
    setError('');
    try {
      await onSubmit(input);
    } catch (err) {
      setError(err instanceof Error ? err.message : t.skills.uploadFailed);
    } finally {
      setSaving(false);
    }
  };

  const title = mode === 'replace' ? t.skills.replaceTitle(skillName) : t.skills.uploadTitle;
  const subtitle = mode === 'replace' ? t.skills.replaceSubtitle : t.skills.uploadSubtitle;

  return (
    <Modal
      open={open}
      onCancel={onCancel}
      title={title}
      width={680}
      destroyOnClose
      footer={
        <div className="skill-upload-footer">
          <span className="skill-upload-footer-note">{t.skills.uploadSubtitle}</span>
          <div className="skill-upload-footer-buttons">
            <Button onClick={onCancel}>{t.skills.cancel}</Button>
            <Button type="primary" loading={saving} onClick={() => void submit()}>
              {mode === 'replace' ? t.skills.replace : t.skills.addSkill}
            </Button>
          </div>
        </div>
      }
    >
      <p className="skill-upload-subtitle">{subtitle}</p>
      {error ? <Alert type="error" showIcon message={error} className="skill-upload-error" /> : null}
      <Radio.Group
        value={tab}
        onChange={(event) => setTab(event.target.value as 'paste' | 'file')}
        optionType="button"
        buttonStyle="solid"
        className="skill-upload-tabs"
        options={[
          { label: t.skills.pasteTab, value: 'paste' },
          { label: t.skills.fileTab, value: 'file' },
        ]}
      />
      {tab === 'paste' ? (
        <Input.TextArea
          aria-label={t.skills.pasteLabel}
          className="skill-upload-textarea"
          rows={10}
          value={content}
          onChange={(event) => setContent(event.target.value)}
          placeholder={'---\nname: my-skill\ndescription: What this skill helps with.\n---\n\nInstructions...'}
        />
      ) : (
        <label className="skill-upload-drop">
          <span className="skill-upload-drop-title">{t.skills.dropTitle}</span>
          <span className="skill-upload-drop-sub">{t.skills.dropSub}</span>
          <input
            type="file"
            accept=".zip,.md"
            aria-label={t.skills.fileLabel}
            onChange={(event) => setFile(event.target.files?.[0] ?? null)}
          />
          {file ? <span className="skill-upload-file">{file.name}</span> : null}
        </label>
      )}
      <p className="skill-upload-hint">{t.skills.helper}</p>
      <div className="skill-upload-note">{t.skills.note}</div>
    </Modal>
  );
}
