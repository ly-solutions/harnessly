import { useState, type ReactNode } from 'react';
import { t } from '@/next/i18n';
import '@/next/styles/app-launch.css';

interface IProps {
  image?: string;
  name: string;
  status?: string;
  fallback: ReactNode;
}

// Untrusted package data must stay an image, never an inline SVG or an external request.
export default function PackageLaunch({ image, name, status, fallback }: IProps) {
  const [failed, setFailed] = useState<string>();
  if (typeof image !== 'string' || image === failed || !image.startsWith('data:image/svg+xml;base64,')) {
    return <>{fallback}</>;
  }
  return (
    <div className="hx-launch hx-launch--package" role="status">
      <div className="hx-launch__center">
        <img key={image} alt="" src={image} onError={() => setFailed(image)} />
        <div className="hx-launch__title">{name}</div>
        <div className="hx-launch__status">{status ?? t('next.load.openingApp')}</div>
      </div>
    </div>
  );
}
