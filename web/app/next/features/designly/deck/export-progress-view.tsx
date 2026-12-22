import { useStore } from '@/next/core/store';
import { t } from '@/next/i18n';
import Spinner from '@/next/ui/spinner';
import { exportProgress } from './export-progress';
import { EXPORT_TEXT } from './types';
import '@/next/styles/export-progress.css';

/** Lives above the project menus, including while a closed menu's export is being transferred. */
export default function ExportProgressView() {
  const jobs = useStore(exportProgress);
  if (Object.keys(jobs).length === 0) return null;
  return (
    <div className="hx-exports" role="status">
      {Object.entries(jobs).map(([key, { name, format, progress, slide, receiving, cancel }]) => (
        <div className="hx-exports__job" key={key} data-busy="true">
          <Spinner />
          <span className="hx-exports__name">
            {t(receiving ? 'next.deck.menu.pdfReceiving' : EXPORT_TEXT[format])} · {name}
          </span>
          {!receiving && slide && <b>{t('next.deck.menu.exportSlide', { n: slide.at, of: slide.of })}</b>}
          {!receiving && !slide && progress > 0 && progress < 1 && <b>{Math.round(progress * 100)}%</b>}
          <button type="button" className="hx-exports__cancel" onClick={cancel}>
            {t('next.deck.menu.exportCancel')}
          </button>
        </div>
      ))}
    </div>
  );
}
