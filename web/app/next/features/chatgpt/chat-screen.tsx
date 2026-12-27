import { distinctFiles } from '@/next/features/composer/distinct-files';
// A conversation with ChatGPT: the feed and the field of a chat, without an agent — no terminal, no tools,
// no files of the machine. The question goes to the machine, which asks ChatGPT on the person's plan and streams the
// answer back; the model and the depth of thinking are the plan's own.
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react';
import Composer from '@/next/features/composer/composer';
import { reportChatPromptSent, useTalkPrompt } from '@/next/bindings/next-prompt';
import { useMachine } from '@/next/stores/machines';
import KindSwitch, { CHAT_KIND, setChatKind } from '@/next/features/composer/kind-switch';
import { draftsStore, NEW_CHAT, setDraftText } from '@/next/stores/drafts';
import { mentionsStore } from '@/next/stores/mentions';
import { automationIntents } from '@/next/stores/new-chat';
import type { ComposerMode } from '@/next/features/composer/types';
import CopyButton from '@/next/features/chat/copy-button';
import {
  fileUrl,
  followAnswer,
  deleteChat,
  loadChat,
  loadModels,
  loadState,
  refusalCode,
  sendMessage,
  stopAnswer,
} from '@/next/features/chatgpt/api';
import GptChatMenu from '@/next/features/chatgpt/chat-menu';
import ModelChip from '@/next/features/chatgpt/model-chip';
import {
  canSuggestForReply,
  GPT_FILE_TYPES,
  GPT_IMAGE_TYPES,
  GPT_STATUS,
  refusalKey,
  USAGE_URL,
  type IGptChat,
  type IGptChatSummary,
  type IGptMessage,
  type IGptModel,
  type IGptUpload,
} from '@/next/features/chatgpt/model';
import {
  gptChatsChanged,
  guardGptFailure,
  noteGptDetail,
  renameGptChat,
  useGptChats,
  useGptDenied,
  useGptSession,
} from '@/next/features/chatgpt/store';
import { forgetGptDraft, useGptDraft, type IPicked } from '@/next/features/chatgpt/drafts';
import { readGeneration } from '@/next/stores/kept-reads';
import { t } from '@/next/i18n';
import { useLinkRestored } from '@/next/stores/connection';
import { useMe } from '@/next/stores/me';
import { goTo, HOME } from '@/next/routes/routes';
import { GPT_VOICE_EVENT, gptConv, onGptVoice, setGptPick } from '@/next/features/chatgpt/voice-bridge';
import { VoiceSlot } from '@/next/features/voice-live/voice-layer';
import { useVoiceNow } from '@/next/features/voice-live/field';
import type { MachineId } from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import LoadFailed, { LOAD_FAILED_SIZE } from '@/next/ui/load-failed';
import { usePresentFlag } from '@/next/ui/presence';
import '@/next/styles/chatgpt.css';

// The answer's Markdown, loaded as the chat's own is (md.tsx), without its pictures from the machine's paths: this chat
// has no access to the machine's files.
const Markdown = lazy(() => import('@/next/features/chat/markdown'));

const MAX_TEXT = 200_000;
const FILE_MAX = 20 << 20;
const FILES_MAX = 8;
const NOTE_EXIT_MS = 180;

const readBase64 = (file: File): Promise<string> =>
  new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const url = String(reader.result);
      resolve(url.slice(url.indexOf(',') + 1));
    };
    reader.onerror = () => reject(reader.error ?? new Error('read'));
    reader.readAsDataURL(file);
  });

/** Why a file cannot go, or null. */
const fileProblem = (file: File, model: IGptModel | null): string | null => {
  const image = GPT_IMAGE_TYPES.includes(file.type);
  if (!image && !GPT_FILE_TYPES.includes(file.type)) return t('next.chatgpt.file.type');
  if (file.size > FILE_MAX) return t('next.chatgpt.file.size');
  if (model && image && !model.images) return t('next.chatgpt.file.noImages');
  return null;
};

