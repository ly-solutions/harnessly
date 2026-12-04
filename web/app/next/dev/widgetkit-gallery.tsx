// The widget catalog on one page (`?dev=widgetkit`): every primitive and every catalog block in every state
// its examples give, drawn by the same renderer the feed, the chat and the side column use. Built from
// gallery.gen.json, which `go run ./tools/widgetgen` makes from the catalog, so the page never lags behind it.
//
//   &theme=light|dark  the look (the toolbar switches it too)
//   &w=320|400|560|760 the card's width; &w=all draws every width side by side
//   &only=<type>       one primitive or block
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/ui.css';
import '@/next/styles/icons.css';
import '@/next/styles/handoff.css';
import '@/next/dev/widgetkit-gallery.css';
import { useEffect, useState } from 'react';
import { WidgetTree, type IWidgetAction, type TWidgetNode } from '@/next/features/widgetkit/widget-tree';
import gallery from '@/next/features/widgetkit/gallery.gen.json';

interface IEntry {
  group: string;
  type: string;
  title: string;
  hint: string;
  name: string;
  state: string;
  source: unknown;
  tree: unknown;
}

const ENTRIES = gallery as IEntry[];
const WIDTHS = [320, 400, 560, 760] as const;
const params = new URLSearchParams(window.location.search);

const setTheme = (dark: boolean) => {
  const root = document.documentElement;
  root.dataset.theme = dark ? 'dark' : 'light';
  root.classList.toggle('dark', dark);
  root.style.colorScheme = dark ? 'dark' : 'light';
};

const Entry = ({
  entry,
  widths,
  onAction,
}: {
  entry: IEntry;
  widths: readonly number[];
  onAction: (a: IWidgetAction) => void;
}) => {
  const [source, setSource] = useState(false);
  return (
    <article className="hx-wkg__entry" data-testid={`widget-${entry.type}-${entry.name}`}>
      <header className="hx-wkg__head">
        <span className="hx-wkg__name">{entry.name}</span>
        <span className="hx-wkg__state">{entry.state}</span>
        <button type="button" className="hx-wkg__src" onClick={() => setSource((s) => !s)}>
          {source ? 'скрыть JSON' : 'JSON'}
        </button>
      </header>
      <div className="hx-wkg__row">
        {widths.map((w) => (
          <div key={w} className="hx-wkg__frame" style={{ width: w }} data-width={w}>
            <WidgetTree node={entry.tree as TWidgetNode} onAction={onAction} />
          </div>
        ))}
      </div>
      {source ? <pre className="hx-wkg__json">{JSON.stringify(entry.source, null, 2)}</pre> : null}
    </article>
  );
};

const Gallery = () => {
  const [dark, setDark] = useState(params.get('theme') === 'dark');
  const [width, setWidth] = useState<string>(params.get('w') ?? '400');
  const [last, setLast] = useState('');
  const only = params.get('only');
  useEffect(() => setTheme(dark), [dark]);
  const widths = width === 'all' ? WIDTHS : [Number(width) || 400];
  const onAction = (a: IWidgetAction) => {
    setLast(`${a.action}: ${a.url ?? a.text ?? a.picked?.join(', ') ?? a.label}`);
  };
  const entries = only ? ENTRIES.filter((e) => e.type === only) : ENTRIES;
  const groups = [
    ['primitive', 'Примитивы'],
    ['block', 'Блоки каталога'],
  ] as const;
  return (
    <div className="hx-root hx-wkg" data-testid="gallery">
      <div className="hx-wkg__bar">
        <strong>Виджеты, примеров: {entries.length}</strong>
        <button type="button" onClick={() => setDark((d) => !d)}>
          {dark ? 'Светлая' : 'Тёмная'}
        </button>
        {[...WIDTHS.map(String), 'all'].map((w) => (
          <button key={w} type="button" aria-pressed={width === w} onClick={() => setWidth(w)}>
            {w === 'all' ? 'все ширины' : `${w}px`}
          </button>
        ))}
        <span className="hx-wkg__last" aria-live="polite">
          {last}
        </span>
      </div>
      {groups.map(([group, label]) => {
        const list = entries.filter((e) => e.group === group);
        if (!list.length) return null;
        const types = [...new Set(list.map((e) => e.type))];
        return (
          <section key={group}>
            <h2 className="hx-wkg__group">{label}</h2>
            {types.map((type) => {
              const of = list.filter((e) => e.type === type);
              return (
                <section key={type} className="hx-wkg__type" id={type}>
                  <h3>
                    {of[0].title} <code>{type}</code>
                  </h3>
                  <p className="hx-wkg__hint">{of[0].hint}</p>
                  {of.map((e) => (
                    <Entry key={e.name} entry={e} widths={widths} onAction={onAction} />
                  ))}
                </section>
              );
            })}
          </section>
        );
      })}
    </div>
  );
};

const WidgetkitGallery = () => <Gallery />;

export default WidgetkitGallery;
