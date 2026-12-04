import { describe, expect, it } from 'vitest';

import { isOutside, safeNext } from './router';

describe('safeNext', () => {
  it('keeps paths of this site, a machine page among them', () => {
    expect(safeNext('/s/acme')).toBe('/s/acme');
    expect(safeNext('/invite/abc?x=1')).toBe('/invite/abc?x=1');
    expect(safeNext('/m/abc/')).toBe('/m/abc/');
  });

  it('allows the exact desktop consent endpoint with its request parameters', () => {
    const next = '/api/auth/desktop/authorize?challenge=challenge&state=state&port=12345';
    expect(safeNext(next)).toBe(next);
    expect(isOutside(next)).toBe(true);
    expect(safeNext('/api/auth/desktop/authorize/other')).toBeNull();
    expect(safeNext('/api/auth/desktop/exchange')).toBeNull();
  });

  it('refuses unrelated API routes and redirects off the site', () => {
    for (const bad of [
      null,
      undefined,
      '',
      'https://evil.example',
      '//evil.example',
      '/\\evil.example',
      '/api/me',
      '/\n/evil.example',
      'x',
    ]) {
      expect(safeNext(bad)).toBeNull();
    }
  });
});

describe('isOutside', () => {
  it('tells the machine pages, which the hub answers itself, from the screens of the UI', () => {
    expect(isOutside('/m/abc/')).toBe(true);
    expect(isOutside('/m')).toBe(true);
    expect(isOutside('/s/acme')).toBe(false);
    expect(isOutside('/mail')).toBe(false);
    expect(isOutside('/')).toBe(false);
  });
});