const Failure = ({ code }: { code: string }) => (
  <div className="hx-gpt__fail" role="status">
    <Icon name="circle-alert" size="sm" />
    <span>{t(refusalKey(code))}</span>
    {code === 'usage-limit' && (
      <a href={USAGE_URL} target="_blank" rel="noreferrer noopener">
        {t('next.chatgpt.usageLink')}
      </a>
    )}
  </div>
);

const Files = ({ machine, chat, message }: { machine: MachineId; chat: string; message: IGptMessage }) => (
  <div className="hx-gpt__files">
    {message.files?.map((f) =>
      f.mime.startsWith('image/') ? (
        <a
          key={f.id}
          className="hx-gpt__pic"
          href={fileUrl(machine, chat, f.id)}
          target="_blank"
          rel="noreferrer"
        >
          <img src={fileUrl(machine, chat, f.id)} alt={f.name} loading="lazy" />
        </a>
      ) : (
        <a key={f.id} className="hx-gpt__doc" href={fileUrl(machine, chat, f.id)} download={f.name}>
          <Icon name="file-text" size="sm" />
          <span>{f.name}</span>
        </a>
      ),
    )}
  </div>
);

const Question = ({ machine, chat, message }: { machine: MachineId; chat: string; message: IGptMessage }) => (
  <div className="hx-msg" data-kind="user">
    <div className="hx-msg-user" data-send="sent">
      {(message.files?.length ?? 0) > 0 && <Files machine={machine} chat={chat} message={message} />}
      {message.text && (
        <div className="hx-bubble">
          {message.text.split('\n').map((line, i) => (
            <p key={i}>{line}</p>
          ))}
        </div>
      )}
      {message.text && (
        <div className="hx-turnacts hx-turnacts--user">
          <CopyButton text={message.text} />
        </div>
      )}
    </div>
  </div>
);

const Answer = ({ text, message, live }: { text: string; message: IGptMessage | null; live: boolean }) => (
  <div className="hx-msg hx-gpt__answer" data-kind="turn" data-live={live || undefined}>
    {text ? (
      <Suspense fallback={<div className="hx-md">{text}</div>}>
        <Markdown md={text} />
      </Suspense>
    ) : (
      live && <span className="hx-gpt__dots" aria-label={t('next.chatgpt.thinking')} />
    )}
    {message?.status === GPT_STATUS.stopped && (
      <div className="hx-gpt__note">{t('next.chatgpt.stopped')}</div>
    )}
    {message?.status === GPT_STATUS.failed && <Failure code={message.error?.code ?? ''} />}
    {!live && text && (
      <div className="hx-turnacts">
        <CopyButton text={text} />
      </div>
    )}
  </div>
);

interface IChatScreenProps {
  machine: MachineId;
  id: string;
  onOpenSettings: () => void;
  onOpenDrawer: () => void;
}

type TLoad = { k: 'loading' } | { k: 'failed'; reason: string } | { k: 'ready'; chat: IGptChat };

// A list refusal must also retire the detail, stream and hint. Keep the
// list subscription for recovery, and leave the same person's draft alone.
const ChatScreen = (props: IChatScreenProps) => {
  const [owner] = useState(readGeneration);
  const current = useGptSession();
  const machine = owner === current ? props.machine : null;
  const chats = useGptChats(machine);
  const denied = useGptDenied(machine);
  if (!machine) return null;
  if (denied)
    return (
      <LoadFailed
        size={LOAD_FAILED_SIZE.page}
        title={t('next.chatgpt.loadFailed')}
        reason={t(refusalKey('Forbidden'))}
        onRetry={() => gptChatsChanged(machine)}
      />
    );
  return <ChatBody key={gptConv(props.id, machine)} {...props} chats={chats} />;
};

