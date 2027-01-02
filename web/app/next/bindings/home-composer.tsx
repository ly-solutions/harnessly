// The start page's field: the first message creates a conversation on the active machine and opens it (spec §3,
// conversation.create with `first`). The field is busy-free and the words stay in it until the machine has created
// the chat; if it refuses, they are still there and the reason is on screen.
import { automationIntents, useAutomationIntent } from '@/next/stores/automation-intent';
import { automationOverhead, withAutomation } from '@/next/features/composer/automation-context';
import { uploadSrc } from '@/next/commands/uploads';
import { AttachmentSrc } from '@/next/ui/attachment-thumb';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { uuidv7 } from '@/next/core/ids';
import { pageClock } from '@/next/core/clock';
import { useBeta } from '@/next/stores/beta';
import { launchModel, type IModelChoice } from '@/next/features/composer/agents';
import { choiceKey, launchPrompt, toggleChoice } from '@/next/features/composer/multi-model';
import { createConversation, setConversationApps, type NewConversation } from '@/next/commands';
import { useLocalBrowserAhead, plainPrompt } from '@/next/lib/native/local-browser';
import { failureText } from '@/next/bindings/outcome';
import type { OpFailure } from '@/next/stores/ops';
import { useAgentLimits, useMachineLimits } from '@/next/bindings/use-limits';
import { useProviderAccounts } from '@/next/bindings/use-provider-accounts';
import { limitsOwnerOf } from '@/next/features/limits/model';
import { useUploads } from '@/next/bindings/use-uploads';
import { applyAgyMode } from '@/next/features/composer/agents';
import { rememberChoice } from '@/next/features/composer/start-choice';
import { useStartChoice } from '@/next/bindings/use-start-choice';
import { useSlashSource } from '@/next/bindings/slash-source';
import { UI_REQUEST, requestUi } from '@/next/stores/ui-requests';
import type { ISlashActions } from '@/next/features/composer/slash-model';
import ScreenField from '@/next/features/composer/one-field';
import { useVoiceNow } from '@/next/features/voice-live/field';
import KindSwitch, {
  CHAT_KIND,
  setChatKind,
  useChatKind,
  useKindKey,
} from '@/next/features/composer/kind-switch';
import type { IModelPickerProps } from '@/next/features/composer/model-picker';
import { useGptExtra } from '@/next/bindings/use-gpt-extra';
import type { Conversation, ConvId, MachineId } from '@/next/protocol/v2';
import { NEW_CHAT } from '@/next/stores/drafts';
import { firstDraft } from '@/next/bindings/first-draft';
import { onReadsForgotten } from '@/next/stores/kept-reads';
import { queueChat } from '@/next/commands/queued-chats';
import { beginStartingChat, startingChatFailed, startingChatMade } from '@/next/commands/starting-chats';
import { newChatChoiceStore } from '@/next/stores/new-chat';
import { createStore, useStore } from '@/next/core/store';
import { useDraftField } from '@/next/bindings/use-draft';
import { useFieldStash } from '@/next/bindings/use-stash';
import { MENTION_KIND, removeMention, useMentions, withMentions } from '@/next/stores/mentions';
import { useMachine, agyBridgedOf, DEFAULT_LIMITS, limitsOf } from '@/next/stores/machines';
import { useVoice } from '@/next/bindings/use-voice';
import VoiceStart from '@/next/features/voice-live/voice-start';
import { askVoiceStart } from '@/next/features/voice-live/field';
import { useTakesMenu } from '@/next/bindings/use-takes';
import DockBar from '@/next/features/composer/dock-bar';
import { useEnterSends } from '@/next/stores/me';
import { useDefaultCwd, useProjects } from '@/next/stores/projects';
import { addDraftRef, removeDraftRef } from '@/next/stores/drafts';
import { refKey } from '@/next/features/chat/attached';
import { designThumb } from '@/next/features/composer/attach-sources';
import type { IPlusAttach } from '@/next/features/composer/plus-menu';
import type { IPlusApps } from '@/next/features/composer/apps-pane';
import type { DockNotice } from '@/next/features/composer/types';
import { withApp } from '@/next/features/app-main/chat-apps';
import { openConnectProvider } from '@/next/bindings/connect-provider';
import { ROUTE, goTo } from '@/next/routes/routes';
import { REFS_MAX } from '@/next/protocol/v2';
import { settled } from '@/next/bindings/outcome';
import { newChatScope, reportNewChatPromptSent, useTargetPrompt } from '@/next/bindings/target-prompt';
import { t } from '@/next/i18n';
import { toast } from '@/next/ui/toast';
import { Button } from '@/next/ui/button';

