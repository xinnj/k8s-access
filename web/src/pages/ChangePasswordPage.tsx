import { useState } from 'react';
import { Alert, Button, Card, Form, Input, Typography } from 'antd';
import { api } from '../api';
import LanguageSwitcher from '../components/LanguageSwitcher';
import { useT } from '../i18n';

interface ChangePasswordPageProps {
  onDone: () => void;
}

export default function ChangePasswordPage({ onDone }: ChangePasswordPageProps) {
  const t = useT();
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const submit = async (values: { current: string; next: string }) => {
    setError('');
    setSubmitting(true);
    try {
      await api<void>('/api/v1/me/password', {
        method: 'POST',
        body: JSON.stringify({
          current_password: values.current,
          new_password: values.next,
        }),
      });
      onDone();
    } catch (err) {
      setError(err instanceof Error ? err.message : t.changePassword.failed);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="centered-page">
      <div className="login-language"><LanguageSwitcher /></div>
      <Card className="password-card" bordered={false}>
        <Typography.Title level={3}>{t.changePassword.title}</Typography.Title>
        <Typography.Paragraph type="secondary">
          {t.changePassword.intro}
        </Typography.Paragraph>
        {error ? <Alert type="error" showIcon message={error} /> : null}
        <Form layout="vertical" onFinish={submit} requiredMark={false}>
          <Form.Item
            label={t.changePassword.current}
            name="current"
            rules={[{ required: true, message: t.changePassword.currentRequired }]}
          >
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Form.Item
            label={t.changePassword.next}
            name="next"
            rules={[{ required: true, min: 8, message: t.changePassword.nextRule }]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={submitting}>
            {t.changePassword.submit}
          </Button>
        </Form>
      </Card>
    </div>
  );
}
