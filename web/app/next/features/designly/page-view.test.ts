import { describe, expect, it } from 'vitest';
import { PAGE_HTML_MAX, readPageView } from '@/next/features/designly/page-view';

const said = { type: 'tk:snapshot', req: 'r1', w: 393, h: 852, y: 40, html: '<p>1</p>' };

describe('the page as it stands', () => {
  it('reads the answer to its own ask only', () => {
    expect(readPageView(said, 'r1')).toEqual({ w: 393, h: 852, y: 40, html: '<p>1</p>' });
    expect(readPageView(said, 'r2')).toBeNull();
    expect(readPageView({ ...said, w: '393' }, 'r1')).toBeNull();
  });
  it('keeps the size of a page too large to send', () => {
    expect(readPageView({ ...said, html: 'x'.repeat(PAGE_HTML_MAX + 1) }, 'r1')).toEqual({
      w: 393,
      h: 852,
      y: 40,
      html: '',
    });
  });
});
