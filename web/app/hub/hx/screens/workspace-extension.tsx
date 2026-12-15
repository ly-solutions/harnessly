import { useState } from 'react';
import { messageFor, STATES } from '../../../next/workspace-ui/contract';
import { WorkspaceCopy } from '../../../next/workspace-ui/copy';

const titles = {
  'workspace.unavailable': 'Ошибка загрузки',
  'machines.empty': 'Нет доступных машин',
  'machines.needsTrust': 'Подтверждение машины',
  'machines.blocked': 'Подключение администратором',
  'machines.offline': 'Нет связи с машинами',
};

export default function WorkspaceExtension({ config }: { config?: unknown }) {
  const [locale, setLocale] = useState('ru');
  return (
    <section aria-label="Сообщения рабочего пространства">
      <h2 className="hd-sech">Сообщения рабочего пространства</h2>
      <p className="mut sm">
        Настройки всего инстанса. Измените файл HUB_UI_EXTENSIONS_FILE и перезапустите хаб. Запрос и
        подтверждение доступа всегда обрабатывает хаб.
      </p>
      {config != null ? (
        <>
          <div className="hx-set__seg" aria-label="Язык предпросмотра">
            {['ru', 'en'].map((lang) => (
              <button
                type="button"
                className="hx-set__seg-item"
                key={lang}
                aria-pressed={lang === locale}
                aria-checked={lang === locale}
                onClick={() => setLocale(lang)}
              >
                {lang === 'ru' ? 'Русский' : 'English'}
              </button>
            ))}
          </div>
          <div className="t-card hd-card flat" style={{ marginTop: 12 }}>
            {STATES.map((state) => {
              const msg = messageFor(config, state, locale);
              return (
                <div key={state} className="set" style={{ overflowWrap: 'anywhere' }}>
                  <div>
                    <div className="hd-t">{titles[state]}</div>
                    <div className="hd-d">
                      {msg.title && <b>{msg.title}</b>}
                      {msg.description && <WorkspaceCopy description={msg.description} />}
                      {msg.actions?.map((link, i) => (
                        <div key={i}>
                          <a href={link.href} target="_blank" rel="noopener noreferrer">
                            {link.label} ↗
                          </a>
                        </div>
                      ))}
                      {!msg.title && !msg.description && !msg.actions?.length && 'Стандартный текст'}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
          <details style={{ marginTop: 12 }}>
            <summary style={{ cursor: 'pointer' }}>Конфигурация инстанса</summary>
            <pre style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
              {JSON.stringify(config, null, 2)}
            </pre>
          </details>
        </>
      ) : (
        <p className="mut sm">Сейчас используются стандартные сообщения.</p>
      )}
    </section>
  );
}