const FIRST_SEND_TIMEOUT_MS = 30_000;

interface IFirstSend {
  background?: boolean;
  text: string;
  talk: boolean;
  first: NonNullable<NewConversation['first']>;
}

interface IWaitingSend {
  message: IFirstSend;
  until: number;
  phase: 'waiting' | 'expired';
}

const NO_MACHINES = { kind: 'noMachines' } as const satisfies DockNotice;
const SIGN_IN = {
  kind: 'signIn',
  onOpen: () => goTo({ kind: ROUTE.settings, section: 'models' }),
} as const satisfies DockNotice;

/** The folder a new conversation starts in: where the machine's latest one works, else the machine's default one. */
export const startFolder = (
  convs: readonly Conversation[] | null,
  machine: MachineId,
  defaultCwd: string | null = null,
): string | null => {
  // A delegated chat works in its own folder (podchaty/<name>): the person's next chat does not follow it there, nor
  // a chat that once started in such a folder by following it.
  const own = (convs ?? []).filter((c) => c.machineId === machine);
  const delegated = new Set(own.filter((c) => c.parentId).map((c) => c.cwd));
  const latest = own
    .filter((c) => !c.parentId && !delegated.has(c.cwd))
    .sort((a, b) => b.createdAt - a.createdAt)[0];
  return latest?.cwd ?? defaultCwd;
};

interface IHomeComposerProps {
  backgroundEnabled?: boolean;
  machine: MachineId | null;
  conversations: readonly Conversation[] | null;
  /** The project the chat starts in (picked in the sidebar); without one it starts in the usual folder. */
  projectId?: string | null;
  /** The project is the person's (the cluster keeps the sidebar): this gives its project on the machine the chat
   *  starts on, made there when it has none. Without it the project is the machine's own. */
  resolveProject?: (projectId: string, machine: MachineId) => Promise<string>;
  onCreated: (id: ConvId) => void;
  /** The chat opens at once, before the machine has made it: the address of its starting screen (starting-chats.ts).
   *  Without it the field waits for the machine and opens the chat with onCreated. */
  onStarting?: (key: string) => void;
  /** The machine the chat starts on, picked in the model's popover; its agents are this machine's. */
  machines?: IModelPickerProps['machine'];
  /** Not one of the person's machines answers: a warning over the field. */
  allMachinesOff?: boolean;
  /** none of the person's machines answers now: the chat is left with the hub, which makes it on the machine
   *  once it answers. */
  queueWhenSilent?: boolean;
  /** The chat waits in the hub: the item to open. */
  onQueued?: (itemId: string) => void;
  /** Over the field, inside the dock: the greeting, which stays over the field's top edge however the dock moves. */
  above?: ReactNode;
  /** Under the field, inside the dock: what stays below the field however far it grows (the places to open). */
  below?: ReactNode;
}

const noChat = () => undefined;

/** GitHub #108: a folder the machine said is gone; kept beside the field, which leaves the screen as a chat starts. */
const goneFolderStore = createStore<string | null>(null);

const createFailed = (f: OpFailure, place: NewConversation['where']) => {
  if (f.r === 'refused' && f.code === 'not-found' && 'cwd' in place) {
    goneFolderStore.set(place.cwd);
    toast(t('next.newChat.folderGone', { folder: place.cwd }), { tone: 'warning' });
    return;
  }
  toast(t('next.newChat.failed'), { tone: 'error', description: failureText(f) });
};

