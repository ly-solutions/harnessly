import { useRef, useState, type CSSProperties } from 'react';
import { kindOf } from '@/next/features/chat/delivery-card';
import type { TurnOutput } from '@/next/features/chat/types';
import { bytes } from '@/next/features/pane/machine/charts';
import Wave from '@/next/features/pane/media/audio-wave';
import { formatTime, nextRate, type TRate } from '@/next/features/pane/media/media-model';
import { useAudioWave } from '@/next/features/pane/media/use-audio-wave';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';

interface IAudioResultProps {
  src: string;
  title: string;
  file?: TurnOutput;
  download?: string;
  onOpen?: () => void;
}

const AudioResult = ({ src, title, file, download, onOpen }: IAudioResultProps) => {
  const ref = useRef<HTMLAudioElement>(null);
  const [playing, setPlaying] = useState(false);
  const [error, setError] = useState(false);
  const [rate, setRate] = useState<TRate>(1);
  const [time, setTime] = useState(0);
  const [duration, setDuration] = useState(0);
  // Keep the feed light. Large or unmeasured files still get a seek bar.
  const peaks = useAudioWave(
    src,
    duration > 0 && duration <= 300 && !!file?.size && file.size <= 8 * 1024 * 1024,
  );
  const suffix = ' · ' + formatTime(Math.round(duration));
  const heading = duration && title.endsWith(suffix) ? title.slice(0, -suffix.length) : title;
  const clock = formatTime(time) + ' / ' + formatTime(Math.round(duration) || null);
  const toggle = () => {
    const audio = ref.current;
    if (!audio) return;
    if (!audio.paused) return audio.pause();
    if (error) audio.load();
    setError(false);
    void audio.play().catch((reason: unknown) => {
      if (!(reason instanceof DOMException && reason.name === 'AbortError')) setError(true);
    });
  };
  const action = error ? t('next.media.retry') : t(playing ? 'next.media.pause' : 'next.media.play');
  return (
    <div className="hx-audio-result" role="group" aria-label={title}>
      <audio
        ref={ref}
        src={src}
        preload="metadata"
        onDurationChange={({ currentTarget }) =>
          setDuration(Number.isFinite(currentTarget.duration) ? currentTarget.duration : 0)
        }
        onTimeUpdate={({ currentTarget }) => setTime(currentTarget.currentTime)}
        onPlay={() => setPlaying(true)}
        onPause={() => setPlaying(false)}
        onEnded={() => setPlaying(false)}
        onError={() => setError(true)}
      />
      <button
        type="button"
        className="hx-audio-result__play"
        onClick={toggle}
        aria-label={action}
        title={action}
      >
        <Icon name={playing && !error ? 'pause' : 'play'} />
      </button>
      <div className="hx-audio-result__main">
        <a
          className="hx-audio-result__title"
          href={src}
          target="_blank"
          rel="noreferrer"
          title={title}
          onClick={(event) => {
            if (!onOpen || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
            event.preventDefault();
            onOpen();
          }}
        >
          {heading}
        </a>
        <div
          className="hx-audio-result__track"
          style={{ '--p': duration ? Math.min(time / duration, 1) : 0 } as CSSProperties}
        >
          {peaks ? (
            <>
              <Wave peaks={peaks} />
              <Wave peaks={peaks} played />
            </>
          ) : (
            <span />
          )}
          <input
            type="range"
            min={0}
            max={duration}
            value={Math.min(time, duration)}
            step={0.1}
            disabled={!duration}
            aria-label={t('next.media.seek')}
            aria-valuetext={clock}
            onChange={(event) => {
              const next = event.currentTarget.valueAsNumber;
              if (ref.current) ref.current.currentTime = next;
              setTime(next);
            }}
          />
        </div>
        <div className="hx-audio-result__info">
          {error ? <span role="alert">{t('next.media.cantPlay')}</span> : <span>{clock}</span>}
          {file && (
            <span>
              {kindOf(file)}
              {file.size ? ' · ' + bytes(file.size) : ''}
            </span>
          )}
        </div>
      </div>
      <div className="hx-audio-result__actions">
        {download && (
          <a href={download} download aria-label={t('next.delivered.save')} title={t('next.delivered.save')}>
            <Icon name="download" />
          </a>
        )}
        <button
          type="button"
          title={t('next.media.speed')}
          aria-label={t('next.media.speed') + ' ' + rate + '×'}
          onClick={() => {
            const next = nextRate(rate);
            if (ref.current) ref.current.playbackRate = next;
            setRate(next);
          }}
        >
          {rate}×
        </button>
      </div>
    </div>
  );
};

export default AudioResult;
