// «ChatGPT» in the picker of the start page: the plan's models in a tab beside the agents', the sign-in right
// there while nobody is signed in. A model picked starts the chat; words in the field are its first question.
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createChat, loadModels } from '@/next/features/chatgpt/api';
import { gptChatsChanged, useGptSession, useGptSignedIn } from '@/next/features/chatgpt/store';
import { carryDraft } from '@/next/features/chatgpt/drafts';
import { readGeneration } from '@/next/stores/kept-reads';
import type { IPickerExtra } from '@/next/features/composer/model-picker';
import { askVoiceStart } from '@/next/features/voice-live/field';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';

const ChatGptSettings = lazy(() => import('@/next/features/chatgpt/settings-card'));

export const useGptExtra = (
  machine: MachineId | null,
  text: string,
  clear: () => void,
  destination = '',
): IPickerExtra | null => {
  const signedIn = useGptSignedIn(machine);
  const session = useGptSession();
  const pending = useRef<object | null>(null);
  useLayoutEffect(() => {
    // A changed field, a different machine or leaving the page withdraws this handoff.
    return () => {
      pending.current = null;
    };
  }, [machine, text, destination, session]);
  const [models, setModels] = useState<{
    machine: MachineId;
    generation: number;
    list: IPickerExtra['models'];
  } | null>(null);
  useEffect(() => {
    if (!machine || !signedIn) return undefined;
    const generation = readGeneration();
    let live = true;
    loadModels(machine).then(
      (list) => {
        if (live && generation === readGeneration())
          setModels({
            machine,
            generation,
            list: list.map((m) => ({ id: m.slug, label: m.name || m.slug })),
          });
      },
      () => {
        if (live && generation === readGeneration()) setModels({ machine, generation, list: [] });
      },
    );
    return () => {
      live = false;
    };
  }, [machine, signedIn, session]);
  if (!machine) return null;
  return {
    label: t('next.chatgpt.pick.label'),
    sub: t('next.chatgpt.pick.sub'),
    models: signedIn && models?.machine === machine && models.generation === session ? models.list : null,
    signIn: signedIn ? null : (
      <Suspense fallback={null}>
        <ChatGptSettings machine={machine} />
      </Suspense>
    ),
    onPick: (model, opts) => {
      if (pending.current || session !== readGeneration()) return;
      const request = {};
      pending.current = request;
      const generation = readGeneration();
      const words = text;
      createChat(machine, model ?? '', '').then(
        (chat) => {
          if (pending.current !== request || generation !== readGeneration()) return;
          pending.current = null;
          carryDraft(machine, chat.id, words, true);
          clear();
          gptChatsChanged(machine);
          goTo({ kind: ROUTE.chatgpt, id: chat.id, machine });
          // The chat's voice (voice-live-gpt.tsx) takes the ask as its field comes on screen.
          if (opts?.voice) askVoiceStart();
        },
        () => {
          if (pending.current !== request || generation !== readGeneration()) return;
          pending.current = null;
          goTo({ kind: ROUTE.settings, section: 'models' });
        },
      );
    },
  };
};
