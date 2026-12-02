import { createStore } from '@/next/core/store';

interface IPdfProgress {
  name: string;
  /** A render fraction if known, or the final transfer once the renderer is done. */
  progress: number | 'receiving';
}

export const pdfProgress = createStore<Record<string, IPdfProgress>>({});

export const updatePdfProgress = (key: string, name: string, progress: IPdfProgress['progress']) => {
  if (pdfProgress.get()[key]?.progress !== progress) {
    pdfProgress.set({ ...pdfProgress.get(), [key]: { name, progress } });
  }
};

export const endPdfProgress = (key: string) => {
  const rest = { ...pdfProgress.get() };
  delete rest[key];
  pdfProgress.set(rest);
};
