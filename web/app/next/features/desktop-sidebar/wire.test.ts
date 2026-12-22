// @vitest-environment jsdom
import { createElement } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { elBoxOf, plainArgs, resolveFn, resolvePath, segment, serializeProps, wantsFocus } from './wire';

describe('serializeProps', () => {
  it('turns every function into a reference by its path and keeps plain data', () => {
    const onPin = vi.fn();
    const onOpen = vi.fn();
    const toggle = vi.fn();
    const { data, fns } = serializeProps({
      brand: 'H',
      now: Number.NaN,
      chats: [{ id: 'a', title: 'A', pinned: false }],
      actions: { onPin, onMove: undefined },
      onOpen,
      theme: { dark: true, onToggle: toggle },
      ref: { current: null },
      people: createElement('div'),
    });
    expect(data).toEqual({
      brand: 'H',
      now: null,
      chats: [{ id: 'a', title: 'A', pinned: false }],
      actions: { onPin: { $fn: 'actions.onPin' } },
      onOpen: { $fn: 'onOpen' },
      theme: { dark: true, onToggle: { $fn: 'theme.onToggle' } },
    });
    expect(fns.get('actions.onPin')).toBe(onPin);
    expect(fns.get('theme.onToggle')).toBe(toggle);
    expect([...fns.keys()].sort()).toEqual(['actions.onPin', 'onOpen', 'theme.onToggle']);
  });

  it('addresses the items of a list by their ids, by index when they have none', () => {
    const a = vi.fn();
    const b = vi.fn();
    const { data } = serializeProps({
      more: [
        { id: 'settings', onSelect: a },
        { id: 'a.b', onSelect: b },
      ],
      plain: [{ onClick: a }],
    });
    expect(data.more).toEqual([
      { id: 'settings', onSelect: { $fn: 'more.settings.onSelect' } },
      { id: 'a.b', onSelect: { $fn: `more.${segment('a.b')}.onSelect` } },
    ]);
    expect(data.plain).toEqual([{ onClick: { $fn: 'plain.0.onClick' } }]);
  });

  it('leaves out what is no plain data', () => {
    class Thing {}
    const { data } = serializeProps({ thing: new Thing(), map: new Map(), list: [new Thing()] });
    expect(data).toEqual({ list: [null] });
  });
});

describe('resolvePath', () => {
  it('finds a function by the path serializeProps gave it, in props of a later render', () => {
    const later = vi.fn();
    const props = {
      more: [
        { id: 'x', onSelect: vi.fn() },
        { id: 'a.b', onSelect: later },
      ],
      actions: { onPin: vi.fn() },
    };
    const { fns } = serializeProps(props);
    const path = [...fns.entries()].find(([, fn]) => fn === later)?.[0] ?? '';
    // The list's order changed since: the id still finds it.
    const reordered = { ...props, more: [props.more[1], props.more[0]] };
    expect(resolveFn(reordered, path)).toBe(later);
    expect(resolveFn(props, 'actions.onPin')).toBe(props.actions.onPin);
    expect(resolveFn(props, 'actions.nothing')).toBeNull();
    expect(resolvePath(props, 'more.0.onSelect')).toBeUndefined();
    expect(resolveFn({ list: [{ fn: later }] }, 'list.0.fn')).toBe(later);
    expect(resolveFn(props, 'constructor')).toBeNull();
  });
});

describe('plainArgs', () => {
  it('sends an element as its box, an event as its type, a function as nothing', () => {
    const el = document.createElement('button');
    el.getBoundingClientRect = () => ({ left: 4, top: 120, width: 30, height: 28 }) as DOMRect;
    const args = plainArgs([el, new MouseEvent('click'), () => 1, 'id', 3, { id: 'p', el, n: Infinity }]);
    expect(args).toEqual([
      { $el: { x: 4, y: 120, w: 30, h: 28 } },
      { $event: 'click' },
      null,
      'id',
      3,
      { id: 'p', el: { $el: { x: 4, y: 120, w: 30, h: 28 } }, n: null },
    ]);
    expect(JSON.parse(JSON.stringify(args))).toEqual(args);
    expect(elBoxOf(args[0])).toEqual({ x: 4, y: 120, w: 30, h: 28 });
    expect(elBoxOf(args[3])).toBeNull();
  });
});

describe('wantsFocus', () => {
  it('brings the page forward for what opens something, not for a change of data', () => {
    expect(wantsFocus('onOpen')).toBe(true);
    expect(wantsFocus('onNewChat')).toBe(true);
    expect(wantsFocus('onNotifications')).toBe(true);
    expect(wantsFocus('more.settings.onSelect')).toBe(true);
    expect(wantsFocus('actions.onPin')).toBe(false);
    expect(wantsFocus('actions.onDelete')).toBe(false);
    expect(wantsFocus('theme.onToggle')).toBe(false);
  });
});
