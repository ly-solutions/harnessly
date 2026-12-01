// @vitest-environment jsdom
import { cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useHubProjects } from './hub-projects';

vi.mock('@/platform/config', () => ({ appConfig: () => ({ hubUrl: 'https://hub.example.com' }) }));
vi.mock('./hub-switches', () => ({ useHubSwitches: () => ({ projects: true }) }));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('does not mark a cached project registry ready for deletion until the hub answers', async () => {
  let reply!: (response: Response) => void;
  vi.stubGlobal(
    'fetch',
    () =>
      new Promise<Response>((resolve) => {
        reply = resolve;
      }),
  );
  const { result } = renderHook(useHubProjects);
  expect(result.current.readyForDeletion).toBe(false);

  const projects = [{ id: 'prj-work', name: 'Work', machineId: 'old', machineName: 'Old', asleep: true }];
  reply(new Response(JSON.stringify({ projects })));
  await waitFor(() => expect(result.current).toEqual({ rows: projects, readyForDeletion: true }));
});
