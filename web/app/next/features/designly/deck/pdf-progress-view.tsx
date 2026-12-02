import { useStore } from '@/next/core/store';
import { t } from '@/next/i18n';
import Spinner from '@/next/ui/spinner';
import { pdfProgress } from './pdf-progress';
import '@/next/styles/pdf-downloads.css';

/** Lives above the project menus, including while a closed menu's export is being transferred. */
export default function PdfProgressView() {
  const jobs = useStore(pdfProgress);
  if (Object.keys(jobs).length === 0) return null;
  return (
    <div className="hx-pdf-downloads" role="status">
      {Object.entries(jobs).map(([key, { name, progress }]) => (
        <div className="hx-pdf-downloads__job" key={key} data-busy="true">
          <Spinner />
          <span>
            {t(progress === 'receiving' ? 'next.deck.menu.pdfReceiving' : 'next.deck.menu.pdfToast')} · {name}
          </span>
          {typeof progress === 'number' && progress > 0 && progress < 1 && (
            <b>{Math.round(progress * 100)}%</b>
          )}
        </div>
      ))}
    </div>
  );
}
