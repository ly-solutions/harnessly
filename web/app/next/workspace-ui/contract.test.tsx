import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { endpoint, parseAccess } from './access';
import { messageFor } from './contract';
import { WorkspaceCopy } from './copy';

describe('workspace UI v1', () => {
  it('ignores future versions and overlays matching fields in order', () => {
    const state = 'machines.empty';
    const config = {
      schemaVersion: 1,
      messages: { [state]: { title: 'A', description: 'D', extra: true } },
      rules: ['B', 'C'].map((title) => ({ locale: 'ru', messages: { [state]: { title } } })),
    };
    expect(messageFor(config, state, 'en')).toEqual({ title: 'A', description: 'D' });
    expect(messageFor(config, state, 'ru')).toEqual({ title: 'C', description: 'D' });
    expect(messageFor({ ...config, schemaVersion: 9 }, state, 'ru')).toEqual({});
    expect(messageFor(undefined, state, 'ru')).toEqual({});
  });
  it('renders only the small markup subset and absolute HTTPS links', () => {
    const html = renderToStaticMarkup(
      <WorkspaceCopy
        description={'<iframe> **VM** *a* [bad](javascript:test)\n- [docs](https://example.org)'}
      />,
    );
    expect(html).toContain('&lt;iframe&gt;');
    expect(html).toContain('<strong>VM</strong>');
    expect(html).toContain('<em>a</em>');
    expect(html).toContain('<ul><li><a href="https://example.org"');
    expect(html).not.toContain('href="javascript:');
  });
  it('restricts requests to the same origin and ignores inconsistent data', () => {
    const origin = 'https://hub.example.org';
    expect(endpoint({ hubUrl: origin }, origin)).toBe(origin + '/api/me/workspace-access');
    expect(endpoint({ hubUrl: 'https://other.example.org' }, origin)).toBeNull();
    expect(endpoint({ hubUrl: null, workspaceAccess: '/other' }, origin)).toBeNull();
    expect(parseAccess({ state: 'unknown', machines: [] })).toBeNull();
    expect(parseAccess({ state: 'no_machine', machines: [{ id: 'm', state: 'ready' }] })?.machines).toEqual(
      [],
    );
  });
});
