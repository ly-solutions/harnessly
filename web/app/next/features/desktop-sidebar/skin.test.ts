// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { captureSkin, paintSkin, parseSkin } from './skin';

afterEach(() => {
  paintSkin(null);
  document.documentElement.className = '';
});

describe('skin', () => {
  it('captures the theme, the palette and the look of <html>, without what is set for a moment', () => {
    const root = document.createElement('html');
    root.classList.add('dark');
    root.dataset.palette = 'forest';
    root.dataset.lookSidebar = 'glass';
    root.dataset.lookSwitch = '';
    root.dataset.zoom = '2';
    root.style.setProperty('--hx-shell', '#101010');
    root.style.colorScheme = 'dark';
    expect(captureSkin(root)).toEqual({
      mode: 'dark',
      palette: 'forest',
      looks: { lookSidebar: 'glass' },
      vars: { '--hx-shell': '#101010' },
    });
  });

  it('reads a published skin defensively', () => {
    expect(parseSkin(null)).toBeNull();
    expect(parseSkin({ mode: 'dim' })).toBeNull();
    expect(
      parseSkin({
        mode: 'light',
        palette: 1,
        looks: { lookFont: 'serif', evil: 'x' },
        vars: { color: 'red', '--a': 'b' },
      }),
    ).toEqual({ mode: 'light', palette: null, looks: { lookFont: 'serif' }, vars: { '--a': 'b' } });
  });

  it('wears a skin and takes off what the next one lacks', () => {
    const root = document.documentElement;
    paintSkin({
      mode: 'dark',
      palette: 'rose',
      looks: { lookSidebar: 'glass' },
      vars: { '--hx-shell': '#111' },
    });
    expect(root.dataset.palette).toBe('rose');
    expect(localStorage.getItem('hl-palette')).toBe('rose');
    expect(root.dataset.lookSidebar).toBe('glass');
    expect(root.style.getPropertyValue('--hx-shell')).toBe('#111');
    paintSkin({ mode: 'light', palette: 'rose', looks: {}, vars: {} });
    expect(root.dataset.lookSidebar).toBeUndefined();
    expect(root.style.getPropertyValue('--hx-shell')).toBe('');
  });
});
