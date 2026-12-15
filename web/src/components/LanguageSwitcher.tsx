import { GlobalOutlined } from '@ant-design/icons';
import { Button, Dropdown, type MenuProps } from 'antd';
import { LANGUAGES, type Language } from '../i18n/language';
import { useLanguage, useT } from '../i18n';

export default function LanguageSwitcher({ className }: { className?: string }) {
  const { language, setLanguage } = useLanguage();
  const t = useT();

  const items: MenuProps['items'] = LANGUAGES.map((value) => ({
    key: value,
    label: value === 'zh-CN' ? t.language.chinese : t.language.english,
  }));

  return (
    <Dropdown
      trigger={['click']}
      placement="topRight"
      menu={{
        items,
        selectable: true,
        selectedKeys: [language],
        onClick: ({ key }) => setLanguage(key as Language),
      }}
    >
      <Button
        type="text"
        icon={<GlobalOutlined />}
        aria-label={t.app.language}
        title={t.app.language}
        className={className}
      />
    </Dropdown>
  );
}
