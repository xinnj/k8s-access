import type { ReactNode } from 'react';
import { Typography } from 'antd';

interface PageHeaderProps {
  kicker: string;
  title: string;
  subtitle: string;
  extra?: ReactNode;
}

export default function PageHeader({ kicker, title, subtitle, extra }: PageHeaderProps) {
  return (
    <div className="page-header">
      <div>
        <div className="page-kicker">{kicker}</div>
        <Typography.Title level={2} className="page-title">
          {title}
        </Typography.Title>
        <Typography.Paragraph className="page-subtitle">{subtitle}</Typography.Paragraph>
      </div>
      {extra ? <div className="page-actions">{extra}</div> : null}
    </div>
  );
}
