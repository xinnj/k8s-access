import React from 'react';
import ReactDOM from 'react-dom/client';
import { ConfigProvider, theme } from 'antd';
import enUS from 'antd/locale/en_US';
import zhCN from 'antd/locale/zh_CN';
import App from './App';
import { LanguageProvider, useLanguage } from './i18n';
import './styles.css';

const antdLocales = { en: enUS, 'zh-CN': zhCN };

function LocalizedApp() {
  const { language } = useLanguage();
  return (
    <ConfigProvider
      locale={antdLocales[language]}
      theme={{
        algorithm: theme.defaultAlgorithm,
        token: {
          colorPrimary: '#2563eb',
          borderRadius: 7,
          fontSize: 13,
          fontFamily:
            '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
        },
        components: {
          Table: { headerBg: '#f8fafc', headerColor: '#64748b', cellPaddingBlockSM: 9 },
          Card: { headerFontSize: 14 },
        },
      }}
    >
      <App />
    </ConfigProvider>
  );
}

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <LanguageProvider>
      <LocalizedApp />
    </LanguageProvider>
  </React.StrictMode>,
);
