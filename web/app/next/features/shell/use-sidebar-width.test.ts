// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import {
  clampSidebarWidth,
  readSidebarWidth,
  SIDEBAR_MAX_W,
  SIDEBAR_MIN_W,
  writeSidebarWidth,
} from './use-sidebar-width';

describe('clampSidebarWidth', () => {
  it('keeps the width between its bounds', () => {
    expect(clampSidebarWidth(100, 2000)).toBe(SIDEBAR_MIN_W);
    expect(clampSidebarWidth(900, 2000)).toBe(SIDEBAR_MAX_W);
    expect(clampSidebarWidth(300.6, 2000)).toBe(301);
  });

  it('leaves the window beside it room', () => {
    expect(clampSidebarWidth(400, 760)).toBe(340);
  });
});

describe('the kept width', () => {
  afterEach(() => localStorage.clear());

  it('is read back as written, and forgotten on reset', () => {
    expect(readSidebarWidth()).toBeNull();
    writeSidebarWidth(320);
    expect(readSidebarWidth()).toBe(320);
    writeSidebarWidth(null);
    expect(readSidebarWidth()).toBeNull();
  });

  it('ignores a width out of bounds', () => {
    localStorage.setItem('hx-sidebar-width', '9999');
    expect(readSidebarWidth()).toBeNull();
  });
});