const HomeComposer = ({
  backgroundEnabled = false,
  machine,
  conversations,
  projectId = null,
  resolveProject,
  onCreated,
  onStarting,
  machines = null,
  allMachinesOff = false,
  queueWhenSilent = false,
  onQueued,
  above = null,
  below = null,
}: IHomeComposerProps) => {
  const automation = useAutomationIntent(NEW_CHAT);
  const intent = automation.intent;
  const adminOnly = useMachine(machine)?.machine.mine === false;
  const enterSends = useEnterSends();
  // Arriving with something taken from the Apps screen, the person goes on in the field.
  const field = useRef<HTMLTextAreaElement>(null);
  const { text, files, refs, setText, read } = useDraftField(NEW_CHAT, field);
  const waiting = useRef<IWaitingSend | null>(null);
  const [sendWait, setSendWait] = useState<IWaitingSend | null>(null);
  const updateWait = useCallback((value: IWaitingSend | null) => {
    waiting.current = value;
    setSendWait(value);
  }, []);
  const editText = useCallback(
    (value: string) => {
      // An edit changes what the person wants to send, so it ends the old request.
      if (waiting.current) updateWait(null);
      setText(value);
    },
    [setText, updateWait],
  );
  const keepDraft = useCallback(
    (message: IFirstSend) => {
      if (!read() && message.text) setText(message.text);
    },
    [read, setText],
  );
  // «Задача | Разговор» over the field: a talk sends the words to a plain chat with a model instead of an agent.
  const kind = useChatKind();
  // A talk on the voice has its bar at the top of the screen: the switch gives it the place.
  const voiceNow = useVoiceNow();
  const changeKind = (next: typeof kind) => {
    if (waiting.current) updateWait(null);
    if (next === CHAT_KIND.talk) automationIntents.delete(NEW_CHAT);
    setChatKind(next);
  };
  useKindKey(field, kind, changeKind);
  const { choice, agents, onPick, signIn, targetMachine, machineFor } = useStartChoice(machine);
  const effectiveMachine = targetMachine ?? machine;
  const gptExtra = useGptExtra(
    machine,
    text,
    () => editText(''),
    JSON.stringify([kind, effectiveMachine, projectId, choice?.provider, choice?.model, choice?.profile]),
  );
  const plainTalk = kind === CHAT_KIND.talk && gptExtra !== null;
  const effectiveMachineView = useMachine(effectiveMachine);
  // The apps picked in «+» for the chat to be: turned on in it as soon as the machine has made it.
  const [apps, setApps] = useState<string[]>([]);
  const mentions = useMentions(NEW_CHAT);
  const stash = useFieldStash(NEW_CHAT);
  const uploads = useUploads(effectiveMachine, NEW_CHAT, files, true);
  const {
    notice: voiceNotice,
    insert,
    ...voice
  } = useVoice(effectiveMachine, text, editText, read, NEW_CHAT);
  const takes = useTakesMenu(insert);
  const [creating, setCreating] = useState(false);
  const submitRef = useRef<(message?: IFirstSend) => void>(() => undefined);
  /** The next submit is the voice button's (VoiceStart): it starts the talk in the chat it makes. */
  const talkRef = useRef(false);
  useLayoutEffect(() => {
    const stop = onReadsForgotten(() => {
      updateWait(null);
      setCreating(false);
      talkRef.current = false;
      setApps([]);
    });
    return () => {
      stop();
    };
  }, [updateWait]);
  useEffect(() => {
    if (mentions.length > 0 || intent) field.current?.focus();
    // Only on arrival: a chip added or removed later leaves the focus where the person put it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const defaultCwd = useDefaultCwd(effectiveMachine);
  // GitHub #108: the folder of the latest chat may be gone; the machine refuses a chat there, and the next one starts
  // in the machine's default folder.
  const goneFolder = useStore(goneFolderStore);
  const kept = effectiveMachine ? startFolder(conversations, effectiveMachine, defaultCwd ?? null) : null;
  const cwd =
    kept !== null && kept === goneFolder
      ? defaultCwd && defaultCwd !== goneFolder
        ? defaultCwd
        : null
      : kept;
  // Several models for one prompt (a beta function): the pill's choice and its companions.
  const { multiModel } = useBeta();
  const [more, setMore] = useState<IModelChoice[]>([]);
  const requested = useStore(newChatChoiceStore);
  // A launch from Settings targets exactly one account, even with a multi-model draft open.
  if (requested && requested.machine === machine && more.length > 0) setMore([]);
  useEffect(() => {
    if (!requested || requested.machine !== machine || newChatChoiceStore.get() !== requested) return;
    newChatChoiceStore.set(null);
    setChatKind(CHAT_KIND.task);
    onPick(requested.choice);
  }, [requested, machine, onPick]);
  const companions = useMemo(() => (multiModel && !intent ? more : []), [multiModel, more, intent]);
  const multi = useMemo(() => {
    if (!multiModel || !choice) return undefined;
    const chosen = [choice, ...more];
    return {
      chosen,
      onToggle: (next: IModelChoice) => {
        const set = toggleChoice(chosen, next);
        if (choiceKey(set[0]) !== choiceKey(choice)) onPick(set[0]);
        setMore(set.slice(1));
      },
    };
  }, [multiModel, choice, more, onPick]);
  // Another model on the pill is the one model again; a change of depth keeps the companions.
  const onPickOne = (next: IModelChoice) => {
    if (!choice || choiceKey(next) !== choiceKey(choice)) setMore([]);
    onPick(next);
  };
  const limits = useAgentLimits(effectiveMachine, limitsOwnerOf(choice), choice?.model);
  const allLimits = useMachineLimits(effectiveMachine);
  const accounts = useProviderAccounts({
    provider: choice?.provider ?? null,
    profile: choice?.profile ?? null,
    machine: effectiveMachine,
    onSwitchMachine: machines?.onPick,
  });
  // «/» on the start page: the commands that may start a chat, the model and depth of the pill, the earlier sessions.
  const slashActions = useMemo<ISlashActions>(() => ({ resume: () => requestUi(UI_REQUEST.resume) }), []);
  const slash = useSlashSource({
    machine: effectiveMachine,
    conv: null,
    provider: choice?.provider ?? null,
    cwd,
    actions: slashActions,
    onChat: noChat,
  });

  // no machine answers: the chat waits in the hub. One plain message on one model, in a folder or the
  // machine's own project; what needs the machine now (attachments, several models, the person's project) says so.
  const queueFirst = useCallback(
    (on: MachineId, done: (itemId: string) => void, message: IFirstSend) => {
      if (files.length > 0 || message.first.attachments?.length) {
        toast(t('next.queuedChat.noAttachments'), { tone: 'warning' });
        return;
      }
      if (companions.length > 0) {
        toast(t('next.queuedChat.oneModel'), { tone: 'warning' });
        return;
      }
      if (projectId && resolveProject) {
        toast(t('next.queuedChat.noProject'), { tone: 'warning' });
        return;
      }
      let where: NewConversation['where'] | null = null;
      if (projectId) where = { projectId };
      else if (cwd) where = { cwd };
      if (!where) {
        toast(t('next.newChat.noFolder'), { tone: 'warning' });
        return;
      }
      setCreating(true);
      if (choice) rememberChoice(choice);
      const owner = firstDraft(message.text);
      void queueChat(on, {
        where,
        provider: choice?.provider ?? 'claude',
        ...(choice?.profile ? { profile: choice.profile } : {}),
        model: choice?.model ? launchModel({ ...choice, model: choice.model }) : null,
        first: { text: message.first.text, refs: message.first.refs },
      }).then((res) => {
        if (!owner.current()) return;
        setCreating(false);
        if (!res.ok) {
          toast(t('next.queuedChat.notQueued'), { tone: 'error' });
          return;
        }
        owner.clear(uploads.reset);
        toast(t('next.queuedChat.queued'), { tone: 'info' });
        done(res.item.id);
      });
    },
    [files, uploads, companions, projectId, resolveProject, cwd, choice],
  );

  const targetScope = newChatScope(effectiveMachine, projectId, cwd);
  const attachBrowser = useLocalBrowserAhead(effectiveMachine, null, targetScope);
  const onSubmit = useCallback(
    async (queued?: IFirstSend, background = false) => {
      if (creating || waiting.current?.phase === 'waiting') return;
      // The voice button asked (VoiceStart): the chat starts empty unless something is typed, and its field begins the talk.
      const talk = queued?.talk ?? talkRef.current;
      talkRef.current = false;
      if (!queued && plainTalk && gptExtra) {
        if (gptExtra.signIn) {
          toast(t('next.kind.talkSignIn'), { tone: 'info' });
          goTo({ kind: ROUTE.settings, section: 'models' });
          return;
        }
        // «Разговор» by voice: the plain chat with the model is made (empty unless words are typed) and talks at once.
        if (text.trim() === '' && !talk) return;
        gptExtra.onPick(gptExtra.models?.[0]?.id ?? null, { voice: talk });
        return;
      }
      // GitHub #117: the machine picked for the chat is off: the text and files stay, nothing goes to another machine.
      const dest = machines?.choices.find((c) => c.id === machines.current);
      if (dest?.off && (!effectiveMachine || dest.id === effectiveMachine)) {
        toast(t('next.newChat.destOff', { machine: dest.name }), { tone: 'warning' });
        return;
      }
      if (uploads.uploading) {
        toast(t('next.composer.uploadingWait'), { tone: 'info' });
        return;
      }
      const written = queued?.text ?? (read() || text);
      if (intent && adminOnly) {
        toast(t('next.automation.unavailable'), { tone: 'warning' });
        return;
      }
      if (intent && !written.trim() && !uploads.ready.length && !refs.length && !mentions.length) return;
      const message = queued ?? {
        background: background && !talk,
        text: written,
        talk,
        first: {
          text: applyAgyMode(withAutomation(withMentions(mentions, written.trim()), intent), choice),
          attachments: [...uploads.ready],
          refs: [...refs],
        },
      };
      if (!effectiveMachine || conversations === null) {
        updateWait({ message, until: pageClock().now() + FIRST_SEND_TIMEOUT_MS, phase: 'waiting' });
        return;
      }
      if (talk && queueWhenSilent) {
        toast(t('next.newChat.connecting'), { tone: 'info' });
        return;
      }
      if (queueWhenSilent && onQueued) {
        const check = attachBrowser(message.text, false, true);
        if (check && !(await check)) return;
        queueFirst(effectiveMachine, message.background ? noChat : onQueued, message);
        return;
      }
      const first = message.first;
      const hasFirst =
        !talk || written.trim() !== '' || Boolean(first.attachments?.length || first.refs?.length);
      let where: NewConversation['where'] | null = null;
      if (projectId) where = { projectId };
      else if (cwd) where = { cwd };
      if (!where) {
        toast(t('next.newChat.noFolder'), { tone: 'warning' });
        return;
      }
      // The bar over the field says what to do: a chat started on a signed-out agent would only wait for it.
      if (signIn) return;
      const request = attachBrowser(written || first.text, !talk && !!choice && companions.length > 0);
      const accepted = request ? await request : plainPrompt;
      if (!accepted) return;
      const attach = accepted;
      setCreating(true);
      if (choice) rememberChoice(choice);
      const on = effectiveMachine;
      const owner = firstDraft(written);
      // The chat's screen opens now, with its first message and the agent starting; the machine's answer gives it its id.
      const key =
        onStarting && !message.background ? beginStartingChat(hasFirst ? written.trim() : '') : null;
      if (key && onStarting) onStarting(key);
      const opened = (id: ConvId) => {
        if (key) startingChatMade(key, id);
        else if (message.background)
          toast(t('next.sidebar.inbox.started'), {
            action: { label: t('next.sidebar.inbox.open'), onClick: () => onCreated(id) },
          });
        else onCreated(id);
      };
      const failed = () => {
        setCreating(false);
        if (key) startingChatFailed(key);
      };
      if (projectId && resolveProject) {
        resolveProject(projectId, on).then(
          (own) => send(on, { projectId: own }),
          (err: Error) => {
            if (!owner.current()) return;
            failed();
            toast(t('next.newChat.failed'), { tone: 'error', description: err.message });
          },
        );
        return;
      }
      send(on, where);

      // The apps picked in «+» go on in the chats the machine has made; a refusal is told, the chat itself is there.
      function turnOnApps(chats: readonly { machine: MachineId; id: ConvId }[]) {
        if (apps.length === 0) return;
        const list = [...apps];
        setApps([]);
        chats.forEach(({ machine: on, id }) => {
          settled(setConversationApps(on, id, list)).catch((e: unknown) =>
            toast(t('next.chatapps.failed'), {
              tone: 'error',
              description: e instanceof Error ? e.message : undefined,
            }),
          );
        });
      }

      // GitHub #112: a file attached under a hub is in the hub's store (hub:<sha>); the machine that makes the chat
      // takes its copy from there, so it does not matter which machine the chat lands on.
      function send(target: MachineId, place: NewConversation['where']) {
        if (!owner.current()) return;
        // Harnessly Desktop: the browser of this computer goes with the prompt (lib/native/local-browser.ts).
        const firstOut = first.text.trim() ? { ...first, ...attach(first.text) } : first;
        if (choice && companions.length > 0 && !talk) {
          // One chat on each model, each in a worktree of its own, grouped under the prompt.
          const launch = { id: uuidv7(), prompt: launchPrompt(written) };
          const started = [choice, ...companions].map((pick) => {
            const on = machineFor(pick) ?? target;
            const one = createConversation(on, {
              where: place,
              provider: pick.provider,
              ...(pick.profile ? { profile: pick.profile } : {}),
              model: pick.model
                ? launchModel({ ...pick, model: pick.model, permission: choice.permission ?? null })
                : null,
              first,
              launch,
              worktree: true,
            });
            return { on, one };
          });
          void Promise.all(
            started.map(async ({ on, one }) => {
              const [st, id] = await Promise.all([one.done, one.conversation]);
              if (owner.current() && st.k === 'failed') createFailed(st.failure, place);
              return id ? [{ machine: on, id }] : [];
            }),
          ).then((all) => {
            if (!owner.current()) return;
            const chats = all.flat();
            const made = chats[0]?.id;
            if (!made) {
              failed();
              return;
            }
            reportNewChatPromptSent(targetScope, written, made);
            owner.clear(uploads.reset);
            turnOnApps(chats);
            setMore([]);
            setCreating(false);
            opened(made);
          });
          return;
        }
        const created = createConversation(target, {
          where: place,
          provider: choice?.provider ?? 'claude',
          ...(choice?.profile ? { profile: choice.profile } : {}),
          model: choice?.model ? launchModel({ ...choice, model: choice.model }) : null,
          ...(hasFirst ? { first: firstOut } : {}),
        });
        void created.done.then((st) => {
          if (owner.current() && st.k === 'failed') {
            failed();
            createFailed(st.failure, place);
          }
        });
        void created.conversation.then((id) => {
          if (!id || !owner.current()) return;
          reportNewChatPromptSent(targetScope, written, id);
          owner.clear(uploads.reset);
          turnOnApps([{ machine: target, id }]);
          setCreating(false);
          // The new chat's field takes the ask as it comes on screen (voice-live.tsx).
          if (talk) askVoiceStart();
          opened(id);
        });
      }
    },
    [
      effectiveMachine,
      targetScope,
      attachBrowser,
      machineFor,
      intent,
      adminOnly,
      creating,
      cwd,
      projectId,
      text,
      mentions,
      refs,
      apps,
      uploads,
      onCreated,
      onStarting,
      choice,
      signIn,
      companions,
      conversations,
      read,
      resolveProject,
      machines,
      queueWhenSilent,
      onQueued,
      queueFirst,
      plainTalk,
      gptExtra,
      updateWait,
    ],
  );
  useLayoutEffect(() => {
    submitRef.current = onSubmit;
  });
  const startState = machine === null ? 'machine' : conversations === null ? 'conversations' : 'ready';
  const ready = startState === 'ready';
  const resumeSend = useCallback(
    (request: IWaitingSend) => {
      if (waiting.current !== request) return;
      updateWait(null);
      keepDraft(request.message);
      submitRef.current(request.message);
    },
    [keepDraft, updateWait],
  );
  useEffect(() => {
    if (sendWait?.phase !== 'waiting') return;
    const clock = pageClock();
    const expire = () => {
      if (waiting.current !== sendWait) return;
      keepDraft(sendWait.message);
      updateWait({ ...sendWait, phase: 'expired' });
    };
    const remaining = sendWait.until - clock.now();
    if (remaining <= 0) expire();
    else if (ready) resumeSend(sendWait);
    else {
      const timer = clock.setTimeout(expire, remaining);
      return () => clock.clearTimeout(timer);
    }
  }, [keepDraft, ready, resumeSend, sendWait, updateWait]);
  const submitCurrent = useCallback(() => {
    const request = waiting.current;
    if (request?.phase === 'expired') resumeSend(request);
    else submitRef.current();
  }, [resumeSend]);

  // What «+» attaches besides files, as in a chat; the folder is the project's of the new chat (the chip over the field),
  // else where the machine starts chats. A pick only adds a chip: nothing opens before the chat exists.
  const machineProjects = useProjects(machine);
  const projectPath = projectId ? machineProjects.find((p) => p.id === projectId)?.path : undefined;
  const scopeCwd = projectPath ?? cwd;
  const attachedKeys = useMemo(() => new Set(refs.map(refKey)), [refs]);
  const attach = useMemo<IPlusAttach | null>(
    () =>
      machine
        ? {
            scope: { machine, cwd: scopeCwd },
            attached: attachedKeys,
            onAttach: (row) => addDraftRef(NEW_CHAT, row.ref, REFS_MAX),
            projectHint: 'next.attach.projectHintHome',
          }
        : null,
    [machine, scopeCwd, attachedKeys],
  );
  const plusApps = useMemo<IPlusApps | null>(
    () =>
      // Apps run in Claude Code chats for now.
      machine && choice?.provider === 'claude'
        ? {
            machine,
            on: apps,
            onPick: (id, next) => setApps((on) => withApp(on, id, next)),
            onAll: () => goTo({ kind: ROUTE.apps }),
          }
        : null,
    [machine, choice?.provider, apps],
  );
  const refChips = useMemo(
    () =>
      refs.map((r) => ({
        ...r,
        thumb: r.kind === 'design' && machine ? designThumb(machine, r.id) : null,
      })),
    [refs, machine],
  );

  const startTalk = useCallback(() => {
    if (waiting.current?.phase === 'waiting') return;
    if (waiting.current) updateWait(null);
    talkRef.current = true;
    submitRef.current();
  }, [updateWait]);
  const isWaiting = sendWait?.phase === 'waiting';

  const srcOf = useCallback((item: { id: string }) => (machine ? uploadSrc(machine, item) : null), [machine]);
  const targetSuggestion = useTargetPrompt({
    enabled:
      !plainTalk &&
      !adminOnly &&
      !!effectiveMachineView &&
      effectiveMachineView.machine.mine !== false &&
      !allMachinesOff &&
      !queueWhenSilent &&
      !signIn &&
      !voiceNow &&
      !intent &&
      !isWaiting &&
      !creating &&
      text === '' &&
      uploads.attachments.length === 0 &&
      refs.length === 0 &&
      mentions.length === 0,
    projectId: projectId ?? null,
    cwd,
    machineId: effectiveMachine,
  });

  return (
    <AttachmentSrc.Provider value={srcOf}>
      <div
        className="hx-dock"
        data-start-state={startState}
        data-creating={creating || undefined}
        data-kind={plainTalk ? 'talk' : 'task'}
      >
        {above}
        <div className="hx-enter" data-enter="up" data-eb="520" data-ed="700">
          {/* The switch stands at the top of the stage, in the middle (kind-switch.tsx «top»), not over the field. */}
          {gptExtra && !voiceNow && <KindSwitch value={kind} onChange={changeKind} top />}
          <DockBar
            notice={voiceNotice ?? (allMachinesOff ? NO_MACHINES : signIn && !plainTalk ? SIGN_IN : null)}
          />
          <ScreenField
            glideOut="chat"
            enterSends={enterSends}
            value={sendWait?.message.text ?? text}
            onChange={editText}
            onSubmit={submitCurrent}
            onBackgroundSubmit={backgroundEnabled && !plainTalk ? () => onSubmit(undefined, true) : undefined}
            sending={isWaiting || (backgroundEnabled && creating)}
            sendStatus={isWaiting ? t('next.newChat.waitingToSend') : undefined}
            automation={
              plainTalk || (adminOnly && !intent)
                ? undefined
                : {
                    ...automation,
                    toggle: () => {
                      updateWait(null);
                      automation.toggle();
                    },
                  }
            }
            mode="new"
            suggestion={targetSuggestion}
            onStop={() => Promise.resolve()}
            placeholder={plainTalk ? t('next.kind.talkPlaceholder') : undefined}
            // A talk puts the pill and the limits away (they fold, composer.tsx Tuck), not out of the field at once.
            tucked={plainTalk}
            picker={
              choice
                ? {
                    value: choice,
                    agents,
                    locked: false,
                    onChange: onPickOne,
                    mediaMachine: effectiveMachine,
                    multi: intent ? undefined : multi,
                    machine: machines,
                    accounts,
                    allLimits,
                    onConnectProvider: openConnectProvider,
                    extra: intent ? null : gptExtra,
                  }
                : null
            }
            slash={slash}
            quotes={mentions.map((m) => ({
              id: m.id,
              label: m.label,
              remark: false,
              icon: m.kind === MENTION_KIND.mr ? 'git-pull-request' : 'at-sign',
            }))}
            onRemoveQuote={(id) => removeMention(NEW_CHAT, id)}
            inputRef={field}
            stash={stash}
            takes={voice.onMic ? takes : null}
            refs={refChips}
            onRemoveRef={(ref) => removeDraftRef(NEW_CHAT, ref)}
            attach={attach}
            apps={plainTalk ? null : plusApps}
            attachments={uploads.attachments}
            onFiles={
              choice?.provider === 'antigravity' && !agyBridgedOf(effectiveMachineView)
                ? () => toast(t('next.agents.noNativeAttachments'), { tone: 'info' })
                : uploads.onFiles
            }
            onRemoveAttachment={uploads.onRemove}
            onRetryAttachment={uploads.onRetry}
            tools={
              !intent && (
                <VoiceStart machine={effectiveMachine} busy={creating || isWaiting} onStart={startTalk} />
              )
            }
            {...voice}
            limits={limits}
            maxText={
              (effectiveMachine ? limitsOf(effectiveMachine) : DEFAULT_LIMITS).maxText -
              automationOverhead(intent)
            }
          />
        </div>
        {below}
        {sendWait?.phase === 'expired' && (
          <div className="hx-hello__busy" role="alert">
            {t('next.newChat.waitingTimedOut')}{' '}
            <Button size="sm" variant="ghost" onClick={() => resumeSend(sendWait)}>
              {t('next.newChat.trySendingAgain')}
            </Button>
          </div>
        )}
        {creating && (
          <div className="hx-hello__busy" role="status">
            {t('next.newChat.creating')}
          </div>
        )}
      </div>
    </AttachmentSrc.Provider>
  );
};

export default HomeComposer;