const ChatBody = ({
  machine,
  id,
  onOpenSettings,
  onOpenDrawer,
  chats,
}: IChatScreenProps & {
  chats: readonly IGptChatSummary[] | null;
}) => {
  const me = useMe();
  const summary = chats?.find((c) => c.id === id);
  const restored = useLinkRestored(machine);
  const voiceNow = useVoiceNow();
  const myName = me.k === 'ready' ? me.me.name : null;
  const [load, setLoad] = useState<TLoad>({ k: 'loading' });
  const [signedIn, setSignedIn] = useState<boolean | null>(null);
  const [models, setModels] = useState<readonly IGptModel[]>([]);
  // The person's pick of model and depth in this screen; null: the chat's own, else the plan's first.
  const [pick, setPick] = useState<{ model: string; effort: string } | null>(null);
  const talk = gptConv(id, machine);
  const [generation] = useState(readGeneration);
  const { text, picked, setText, setPicked, pending, auto, begin } = useGptDraft(machine, id);
  const [running, setRunning] = useState(false);
  const [live, setLive] = useState('');
  // The last refusal of a send; open while it stands, kept through its exit.
  const [failure, setFailure] = useState({ code: '', open: false });
  const feedRef = useRef<HTMLDivElement>(null);
  const unfollow = useRef<(() => void) | null>(null);
  const errorFlag = usePresentFlag(failure.open, NOTE_EXIT_MS);

  const mounted = useRef(false);
  const reading = useRef(0);
  const newestDetail = useRef(0);
  const sending = useRef(false);
  const read = useCallback(
    async (quiet = false) => {
      const mine = ++reading.current;
      try {
        const answer = await loadChat(machine, id);
        if (!mounted.current || reading.current !== mine || generation !== readGeneration()) return null;
        if (answer.chat.id !== id) throw new Error('Unexpected chat');
        if (answer.chat.updatedAt < newestDetail.current) return null;
        newestDetail.current = answer.chat.updatedAt;
        noteGptDetail(machine, answer.chat, answer.running);
        setLoad({ k: 'ready', chat: answer.chat });
        return answer;
      } catch (failure) {
        if (mounted.current && generation === readGeneration() && reading.current === mine) {
          if (!guardGptFailure(machine, failure) && !quiet)
            setLoad({ k: 'failed', reason: t(refusalKey(refusalCode(failure))) });
        }
        return null;
      }
    },
    [machine, id, generation],
  );

  const follow = useCallback(
    function watch() {
      if (!mounted.current || generation !== readGeneration()) return;
      unfollow.current?.();
      setRunning(true);
      setLive('');
      unfollow.current = followAnswer(machine, id, {
        onDelta: (delta) => {
          if (generation === readGeneration()) setLive((was) => was + delta);
        },
        onDone: () => {
          unfollow.current = null;
          if (generation !== readGeneration()) return;
          void read().then((answer) => {
            if (!mounted.current || unfollow.current) return;
            // A broken stream ends too. If the machine is still writing, subscribe again: the stream
            // starts with the complete text so far. Never send the question a second time.
            if (answer?.running) {
              const retry = setTimeout(watch, 2000);
              unfollow.current = () => clearTimeout(retry);
              return;
            }
            setRunning(false);
            setLive('');
            gptChatsChanged(machine);
          });
        },
      });
    },
    [machine, id, read, generation],
  );

  const sync = useCallback(
    async (quiet = false) => {
      const answer = await read(quiet);
      if (answer?.running && !unfollow.current && !sending.current) follow();
    },
    [read, follow],
  );

  // The voice lives in the app's layer (voice-live-gpt.tsx): what it sends is followed here, what it keeps is read.
  useEffect(
    () =>
      onGptVoice(talk, (event) => {
        void read();
        if (event === GPT_VOICE_EVENT.sent) follow();
      }),
    [talk, follow, read],
  );

  useEffect(() => {
    let live = true;
    mounted.current = true;
    void sync();
    loadState(machine).then(
      (state) => {
        if (live && generation === readGeneration())
          setSignedIn((state.accounts ?? []).some((a) => a.signedIn && a.planUse));
      },
      () => {
        if (live && generation === readGeneration()) setSignedIn(false);
      },
    );
    loadModels(machine).then(
      (list) => {
        if (live && generation === readGeneration()) setModels(list);
      },
      () => undefined,
    );
    return () => {
      live = false;
      mounted.current = false;
      reading.current += 1;
      unfollow.current?.();
      unfollow.current = null;
    };
  }, [machine, sync, generation]);

  // The picked model, else the chat's, else the first of the plan's; the depth goes with it.
  const kept = load.k === 'ready' ? load.chat : null;
  // The list hears renames from every device, including while our stream is running. A detail read
  // started before a rename must not put its old title back into the header or the menu.
  const title =
    summary && (!kept || summary.updatedAt >= kept.updatedAt) ? summary.title : (kept?.title ?? '');
  const updated = kept?.updatedAt;
  const listed = summary?.updatedAt;
  const writing = summary?.running;
  // A loaded list can report a deletion made on another device. Recheck the
  // detail once per disappearance, without clearing the person's local draft.
  const missing = chats !== null && !summary && kept !== null;
  useEffect(() => {
    if (missing && !pending && generation === readGeneration()) void sync();
  }, [missing, pending, generation, sync]);
  useEffect(() => {
    // The first list may arrive after the detail, before a live change is announced.
    if (generation === readGeneration() && kept && listed !== undefined && kept.updatedAt > listed)
      noteGptDetail(machine, kept, running);
  }, [generation, kept, listed, machine, running]);
  useEffect(() => {
    if (running || pending || sending.current || updated === undefined || listed === undefined) return;
    if (listed > updated || (writing && listed === updated)) void sync(true);
  }, [updated, listed, writing, running, pending, sync]);
  useEffect(() => {
    if (restored && !unfollow.current && !sending.current) void sync();
  }, [restored, sync]);
  const wanted = pick?.model ?? kept?.model ?? '';
  const chosen = models.find((m) => m.slug === wanted) ?? models[0] ?? null;
  let effort = chosen?.defaultEffort ?? '';
  if (pick && pick.model === chosen?.slug) effort = pick.effort;
  else if (!pick && kept?.effort && kept.model === chosen?.slug) effort = kept.effort;
  // The voice writes with what is picked here.
  const pickedModel = chosen?.slug ?? '';
  useEffect(() => {
    setGptPick(talk, pickedModel ? { model: pickedModel, effort } : null);
  }, [talk, pickedModel, effort]);

  const messages = load.k === 'ready' ? (load.chat.messages ?? []) : [];
  // The feed follows the answer as it grows, unless the person scrolled up.
  useEffect(() => {
    const el = feedRef.current;
    if (!el) return;
    if (el.scrollHeight - el.scrollTop - el.clientHeight < 160) el.scrollTop = el.scrollHeight;
  }, [messages.length, live]);

  const onFiles = (files: File[]) => {
    const room = Math.max(0, FILES_MAX - picked.length);
    const next = files.slice(0, room).map((file): IPicked => {
      const problem = fileProblem(file, chosen);
      return {
        id: `${file.name}-${file.size}-${Math.random().toString(36).slice(2, 8)}`,
        name: file.name,
        kind: GPT_IMAGE_TYPES.includes(file.type) ? 'image' : 'file',
        status: problem ? 'error' : 'uploading',
        error: problem,
        upload: null,
      };
    });
    setPicked((was) => [...was, ...next]);
    next.forEach((item, i) => {
      if (item.error) return;
      const file = files[i];
      readBase64(file).then(
        (data) =>
          setPicked((was) =>
            was.map((p) =>
              p.id === item.id
                ? { ...p, status: 'ready', upload: { name: file.name, mime: file.type, data } }
                : p,
            ),
          ),
        () =>
          setPicked((was) =>
            was.map((p) =>
              p.id === item.id ? { ...p, status: 'error', error: t('next.chatgpt.file.read') } : p,
            ),
          ),
      );
    });
  };

  const last = messages.at(-1);
  const machineView = useMachine(machine);
  const suggestion = useTalkPrompt(
    generation === readGeneration() &&
      kept?.id === id &&
      last?.role === 'assistant' &&
      last.status === GPT_STATUS.done &&
      !running &&
      !pending &&
      canSuggestForReply(summary, updated, chats !== null) &&
      !failure.open &&
      signedIn === true &&
      machineView &&
      machineView.machine.mine !== false
      ? {
          machine,
          conv: gptConv(id),
          turnId: last.id,
          startedAt: last.at,
          context: last.model,
          endedAt: last.at,
          reply: last.text,
          provider: 'chatgpt',
          model: last.model,
        }
      : null,
    !text && !picked.length && !voiceNow,
  );

  const submit = () => {
    const words = text.trim();
    const uploads = picked.filter((p) => p.status === 'ready' && p.upload).map((p) => p.upload as IGptUpload);
    // Before the plan's models come, the machine answers with the plan's first one.
    if (!mounted.current || running || pending || sending.current || (!words && uploads.length === 0)) return;
    if (picked.some((p) => p.status === 'uploading')) return;
    const finish = begin();
    if (!finish) return;
    setFailure((f) => ({ ...f, open: false }));
    sending.current = true;
    sendMessage(machine, id, { text: words, model: chosen?.slug ?? '', effort, files: uploads }).then(
      (answer) => {
        sending.current = false;
        if (!finish('sent')) return;
        reportChatPromptSent(machine, gptConv(id), last?.id, words, last?.at, last?.model);
        gptChatsChanged(machine);
        if (!mounted.current) return;
        reading.current += 1;
        setLoad((l) =>
          l.k === 'ready' && !l.chat.messages?.some((m) => m.id === answer.message.id)
            ? { k: 'ready', chat: { ...l.chat, messages: [...(l.chat.messages ?? []), answer.message] } }
            : l,
        );
        follow();
      },
      (refused: unknown) => {
        sending.current = false;
        if (!finish(mounted.current ? 'refused' : 'away') || !mounted.current) return;
        if (guardGptFailure(machine, refused)) return;
        setFailure({ code: refusalCode(refused) || 'other', open: true });
      },
    );
  };

  useEffect(() => {
    if (auto && load.k === 'ready') submit();
    // submit reads the field of this render; it runs once, when the chat has read.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [auto, load.k]);

  let mode: ComposerMode = 'idle';
  if (running) mode = 'working';
  else if (messages.length === 0) mode = 'new';

  // A talk on the voice has its bar at the top: the switch gives it the place.
  const voiceOn = voiceNow !== null;
  return (
    <div className="hx-gpt">
      <div className="hx-gpt__bar">
        <button
          type="button"
          className="hx-head-btn hx-gpt__back"
          aria-label={t('next.chatgpt.chats')}
          onClick={onOpenDrawer}
        >
          <Icon name="chevron-left" />
        </button>
        <span className="hx-gpt__mark" aria-hidden="true">
          <i className="hx-agent" data-agent="codex" />
        </span>
        <span className="hx-gpt__title">{title || t('next.chatgpt.newChat')}</span>
        {load.k === 'ready' && (
          <GptChatMenu
            title={title}
            onRename={(next) => renameGptChat(machine, id, next)}
            onDelete={() =>
              deleteChat(machine, id).then(() => {
                if (generation !== readGeneration()) return;
                forgetGptDraft(machine, id);
                gptChatsChanged(machine);
                if (mounted.current) goTo(HOME);
              })
            }
          />
        )}
      </div>
      <div className="hx-chat">
        <div className="hx-feed" ref={feedRef}>
          <div className="hx-feed__inner">
            {load.k === 'failed' && (
              <LoadFailed
                size={LOAD_FAILED_SIZE.page}
                title={t('next.chatgpt.loadFailed')}
                reason={load.reason}
                onRetry={() => void sync()}
              />
            )}
            {load.k === 'ready' && (
              <div className="hx-thread">
                {messages.length === 0 && !running && (
                  // The same empty screen as a new chat with any agent (the start page's greeting, «Главная»).
                  <div className="hx-hello hx-gpt__hello">
                    <div className="hx-hello__title">
                      {myName ? t('next.greeting.title', { name: myName }) : t('next.greeting.titleNoName')}
                    </div>
                    <div className="hx-hello__sub">{t('next.chatgpt.emptyNote')}</div>
                  </div>
                )}
                {messages.map((m) =>
                  m.role === 'user' ? (
                    <Question key={m.id} machine={machine} chat={id} message={m} />
                  ) : (
                    <Answer key={m.id} text={m.text} message={m} live={false} />
                  ),
                )}
                {running && <Answer text={live} message={null} live />}
              </div>
            )}
          </div>
        </div>
        <div className="hx-dock" data-screen data-kind="talk">
          {/* Back to a task: a new agent chat on the start page, with the words not sent yet. */}
          {/* As ChatGPT's «Chat | Work»: over an empty talk only; a talk under way has its title and its voice bar there. */}
          {messages.length === 0 && !running && !voiceOn && (
            <KindSwitch
              top
              value={CHAT_KIND.talk}
              onChange={(kind) => {
                if (kind !== CHAT_KIND.task) return;
                setChatKind(CHAT_KIND.task);
                // Never overwrite another task or mix this talk with its files.
                // The original words also stay in the talk's own draft.
                if (
                  text.trim() &&
                  !draftsStore.has(NEW_CHAT) &&
                  !mentionsStore.has(NEW_CHAT) &&
                  !automationIntents.has(NEW_CHAT)
                )
                  setDraftText(NEW_CHAT, text);
                goTo(HOME);
              }}
            />
          )}
          {signedIn === false && (
            <div className="hx-gpt__signin">
              <span>{t('next.chatgpt.signInFirst')}</span>
              <button type="button" className="hx-set__btn" onClick={onOpenSettings}>
                {t('next.chatgpt.toSettings')}
              </button>
            </div>
          )}
          {errorFlag.mounted && (
            <div className="hx-gpt__error" data-state={errorFlag.state}>
              <Failure code={failure.code} />
            </div>
          )}
          <Composer
            value={text}
            onChange={setText}
            onSubmit={submit}
            mode={mode}
            suggestion={suggestion}
            placeholder={t('next.chatgpt.placeholder')}
            onStop={() => stopAnswer(machine, id)}
            picker={null}
            tools={
              <>
                <ModelChip
                  models={models}
                  model={chosen}
                  effort={effort}
                  onModel={(m) => setPick({ model: m.slug, effort: m.defaultEffort ?? '' })}
                  onEffort={(e) => {
                    if (chosen) setPick({ model: chosen.slug, effort: e });
                  }}
                />
                <VoiceSlot machine={machine} conv={talk} />
              </>
            }
            attachments={[...picked]}
            onFiles={(files) => void distinctFiles(files).then(onFiles)}
            onRemoveAttachment={(rid) => setPicked((was) => was.filter((p) => p.id !== rid))}
            onRetryAttachment={(rid) => setPicked((was) => was.filter((p) => p.id !== rid))}
            recording={null}
            onCancelRecording={() => undefined}
            onFinishRecording={() => undefined}
            maxText={MAX_TEXT}
            quiet={load.k !== 'ready' || signedIn === false}
          />
          {messages.length === 0 && <div className="hx-gpt__plan">{t('next.chatgpt.planNote')}</div>}
        </div>
      </div>
    </div>
  );
};

export default ChatScreen;
