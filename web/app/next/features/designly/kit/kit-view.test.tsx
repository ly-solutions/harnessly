// @vitest-environment jsdom
import { render, fireEvent, cleanup } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { kitToView } from '@/next/features/designly/kit/use-kit-link';
import { hasKitBand } from '@/next/features/designly/versions/kit-band';
import OverviewTab from '@/next/features/designly/panel/overview-tab';
import type { IKitLink } from '@/next/features/designly/kit/kit-api';
import { placeKeyOf } from '@/next/routes/routes';

const link: IKitLink = {
  project: 'demo',
  title: 'Demo',
  kit: 'sample',
  kitTitle: 'Sample',
  theme: 'light',
  version: 'draft',
  latest: '2.0',
  boards: [],
  nodes: {},
};

describe('viewing a project kit', () => {
  afterEach(cleanup);
  it('opens the project’s published pin even when a draft is active', () => {
    expect(kitToView(link, { id: 'sample', version: '1.0', draft: true })).toEqual({
      kit: 'sample',
      kitTitle: 'Sample',
      theme: 'light',
      version: '1.0',
    });
    expect(kitToView(link)?.version).toBe('2.0');
    expect(kitToView(null)).toBeNull();
    expect(kitToView(null, { id: 'sample', version: '1.0' })?.version).toBe('1.0');
    expect(placeKeyOf('/designly/kit/alpha')).not.toBe(placeKeyOf('/designly/kit/beta'));
  });
  it('leaves the canvas free when the published pin is current', () => {
    expect(
      hasKitBand({
        kit: { pin: { id: 'sample', version: '1.0' }, update: null },
        state: null,
        reload: vi.fn(),
        setKit: vi.fn(),
      }),
    ).toBe(false);
  });
  it('uses the shell tab, with a working native link when the tab strip is unavailable', () => {
    const onOpen = vi.fn();
    const props = {
      title: 'Layout',
      pages: 1,
      current: null,
      history: null,
      owner: null,
      chats: [],
      people: null,
      access: '',
      links: [],
      kit: { name: 'Sample 1.0', href: '/app/designly/kit/sample?v=1.0', onOpen },
    };
    const page = render(<OverviewTab {...props} />);
    const anchor = page.getByRole('link');
    expect(anchor.getAttribute('href')).toBe(props.kit.href);
    expect(anchor.getAttribute('target')).toBe('_blank');
    fireEvent.click(anchor);
    expect(onOpen).toHaveBeenCalledOnce();
    fireEvent.click(anchor, { ctrlKey: true });
    expect(onOpen).toHaveBeenCalledOnce();
    page.rerender(<OverviewTab {...props} kit={null} />);
    expect(page.queryByRole('link')).toBeNull();
  });
});
