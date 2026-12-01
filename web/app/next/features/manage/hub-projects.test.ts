import { describe, expect, it } from 'vitest';
import { EMPTY_PROFILE } from '@/next/features/sidebar/profile-layout';
import { profileHubProjects, withHubProjects, withoutListedProject, type IHubProject } from './hub-projects';

const row = (id: string, asleep: boolean, name = id): IHubProject => ({
  id,
  name,
  machineId: 'm',
  machineName: 'M',
  asleep,
  label: asleep ? 'машина спит' : undefined,
});

it('removes a registry-only project even when two old machines list it', () => {
  const registry = [
    row('x', true, 'Work'),
    { ...row('y', true, 'WORK'), machineId: 'old' },
    row('z', false, 'Stay'),
  ];
  expect(profileHubProjects(EMPTY_PROFILE, registry).map((p) => p.name)).toEqual(['Stay', 'Work']);
  const target = profileHubProjects(EMPTY_PROFILE, registry).find((p) => p.name === 'Work')!;
  const doc = withoutListedProject(EMPTY_PROFILE, target, registry)!;
  expect(profileHubProjects(doc, registry).map((p) => p.name)).toEqual(['Stay']);
  const fresh = { ...row('x', false, 'Work'), machineId: 'new' };
  expect(profileHubProjects(doc, [...registry, fresh]).map((p) => p.name)).toEqual(['Stay', 'Work']);
});

it('does not suppress registry members belonging to another live profile project', () => {
  const doc = {
    ...EMPTY_PROFILE,
    projects: [
      { id: 'pp-work', name: 'Work', createdAt: 1, members: [] },
      { id: 'pp-stay', name: 'Stay', createdAt: 2, members: [{ machineId: 'm', projectId: 'z' }] },
    ],
  };
  const registry = [row('x', true, 'Work'), row('z', false, 'Work')];
  const removed = withoutListedProject(doc, doc.projects[0], registry)!;
  expect(removed.projects.map((p) => p.id)).toEqual(['pp-stay']);
  expect(removed.removedProjectMembers).toEqual([{ machineId: 'm', projectId: 'x' }]);
  expect(profileHubProjects(removed, registry).map((p) => p.name)).toEqual(['Stay']);
});

it('deletes the visible registry row, not another machine project with the same ID', () => {
  const doc = {
    ...EMPTY_PROFILE,
    projects: [{ id: 'pp-stay', name: 'Stay', createdAt: 1, members: [{ machineId: 'm', projectId: 'x' }] }],
  };
  const registry = [row('x', false, 'Stay'), { ...row('x', true, 'Work'), machineId: 'old' }];
  const target = profileHubProjects(doc, registry).find((p) => p.name === 'Work')!;
  const removed = withoutListedProject(doc, target, registry)!;
  expect(profileHubProjects(removed, registry).map((p) => p.name)).toEqual(['Stay']);
  expect(removed.projects).toEqual(doc.projects);
  expect(removed.removedProjectMembers).toEqual([{ machineId: 'old', projectId: 'x' }]);
});

it('does not delete a new profile group when retrying a registry-only removal', () => {
  const registry = [row('x', true, 'Work')];
  const [target] = profileHubProjects(EMPTY_PROFILE, registry);
  const newer = {
    ...EMPTY_PROFILE,
    projects: [{ id: 'pp-new', name: 'Work', createdAt: 2, members: [{ machineId: 'm', projectId: 'x' }] }],
  };
  expect(withoutListedProject(newer, target, registry)).toBeNull();
});

describe('withHubProjects', () => {
  it('adds a project only another machine has, by its name alone', () => {
    const got = withHubProjects([{ id: 'a', name: 'a' }], [row('b', true), row('c', false)]);
    expect(got.map((p) => p.name)).toEqual(['a', 'b', 'c']);
    expect(got[1]?.elsewhere).toBe(true);
  });
  it('does not repeat a project this list has under the same name', () => {
    const own = [{ id: 'a', name: 'PROD' }];
    expect(withHubProjects(own, [row('x', true, 'PROD'), row('y', false, 'prod ')])).toBe(own);
  });
  it('shows one row for a name several machines share', () => {
    const got = withHubProjects([], [row('x', true, 'CU AI'), row('y', false, 'CU AI')]);
    expect(got.map((p) => p.id)).toEqual(['x']);
  });
  it("leaves out a machine folder of one of the person's projects", () => {
    const own = [{ id: 'pp-1', name: 'Работа' }];
    expect(withHubProjects(own, [row('x', true, 'старое имя')], (m, p) => `${m}/${p}` === 'm/x')).toBe(own);
  });
  it("is the page's own list without the registry", () => {
    const own = [{ id: 'a', name: 'a' }];
    expect(withHubProjects(own, [])).toBe(own);
  });
});
