import { useEffect, useState } from 'react';
import { Alert, Button, Card, Form, Input, Spin, Typography } from 'antd';
import { login, OIDC_ENABLED, redirectToSSO, type Me } from '../api';
import BrandMark from '../components/BrandMark';
import LanguageSwitcher from '../components/LanguageSwitcher';
import { useT } from '../i18n';

interface LoginPageProps {
  onLogin: (me: Me) => void;
}

export default function LoginPage({ onLogin }: LoginPageProps) {
  const t = useT();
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
          <Typography.Title level={2}>{t.login.ssoTitle}</Typography.Title>
          <Typography.Paragraph type="secondary">
            {t.login.ssoBody}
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
      setError(err instanceof Error ? err.message : t.login.signInFailed);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="login-shell">
      <div className="login-language"><LanguageSwitcher /></div>
      <section className="login-brand">
        <div className="brand">
          <BrandMark size={36} />
          <span>k8s-access</span>
        </div>
        <div>
          <h1>{t.login.headline}</h1>
          <p>
            {t.login.intro}
          </p>
          <ul className="login-points">
            <li>{t.login.point1}</li>
            <li>{t.login.point2}</li>
            <li>{t.login.point3}</li>
          </ul>
        </div>
        <div className="login-note">{t.login.note}</div>
      </section>
      <section className="login-panel">
        <Card className="login-card" bordered={false}>
          <Typography.Title level={3}>{t.login.signIn}</Typography.Title>
          <Typography.Paragraph type="secondary">
            {t.login.localAuth}
          </Typography.Paragraph>
          {error ? <Alert type="error" showIcon message={error} className="login-alert" /> : null}
          <Form layout="vertical" onFinish={submit} requiredMark={false}>
            <Form.Item
              label={t.login.email}
              name="email"
              rules={[{ required: true, message: t.login.emailRequired }]}
            >
              <Input autoComplete="username" placeholder="admin@example.com" />
            </Form.Item>
            <Form.Item
              label={t.login.password}
              name="password"
              rules={[{ required: true, message: t.login.passwordRequired }]}
            >
              <Input.Password autoComplete="current-password" />
            </Form.Item>
            <Button type="primary" htmlType="submit" block loading={submitting}>
              {t.login.signIn}
            </Button>
          </Form>
        </Card>
      </section>
    </div>
  );
}
