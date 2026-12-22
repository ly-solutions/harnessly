import { describe, expect, it } from 'vitest';
import {
  HOME,
  ROUTE,
  SETTINGS_SECTIONS,
  isInAppPath,
  parseRoute,
  placeKeyOf,
  routePath,
} from '@/next/routes/routes';

describe('routes', () => {
  it('reads a chat address and writes it back the same', () => {
    expect(parseRoute('/c/tab-12')).toEqual({ kind: ROUTE.chat, id: 'tab-12' });
    expect(parseRoute('/c/agent:runner-2:tab-1?x=1')).toEqual({
      kind: ROUTE.chat,
      id: 'agent:runner-2:tab-1',
    });
    expect(routePath({ kind: ROUTE.chat, id: 'agent:runner-2:tab-1' })).toBe('/c/agent:runner-2:tab-1');
    expect(routePath({ kind: ROUTE.chat, id: 'a b/c' })).toBe('/c/a%20b%2Fc');
    expect(parseRoute(routePath({ kind: ROUTE.chat, id: 'a b/c' }))).toEqual({
      kind: ROUTE.chat,
      id: 'a b/c',
    });
  });

  it('reads a ChatGPT chat, on its machine or the open one, and writes it back the same', () => {
    const id = '0123456789abcdef01';
    expect(parseRoute(`/chatgpt/${id}`)).toEqual({ kind: ROUTE.chatgpt, id });
    expect(parseRoute(`/chatgpt/${id}/?m=runner-2`)).toEqual({
      kind: ROUTE.chatgpt,
      id,
      machine: 'runner-2',
    });
    expect(routePath({ kind: ROUTE.chatgpt, id, machine: 'runner-2' })).toBe(`/chatgpt/${id}?m=runner-2`);
    expect(routePath({ kind: ROUTE.chatgpt, id })).toBe(`/chatgpt/${id}`);
    expect(placeKeyOf(`/chatgpt/${id}?m=runner-2`)).toBe(`chatgpt:${id}`);
    expect(parseRoute('/chatgpt/not-an-id')).toEqual(HOME);
  });

  it('reads the screens of «More» and writes them back the same', () => {
    expect(parseRoute('/manage/')).toEqual({ kind: ROUTE.manage });
    expect(routePath({ kind: ROUTE.manage })).toBe('/manage');
    expect(parseRoute('/stats')).toEqual({ kind: ROUTE.stats });
    expect(parseRoute('/efficiency/')).toEqual({ kind: ROUTE.efficiency });
    expect(routePath({ kind: ROUTE.stats })).toBe('/stats');
    expect(routePath({ kind: ROUTE.efficiency })).toBe('/efficiency');
  });

  it('reads the routines screen, one routine open and its run unfolded', () => {
    expect(parseRoute('/routines')).toEqual({ kind: ROUTE.routines });
    expect(parseRoute('/dot')).toEqual({ kind: ROUTE.dot });
    expect(routePath({ kind: ROUTE.dot })).toBe('/dot');
    expect(parseRoute('/routines/r1abc')).toEqual({ kind: ROUTE.routines, id: 'r1abc' });
    expect(parseRoute('/routines/r1abc?run=x9')).toEqual({ kind: ROUTE.routines, id: 'r1abc', run: 'x9' });
    expect(routePath({ kind: ROUTE.routines, id: 'r1abc', run: 'x9' })).toBe('/routines/r1abc?run=x9');
    expect(routePath({ kind: ROUTE.routines })).toBe('/routines');
    expect(parseRoute('/routines/a/b')).toEqual(HOME);
  });

  it('reads the tasks and MR screen, once «Apps», with or without the closing slash and writes it back the same', () => {
    expect(parseRoute('/tasks')).toEqual({ kind: ROUTE.tasks });
    expect(parseRoute('/tasks/?tab=gitlab')).toEqual({ kind: ROUTE.tasks });
    expect(routePath({ kind: ROUTE.tasks })).toBe('/tasks');
    expect(parseRoute('/tasks/extra')).toEqual(HOME);
  });

  it('reads a document of an app type: a path of its own, not a design', () => {
    expect(parseRoute('/designly/doc/idei-1')).toEqual({ kind: ROUTE.appDoc, id: 'idei-1' });
    expect(routePath({ kind: ROUTE.appDoc, id: 'idei-1' })).toBe('/designly/doc/idei-1');
    expect(placeKeyOf('/designly/doc/idei-1/')).toBe('appdoc:idei-1');
    expect(parseRoute('/designly/idei-1')).toEqual({ kind: ROUTE.site, id: 'idei-1' });
  });

  it('opens Connections on a code host to sign in to, and only Connections', () => {
    const route = {
      kind: ROUTE.settings,
      section: 'connections',
      connect: 'https://gitlab.example.com',
    } as const;
    expect(routePath(route)).toBe('/settings/connections?connect=https:%2F%2Fgitlab.example.com');
    expect(parseRoute(routePath(route))).toEqual(route);
    expect(parseRoute('/settings/general?connect=https://x.io')).toEqual({
      kind: ROUTE.settings,
      section: 'look',
    });
  });

  it('gives a service of Connections an address of its own, and only Connections', () => {
    const route = { kind: ROUTE.settings, section: 'connections', item: 'higgsfield-mcp' } as const;
    expect(routePath(route)).toBe('/settings/connections/higgsfield-mcp');
    expect(parseRoute('/settings/connections/higgsfield-mcp/')).toEqual(route);
    expect(parseRoute('/settings/connections')).toEqual({ kind: ROUTE.settings, section: 'connections' });
    expect(parseRoute('/settings/general/higgsfield-mcp')).toEqual(HOME);
  });

  it('reads the installed apps and an app opened as the main thing with the chat beside it', () => {
    expect(parseRoute('/apps/')).toEqual({ kind: ROUTE.apps });
    expect(routePath({ kind: ROUTE.apps })).toBe('/apps');
    expect(parseRoute('/apps/acme.cashback')).toEqual({ kind: ROUTE.app, id: 'acme.cashback' });
    expect(parseRoute('/apps/acme.cashback?chat=tab-1')).toEqual({
      kind: ROUTE.app,
      id: 'acme.cashback',
      chat: 'tab-1',
    });
    expect(routePath({ kind: ROUTE.app, id: 'acme.cashback', chat: 'tab-1' })).toBe(
      '/apps/acme.cashback?chat=tab-1',
    );
    expect(routePath({ kind: ROUTE.app, id: 'acme.cashback' })).toBe('/apps/acme.cashback');
    expect(parseRoute('/apps/acme.cashback/about')).toEqual({ kind: ROUTE.appAbout, id: 'acme.cashback' });
    expect(routePath({ kind: ROUTE.appAbout, id: 'acme.cashback' })).toBe('/apps/acme.cashback/about');
    // An id is publisher.name; anything else is not an app.
    expect(parseRoute('/apps/extra')).toEqual(HOME);
    expect(placeKeyOf('/apps/acme.cashback?chat=a')).toBe('app:acme.cashback');
  });

  it('reads the code review: its start, a merge request, the work of a chat', () => {
    const mr = 'https://gitlab.example.com/team/app/-/merge_requests/12';
    expect(parseRoute('/review')).toEqual({ kind: ROUTE.review });
    expect(routePath({ kind: ROUTE.review })).toBe('/review');
    const opened = routePath({ kind: ROUTE.review, url: mr, chat: 'tab-1' });
    expect(parseRoute(opened)).toEqual({ kind: ROUTE.review, url: mr, chat: 'tab-1' });
    expect(parseRoute('/review?chat=tab-1&wt=%2Fsrc%2Fapp')).toEqual({
      kind: ROUTE.review,
      chat: 'tab-1',
      wt: '/src/app',
    });
    expect(placeKeyOf(opened)).toBe(`review:${mr}+tab-1`);
  });

  it('reads an object of an app opened in the app, with or without its chat', () => {
    expect(parseRoute('/apps/harnessly.docs?o=plan-x1&chat=tab-1')).toEqual({
      kind: ROUTE.app,
      id: 'harnessly.docs',
      object: 'plan-x1',
      chat: 'tab-1',
    });
    expect(routePath({ kind: ROUTE.app, id: 'harnessly.docs', object: 'plan-x1', chat: 'tab-1' })).toBe(
      '/apps/harnessly.docs?o=plan-x1&chat=tab-1',
    );
    expect(routePath({ kind: ROUTE.app, id: 'harnessly.boards', object: 'b1' })).toBe(
      '/apps/harnessly.boards?o=b1',
    );
    // Not an object: the app's home.
    expect(parseRoute('/apps/harnessly.docs?o=a%2Fb')).toEqual({ kind: ROUTE.app, id: 'harnessly.docs' });
    expect(placeKeyOf('/apps/harnessly.docs?o=plan-x1')).toBe('app:harnessly.docs/plan-x1');
  });

  it('reads a thread on an object only with the object, and writes it back (HRN-1469)', () => {
    expect(parseRoute('/apps/harnessly.boards?o=plan-x1&th=a1b2c3d4e5')).toEqual({
      kind: ROUTE.app,
      id: 'harnessly.boards',
      object: 'plan-x1',
      thread: 'a1b2c3d4e5',
    });
    expect(parseRoute('/apps/harnessly.boards?th=a1b2c3d4e5')).toEqual({
      kind: ROUTE.app,
      id: 'harnessly.boards',
    });
    expect(parseRoute('/apps/harnessly.boards?o=plan-x1&th=a%2Fb')).toEqual({
      kind: ROUTE.app,
      id: 'harnessly.boards',
      object: 'plan-x1',
    });
    expect(routePath({ kind: ROUTE.app, id: 'harnessly.boards', object: 'b1', thread: 't9' })).toBe(
      '/apps/harnessly.boards?o=b1&th=t9',
    );
    expect(routePath({ kind: ROUTE.app, id: 'harnessly.boards', thread: 't9' })).toBe(
      '/apps/harnessly.boards',
    );
  });

  it('tells a path of this page from an address elsewhere', () => {
    expect(isInAppPath('/apps/harnessly.boards?o=b1&th=t9')).toBe(true);
    expect(isInAppPath('//evil.example/x')).toBe(false);
    expect(isInAppPath('https://hub.example/m/1/designly/x')).toBe(false);
    expect(isInAppPath('/\\evil.example')).toBe(false);
  });

  it('reads Settings with or without a section and writes it back the same', () => {
    expect(parseRoute('/settings')).toEqual({ kind: ROUTE.settings, section: null });
    expect(parseRoute('/settings/')).toEqual({ kind: ROUTE.settings, section: null });
    expect(parseRoute('/settings/hosts')).toEqual({ kind: ROUTE.settings, section: 'hosts' });
    expect(parseRoute('/settings/claude/?x=1')).toEqual({ kind: ROUTE.settings, section: 'claude' });
    // Legacy slugs redirect cleanly to the 7-section map.
    expect(parseRoute('/settings/machines')).toEqual({ kind: ROUTE.settings, section: 'hosts' });
    expect(parseRoute('/settings/accounts')).toEqual({ kind: ROUTE.settings, section: 'models' });
    expect(parseRoute('/settings/general')).toEqual({ kind: ROUTE.settings, section: 'look' });
    expect(parseRoute('/settings/appearance')).toEqual({ kind: ROUTE.settings, section: 'look' });
    expect(parseRoute('/settings/skills')).toEqual({ kind: ROUTE.settings, section: 'env' });
    expect(parseRoute('/settings/safe')).toEqual({ kind: ROUTE.settings, section: 'env' });
    expect(parseRoute('/settings/browser')).toEqual({ kind: ROUTE.settings, section: 'env' });
    expect(parseRoute('/settings/apps')).toEqual({ kind: ROUTE.settings, section: 'connections' });
    expect(parseRoute('/settings/design')).toEqual({ kind: ROUTE.settings, section: 'hosts' });
    expect(parseRoute('/settings/plugins')).toEqual({ kind: ROUTE.settings, section: 'more' });
    expect(parseRoute('/settings/beta')).toEqual({ kind: ROUTE.settings, section: 'more' });
    expect(parseRoute('/settings/developer')).toEqual({ kind: ROUTE.settings, section: 'more' });
    expect(parseRoute('/settings/extensions')).toEqual({ kind: ROUTE.settings, section: 'more' });
    // Item sub-paths for connections, models, and hosts round-trip cleanly.
    expect(parseRoute('/settings/models/providers')).toEqual({
      kind: ROUTE.settings,
      section: 'models',
      item: 'providers',
    });
    expect(parseRoute('/settings/models/ext-kimi-code')).toEqual({
      kind: ROUTE.settings,
      section: 'models',
      item: 'ext-kimi-code',
    });
    expect(parseRoute('/settings/models/ext-Kimi_01')).toEqual({
      kind: ROUTE.settings,
      section: 'models',
      item: 'ext-Kimi_01',
    });
    expect(parseRoute('/settings/models/add-deepseek')).toEqual({
      kind: ROUTE.settings,
      section: 'models',
      item: 'add-deepseek',
    });
    expect(routePath({ kind: ROUTE.settings, section: 'models', item: 'ext-kimi-code' })).toBe(
      '/settings/models/ext-kimi-code',
    );
    expect(parseRoute('/settings/hosts/m1')).toEqual({
      kind: ROUTE.settings,
      section: 'hosts',
      item: 'm1',
    });
    expect(routePath({ kind: ROUTE.settings, section: null })).toBe('/settings');
    expect(routePath({ kind: ROUTE.settings, section: 'env' })).toBe('/settings/env');
    expect(routePath({ kind: ROUTE.settings, section: 'hosts', item: 'm1' })).toBe('/settings/hosts/m1');
    // «Environment» opens at one of its parts; a part it does not have is the page itself.
    const browser = { kind: ROUTE.settings, section: 'env', part: 'browser' } as const;
    expect(routePath(browser)).toBe('/settings/env#browser');
    expect(parseRoute('/settings/env#browser')).toEqual(browser);
    expect(parseRoute('/settings/env#nope')).toEqual({ kind: ROUTE.settings, section: 'env' });
    expect(parseRoute('/settings/look#browser')).toEqual({ kind: ROUTE.settings, section: 'look' });
    for (const section of SETTINGS_SECTIONS) {
      const route = { kind: ROUTE.settings, section } as const;
      expect(parseRoute(routePath(route))).toEqual(route);
    }
    // A section the screen does not have, and a path below a non-item section, are the greeting.
    expect(parseRoute('/settings/nope')).toEqual(HOME);
    expect(parseRoute('/settings/claude/extra')).toEqual(HOME);
  });

  it('anything else is the greeting', () => {
    expect(parseRoute('/')).toEqual(HOME);
    expect(parseRoute('/c/')).toEqual(HOME);
    expect(parseRoute('/c/%E0%A4%A')).toEqual(HOME);
    expect(routePath(HOME)).toBe('/');
  });

  it('reads a design with the chat it was opened from and writes it back the same', () => {
    expect(parseRoute('/designly/abc')).toEqual({ kind: ROUTE.site, id: 'abc' });
    expect(parseRoute('/designly/new/slides')).toEqual({ kind: ROUTE.designlyNew });
    expect(parseRoute('/designly/new/slides/')).toEqual({ kind: ROUTE.designlyNew });
    expect(routePath({ kind: ROUTE.designlyNew })).toBe('/designly/new/slides');
    expect(placeKeyOf('/designly/new/slides')).toBe('designlyNew');
    expect(parseRoute('/designly/new/video')).toEqual({ kind: ROUTE.videoNew });
    expect(routePath({ kind: ROUTE.videoNew })).toBe('/designly/new/video');
    expect(placeKeyOf('/designly/new/video')).toBe('videoNew');
    expect(parseRoute('/designly/abc?chat=tab-7')).toEqual({ kind: ROUTE.site, id: 'abc', chat: 'tab-7' });
    // The page on screen is the address's `?page=`: a deep link, Back and Forward; it does not make a new place.
    expect(routePath({ kind: ROUTE.site, id: 'abc', edit: true, page: 'Оплата.dc.html' })).toBe(
      '/designly/abc?edit=1&page=%D0%9E%D0%BF%D0%BB%D0%B0%D1%82%D0%B0.dc.html',
    );
    expect(parseRoute('/designly/abc?edit=1&page=%D0%9E%D0%BF%D0%BB%D0%B0%D1%82%D0%B0.dc.html')).toEqual({
      kind: ROUTE.site,
      id: 'abc',
      edit: true,
      page: 'Оплата.dc.html',
    });
    expect(placeKeyOf('/designly/abc?page=x.dc.html')).toBe('design:abc');
    expect(routePath({ kind: ROUTE.site, id: 'abc', chat: 'agent:r:tab-1' })).toBe(
      '/designly/abc?chat=agent%3Ar%3Atab-1',
    );
    expect(parseRoute(routePath({ kind: ROUTE.site, id: 'abc', chat: 'agent:r:tab-1' }))).toEqual({
      kind: ROUTE.site,
      id: 'abc',
      chat: 'agent:r:tab-1',
    });
  });
});

