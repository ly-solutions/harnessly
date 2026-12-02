// The registry of projects the hub keeps (GET <hub>/api/me/projects): the projects of every machine the person
// may open, a machine that sleeps among them. Asked only while the person's `hub-projects` switch is on;
// a runtime with no hub, a hub that says no or one that does not answer leaves the sidebar on the machine's own projects.
import { useEffect, useState } from 'react';
import { appConfig } from '@/platform/config';
import type { ISidebarProject } from '@/next/features/sidebar/types';
import { memberKey, profileProjectOf, withoutProject } from '@/next/features/sidebar/profile-layout';
import type { ProfileSidebar } from '@/next/protocol/v2';
import { useHubSwitches } from './hub-switches';
import { keepRead, keptRead } from '@/next/stores/kept-reads';

export interface IHubProject {
  id: string;
  name: string;
  machineId: string;
  machineName: string;
  asleep: boolean;
  /** «машина спит» when the machine is not on, said by the hub. */
  label?: string;
}

const EVERY_MS = 60_000;
const KEPT = 'hub-projects';

const readProjects = (v: unknown): IHubProject[] =>
  Array.isArray(v)
    ? v.filter(
        (p): p is IHubProject =>
          typeof p === 'object' &&
          p !== null &&
          typeof (p as IHubProject).id === 'string' &&
          typeof (p as IHubProject).name === 'string' &&
          typeof (p as IHubProject).machineId === 'string',
      )
    : [];
const NONE: readonly IHubProject[] = [];

/** Cached rows may draw at once, but only a fresh registry is safe to use when removing a project. */
export const useHubProjects = () => {
  const hubUrl = appConfig().hubUrl;
  const switches = useHubSwitches();
  const on = switches?.projects === true;
  // the rows the last page read draw until the hub answers.
  const [snapshot, setSnapshot] = useState(() => ({
    rows: readProjects(keptRead<unknown>(KEPT)),
    readyForDeletion: false,
  }));
  useEffect(() => {
    if (!hubUrl || !on) return undefined;
    let cancelled = false;
    const load = () => {
      fetch(`${hubUrl}/api/me/projects`, { credentials: 'include' })
        .then(async (res) => {
          if (!res.ok) return null;
          const list = readProjects(((await res.json()) as { projects?: unknown }).projects);
          keepRead(KEPT, list);
          return list;
        })
        // Offline: the rows the page has stay.
        .catch(() => null)
        .then((list) => {
          if (cancelled) return;
          if (list !== null) setSnapshot({ rows: list, readyForDeletion: true });
          else
            setSnapshot((previous) =>
              previous.readyForDeletion ? { ...previous, readyForDeletion: false } : previous,
            );
        });
    };
    load();
    const timer = setInterval(load, EVERY_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [hubUrl, on]);
  // Off, the rows kept from before are not shown: no setState in the effect for it (react-hooks/set-state-in-effect).
  return hubUrl && on ? snapshot : { rows: NONE, readyForDeletion: !hubUrl || switches !== null };
};

const nameKey = (name: string) => name.trim().toLocaleLowerCase();

export const profileHubProjects = (
  doc: ProfileSidebar,
  registry: readonly IHubProject[],
): readonly ISidebarProject[] => {
  const known = new Set(profileProjectOf(doc).keys());
  for (const m of doc.removedProjectMembers ?? []) known.add(memberKey(m.machineId, m.projectId));
  return withHubProjects(
    doc.projects.map(({ id, name }) => ({ id, name })).sort((a, b) => a.name.localeCompare(b.name)),
    registry,
    (machineId, projectId) => known.has(memberKey(machineId, projectId)),
  );
};

/** The registry collapses same-name rows, so remove all the member IDs behind the row, not the name. */
export const withoutListedProject = (
  doc: ProfileSidebar,
  target: ISidebarProject,
  registry: readonly IHubProject[],
): ProfileSidebar | null => {
  const index = profileProjectOf(doc);
  const project = target.elsewhere ? undefined : doc.projects.find((p) => p.id === target.id);
  if (target.elsewhere) {
    const machine = target.registryMachineId;
    if (!machine || index.has(memberKey(machine, target.id))) return null;
    if (!registry.some((p) => p.machineId === machine && p.id === target.id)) return null;
  } else if (!project) return doc;
  const members = registry.flatMap((p) =>
    nameKey(p.name) === nameKey(target.name) && !index.has(memberKey(p.machineId, p.id))
      ? [{ machineId: p.machineId, projectId: p.id }]
      : [],
  );
  return withoutProject(doc, project?.id ?? null, members);
};

/** The sidebar's projects with the registry's added. A project is the person's, not a machine's: the same name on
 *  several machines is one project, shown once and without the machine. A project the list already has (by id, by name,
 *  or, in the person's own sidebar, as a machine folder of one of its projects) is not repeated; a project only another
 *  machine has joins by its name alone. Such a row takes no chat from this machine (`elsewhere`). */
export const withHubProjects = (
  own: readonly ISidebarProject[],
  hub: readonly IHubProject[],
  inProfile: (machineId: string, projectId: string) => boolean = () => false,
): readonly ISidebarProject[] => {
  if (hub.length === 0) return own;
  const known = new Set(own.map((p) => p.id));
  const names = new Set(own.map((p) => nameKey(p.name)));
  const added: ISidebarProject[] = [];
  for (const p of hub) {
    if (known.has(p.id) || names.has(nameKey(p.name)) || inProfile(p.machineId, p.id)) continue;
    known.add(p.id);
    names.add(nameKey(p.name));
    added.push({ id: p.id, name: p.name, elsewhere: true, registryMachineId: p.machineId });
  }
  if (added.length === 0) return own;
  return [...own, ...added].sort((a, b) => a.name.localeCompare(b.name));
};
