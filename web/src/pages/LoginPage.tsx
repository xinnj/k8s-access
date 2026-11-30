import { useEffect, useState } from 'react';
import { Alert, Button, Card, Form, Input, Spin, Typography } from 'antd';
import { login, OIDC_ENABLED, redirectToSSO, type Me } from '../api';
import BrandMark from '../components/BrandMark';

interface LoginPageProps {
  onLogin: (me: Me) => void;
}

export default function LoginPage({ onLogin }: LoginPageProps) {
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (OIDC_ENABLED) {
      redirectToSSO();
    }
  }, []);

  if (OIDC_ENABLED) {
    return (
      <div className="sso-page">
        <Card className="sso-card" bordered={false}>
          <Spin size="large" />
          <Typography.Title level={2}>Redirecting to your identity provider</Typography.Title>
          <Typography.Paragraph type="secondary">
            SSO is enabled. The portal sends you to your organization&apos;s identity provider
            and returns you here after sign-in.
          </Typography.Paragraph>
        </Card>
      </div>
    );
  }

  const submit = async (values: { email: string; password: string }) => {
    setError('');
    setSubmitting(true);
    try {
      onLogin(await login(values.email, values.password));
    } catch (err) {
      setError(err instanceof Error ? err.message : 'sign in failed');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="login-shell">
      <section className="login-brand">
        <div className="brand">
          <BrandMark size={36} />
          <span>k8s-access</span>
        </div>
        <div>
          <h1>Cluster access, without the shared kubeconfig.</h1>
          <p>
            Sign in once. Download a kubeconfig. kubectl reaches only the clusters and
            namespaces your groups allow.
          </p>
          <ul className="login-points">
            <li>Local groups drive every grant</li>
            <li>No long-lived backend credentials on laptops</li>
            <li>Delete a kubeconfig without touching a cluster</li>
          </ul>
        </div>
        <div className="login-note">k8s-access · access platform</div>
      </section>
      <section className="login-panel">
        <Card className="login-card" bordered={false}>
          <Typography.Title level={3}>Sign in</Typography.Title>
          <Typography.Paragraph type="secondary">
            Local authentication is enabled for this installation.
          </Typography.Paragraph>
          {error ? <Alert type="error" showIcon message={error} className="login-alert" /> : null}
          <Form layout="vertical" onFinish={submit} requiredMark={false}>
            <Form.Item
              label="Email"
              name="email"
              rules={[{ required: true, message: 'Enter your email' }]}
            >
              <Input autoComplete="username" placeholder="admin@example.com" />
            </Form.Item>
            <Form.Item
              label="Password"
              name="password"
              rules={[{ required: true, message: 'Enter your password' }]}
            >
              <Input.Password autoComplete="current-password" />
            </Form.Item>
            <Button type="primary" htmlType="submit" block loading={submitting}>
              Sign in
            </Button>
          </Form>
        </Card>
      </section>
    </div>
  );
}