describe('the access addresses of a design', () => {
  it('reads an invitation under both prefixes and writes it back', () => {
    expect(parseRoute('/designly/invite/tok_12345678')).toEqual({
      kind: ROUTE.invite,
      token: 'tok_12345678',
    });
    expect(parseRoute('/design/invite/tok_12345678/')).toEqual({ kind: ROUTE.invite, token: 'tok_12345678' });
    expect(routePath({ kind: ROUTE.invite, token: 'tok_12345678' })).toBe('/designly/invite/tok_12345678');
  });

  it('takes a guest-link push address that reached the app (an old gateway) for the greeting', () => {
    expect(parseRoute('/design/guest/aaaaaaaaaaaaaaaaaaaaaa')).toEqual({ kind: ROUTE.home });
    expect(parseRoute('/designly/guest/aaaaaaaaaaaaaaaaaaaaaa/')).toEqual({ kind: ROUTE.home });
  });

  it('keeps ?access= of a design next to ?chat=', () => {
    expect(parseRoute('/design/p1?access=requests')).toEqual({
      kind: ROUTE.site,
      id: 'p1',
      access: 'requests',
    });
    expect(parseRoute('/designly/p1?access=nope')).toEqual({ kind: ROUTE.site, id: 'p1' });
    expect(routePath({ kind: ROUTE.site, id: 'p1', access: 'people' })).toBe('/designly/p1?access=people');
    expect(routePath({ kind: ROUTE.site, id: 'p1', chat: 'tab-1', access: 'people' })).toBe(
      '/designly/p1?chat=tab-1&access=people',
    );
  });
});

