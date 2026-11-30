import { useState } from 'react';
import { Alert, Button, Card, Form, Input, Typography } from 'antd';
import { api } from '../api';

interface ChangePasswordPageProps {
  onDone: () => void;
}

export default function ChangePasswordPage({ onDone }: ChangePasswordPageProps) {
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
      setError(err instanceof Error ? err.message : 'could not change password');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="centered-page">
      <Card className="password-card" bordered={false}>
        <Typography.Title level={3}>Change your password</Typography.Title>
        <Typography.Paragraph type="secondary">
          The initial password must be changed before using the portal.
        </Typography.Paragraph>
        {error ? <Alert type="error" showIcon message={error} /> : null}
        <Form layout="vertical" onFinish={submit} requiredMark={false}>
          <Form.Item
            label="Current password"
            name="current"
            rules={[{ required: true, message: 'Enter the current password' }]}
          >
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Form.Item
            label="New password"
            name="next"
            rules={[{ required: true, min: 8, message: 'Use at least 8 characters' }]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={submitting}>
            Change password
          </Button>
        </Form>
      </Card>
    </div>
  );
}
