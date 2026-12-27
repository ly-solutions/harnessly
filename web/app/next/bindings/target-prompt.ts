// An empty new chat may offer a task of its owner. The folder is only a local
// scope key. It never goes to the URL, the event or the resulting prompt.
import { useEffect, useMemo, useState } from 'react';
import { createKeyedStore, useKey } from '@/next/core/store';
import type { IComposerSuggestion } from '@/next/features/composer/suggestion';
import { usePromptMode } from '@/next/stores/settings-bundle';
import { t } from '@/next/i18n';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import {
  fetchTargetSuggestions,
  markSuggestionDismissed,
  markSuggestionTaken,
  reportPromptSubmitted,
  observePrompt,
  promptKey,
  type ITargetSuggestionItem,
} from '@/next/bindings/prompt-telemetry';

export const newChatScope = (machine: string | null, project: string | null, cwd: string | null) =>
  JSON.stringify(['new_chat', readGeneration(), machine, project, project ? null : cwd]);

const dismissedStore = createKeyedStore<string, true>();

// Two fields can ask for the same case while a tab is changing. The
// remaining field still owns the request if the first one goes away.
const reads = new Map<
  string,
  {
    ctrl: AbortController;
    result: Promise<ITargetSuggestionItem[]>;
    refs: number;
  }
>();

function readTargets(scope: string, projectId: string | null, conversationId?: string) {
  let read = reads.get(scope);
  if (!read) {
    const ctrl = new AbortController();
    const result = fetchTargetSuggestions({ projectId, conversationId, limit: 5, signal: ctrl.signal });
    read = { ctrl, result, refs: 0 };
    reads.set(scope, read);
  }
  const active = read;
  active.refs++;
  return {
    result: active.result,
    release() {
      if (--active.refs === 0 && reads.get(scope) === active) {
        reads.delete(scope);
        active.ctrl.abort();
      }
    },
  };
}

// A returning chat accepts only an explicit match for its own conversation.
// A slow hub must not hold up the runtime's other sources indefinitely.
export const useTargetCandidate = (
  allowed: boolean,
  scope: string,
  projectId: string | null,
  conversationId?: string,
) => {
  const [result, setResult] = useState<{ scope: string; item: ITargetSuggestionItem | null } | null>(null);

  useEffect(() => {
    if (!allowed || result?.scope === scope) return;
    const version = readGeneration();
    const ctrl = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let started = false;
    const read = () => {
      if (
        started ||
        document.visibilityState === 'hidden' ||
        ctrl.signal.aborted ||
        version !== readGeneration()
      )
        return;
      started = true;
      const request = readTargets(scope, projectId, conversationId);
      ctrl.signal.addEventListener('abort', request.release, { once: true });
      timer = setTimeout(() => {
        ctrl.abort();
        if (version === readGeneration()) setResult({ scope, item: null });
      }, 2500);
      document.removeEventListener('visibilitychange', read);
      void request.result.then((items) => {
        clearTimeout(timer);
        if (ctrl.signal.aborted || version !== readGeneration()) return;
        const item = items.find((v) => !dismissedStore.has(v.sourceRef)) ?? null;
        setResult({ scope, item });
      });
    };
    document.addEventListener('visibilitychange', read);
    queueMicrotask(read);
    return () => {
      clearTimeout(timer);
      ctrl.abort();
      document.removeEventListener('visibilitychange', read);
    };
  }, [allowed, projectId, scope, conversationId, result?.scope]);

  const item = result?.scope === scope ? result.item : null;
  const dismissed = useKey(dismissedStore, item?.sourceRef ?? null);
  return { item: allowed && !dismissed ? item : null, pending: allowed && result?.scope !== scope };
};

export const dismissTarget = (ref: string) => dismissedStore.set(ref, true);

export const useTargetPrompt = (params: {
  enabled: boolean;
  projectId: string | null;
  cwd: string | null;
  machineId: string | null;
}): IComposerSuggestion | null => {
  const { enabled, projectId, cwd, machineId } = params;
  const mode = usePromptMode(machineId, enabled);
  const scope = newChatScope(machineId, projectId, cwd);
  const version = readGeneration();
  const allowed = enabled && !!machineId && mode === 'everywhere';
  const { item } = useTargetCandidate(allowed, scope, projectId);
  return useMemo(() => {
    if (!item || !machineId) return null;
    return {
      // A shared field keeps its callbacks on navigation. Change the key
      // even when both machines offer the same Metis case.
      key: promptKey([scope, item.id, item.updatedAt]),
      text: item.text,
      source: t('next.composer.hintSource.metis'),
      onShow: () => {
        if (version !== readGeneration()) return () => {};
        return observePrompt(
          scope,
          {
            id: item.id,
            surface: 'new_chat',
            machineId,
            projectId: projectId ?? undefined,
            source: item.source,
            sourceRef: item.sourceRef,
            confidence: item.confidence,
            safetyClass: item.safetyClass,
            generatedAt: item.updatedAt,
          },
          item.text,
        );
      },
      onDone: () => {
        if (version === readGeneration()) dismissTarget(item.sourceRef);
      },
      onTake: () => markSuggestionTaken(scope),
      onDismiss: () => markSuggestionDismissed(scope),
    };
  }, [item, scope, machineId, projectId, version]);
};

export const reportNewChatPromptSent = (scope: string, actualText: string, conversationId: string): void => {
  const ref = reportPromptSubmitted(scope, actualText, conversationId);
  if (ref) dismissTarget(ref);
};

export const forgetTargetPrompts = (): void => {
  for (const read of reads.values()) read.ctrl.abort();
  reads.clear();
  for (const key of [...dismissedStore.keys()]) dismissedStore.delete(key);
};

onReadsForgotten(forgetTargetPrompts);