describe('placeKeyOf', () => {
  it('a chat is one place whatever its query, hash, slash or escapes', () => {
    const key = 'chat:agent:runner-2:tab-1';
    for (const path of [
      '/c/agent:runner-2:tab-1',
      '/c/agent:runner-2:tab-1/',
      '/c/agent%3Arunner-2%3Atab-1?pane=1&x=2',
      '/c/agent:runner-2:tab-1#top',
    ])
      expect(placeKeyOf(path)).toBe(key);
  });

  it('a design is one place, with its chat when opened with one', () => {
    expect(placeKeyOf('/designly/afisha')).toBe('design:afisha');
    expect(placeKeyOf('/design/afisha/?page=2&board=b')).toBe('design:afisha');
    expect(placeKeyOf('/designly/afisha?access=people')).toBe('design:afisha');
    expect(placeKeyOf('/designly/afisha?chat=tab-1&page=2')).toBe('design:afisha+chat:tab-1');
    // Edited with its chat, the design is the chat's place: one tab for both.
    expect(placeKeyOf('/designly/afisha?chat=tab-1&edit=1&page=2')).toBe(placeKeyOf('/c/tab-1'));
    expect(placeKeyOf('/designly/afisha?chat=tab-2')).not.toBe(placeKeyOf('/designly/afisha?chat=tab-1'));
  });

  it('the library, settings, the start page and the screens of More are one place each', () => {
    expect(placeKeyOf('/designly/')).toBe('designly');
    expect(placeKeyOf('/settings')).toBe('settings');
    expect(placeKeyOf('/settings/claude?x=1')).toBe('settings');
    expect(placeKeyOf('/')).toBe('home');
    expect(placeKeyOf('/?c=1')).toBe('home');
    expect(placeKeyOf('/apps/')).toBe('apps');
    expect(placeKeyOf('/stats')).toBe('stats');
  });

  it('an address that is none of ours is its plain pathname', () => {
    expect(placeKeyOf('/somewhere/else/?a=1#b')).toBe('/somewhere/else');
    expect(placeKeyOf('/caf%C3%A9/')).toBe('/café');
  });

  it('keeps the editing mode of a design in `?edit=1`', () => {
    expect(parseRoute('/designly/p1')).toEqual({ kind: ROUTE.site, id: 'p1' });
    expect(parseRoute('/designly/p1?edit=1')).toEqual({ kind: ROUTE.site, id: 'p1', edit: true });
    expect(routePath({ kind: ROUTE.site, id: 'p1', edit: true })).toBe('/designly/p1?edit=1');
    expect(routePath({ kind: ROUTE.site, id: 'p1', edit: false })).toBe('/designly/p1');
  });

  it('keeps the editing mode of an app document in `?edit=1`', () => {
    expect(parseRoute('/designly/doc/d1')).toEqual({ kind: ROUTE.appDoc, id: 'd1' });
    expect(parseRoute('/designly/doc/d1?edit=1')).toEqual({ kind: ROUTE.appDoc, id: 'd1', edit: true });
    expect(routePath({ kind: ROUTE.appDoc, id: 'd1', edit: true })).toBe('/designly/doc/d1?edit=1');
    expect(parseRoute('/designly/doc/d1?chat=tab-1&edit=1')).toEqual({
      kind: ROUTE.appDoc,
      id: 'd1',
      chat: 'tab-1',
      edit: true,
    });
    expect(routePath({ kind: ROUTE.appDoc, id: 'd1', chat: 'tab-1' })).toBe('/designly/doc/d1?chat=tab-1');
  });

  it('reads the assistant address and writes it back the same (HRN-1867)', () => {
    expect(parseRoute('/assistant')).toEqual({ kind: ROUTE.assistant });
    expect(parseRoute('/assistant/')).toEqual({ kind: ROUTE.assistant });
    expect(routePath({ kind: ROUTE.assistant })).toBe('/assistant');
  });
});
