// @vitest-environment jsdom
// agent thoughts render Markdown instead of raw asterisks.
import { cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import '@/next/features/chat/markdown';
import Steps from '@/next/features/chat/steps';
import NowBlock from '@/next/features/chat/now';
import type { Entry } from '@/next/features/chat/types';

afterEach(cleanup);

describe('thought markdown rendering', () => {
  it('renders Markdown formatting in step thoughts', async () => {
    const entries: Entry[] = [
      { id: 't1', t: 'think', text: '**Retrieving previous text** from `docs/plan.md`' } as Entry,
    ];
    const { container } = render(<Steps steps={entries} live={false} />);
    await waitFor(() => {
      expect(container.querySelector('.hx-think strong')?.textContent).toBe('Retrieving previous text');
    });
    expect(container.querySelector('.hx-think code')?.textContent).toBe('docs/plan.md');
    expect(container.querySelector('.hx-think')?.textContent).not.toContain('**');
  });

  it('renders Markdown formatting in live tail thoughts', async () => {
    const { container } = render(
      <NowBlock
        now={{
          turnId: 't1',
          at: 1,
          thought: '**Inspecting assets** for `pitch.html`',
          action: null,
          word: null,
        }}
        startedAt={Date.now()}
        wait={null}
        machineName="vm"
      />,
    );
    await waitFor(() => {
      expect(container.querySelector('.hx-now__think strong')?.textContent).toBe('Inspecting assets');
    });
    expect(container.querySelector('.hx-now__think code')?.textContent).toBe('pitch.html');
    expect(container.querySelector('.hx-now__think')?.textContent).not.toContain('**');
  });
});
