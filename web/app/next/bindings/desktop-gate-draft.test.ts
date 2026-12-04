import { describe, expect, it } from 'vitest';
import { gateDraftLabel, gateDraftOf } from '@/next/bindings/desktop-gate-draft';
import type { GatesView } from '@/next/stores/conversation';

describe('the desktop gate draft', () => {
  const routed = new URL(
    'https://example.com/agents/?c=agent%3Amac%3Atab-a#hlGateDraft=q%3Aone&hlGateItem=0&hlGateOption=1',
  );

  it('only carries references to the selected chat and option', () => {
    expect(gateDraftOf(routed)).toEqual({
      machine: 'mac',
      chat: 'tab-a',
      gate: 'q:one',
      item: 0,
      option: '1',
    });
    expect(
      gateDraftOf(new URL('https://example.com/agents/#hlGateDraft=q:one&hlGateItem=0&hlGateOption=1')),
    ).toBeNull();
  });

  it('copies the real label and skips a closed gate', () => {
    const draft = gateDraftOf(routed)!;
    const view: GatesView = {
      questions: [
        {
          id: 'q:one',
          conversationId: 'tab-a',
          turnId: 'c:fixture#0',
          state: { k: 'open' },
          askedAt: 1,
          items: [
            {
              header: '',
              question: 'Как продолжить?',
              multi: false,
              options: [
                { label: 'Продолжай', description: null, preview: null },
                { label: 'Вечером', description: null, preview: null },
              ],
            },
          ],
        },
      ],
      permissions: [],
    };
    expect(gateDraftLabel(view, draft)).toBe('Вечером');
    view.questions[0].state = { k: 'answered', at: 2, byDevice: 'desktop' };
    expect(gateDraftLabel(view, draft)).toBe('');
  });
});
