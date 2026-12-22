// The standing model of a chat's subagents («всех субагентов в этом чате на X»): the agent sets it by the person's word
// (subagent_model), and a line above the message box shows it for as long as it holds, with a button that resets it.
import { useCallback, useEffect, useState } from 'react';
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { runsOn, type IRunsOn } from '@/next/features/chat/delegation';
import { t } from '@/next/i18n';
import type { ConvId, MachineAgent, MachineId } from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import '@/next/styles/delegation.css';

interface IAnswer {
  standing: IRunsOn | null;
  /** Set in this chat; otherwise it comes from the chat that delegated this one, and is reset there. */
  here?: boolean;
}

const pathOf = (conv: ConvId): `/${string}` =>
  platformPath(`/chat/subagent-model?chat=${encodeURIComponent(conv)}`);

interface ISubagentModelProps {
  machine: MachineId;
  conv: ConvId;
  agents: readonly MachineAgent[];
  /** Changes when the agent may have set or reset it: the state of its turn. */
  beat: string;
}

const SubagentModel = ({ machine, conv, agents, beat }: ISubagentModelProps) => {
  const [answer, setAnswer] = useState<IAnswer | null>(null);
  const [failure, setFailure] = useState('');
  useEffect(() => {
    const ctl = new AbortController();
    runtimeJson<IAnswer>(machine, pathOf(conv), { signal: ctl.signal }).then(
      (got) => {
        if (ctl.signal.aborted) return;
        setAnswer(got);
        setFailure('');
      },
      // A machine from before the route has no standing model to show.
      () => undefined,
    );
    return () => ctl.abort();
  }, [machine, conv, beat]);
  const reset = useCallback(
    () =>
      runtimeJson<IAnswer>(machine, pathOf(conv), { method: 'DELETE' }).then(setAnswer, (e: unknown) =>
        setFailure(e instanceof Error ? e.message : t('next.failure.http')),
      ),
    [machine, conv],
  );
  if (!answer?.standing) return null;
  return (
    <div className="hx-subagent-model" role="status">
      <Icon name="workflow" size="sm" />
      <span className="hx-subagent-model__text">
        {t('next.delegation.standing', { model: runsOn(agents, answer.standing) })}
      </span>
      {answer.here ? (
        <button type="button" className="hx-subagent-model__reset" onClick={() => void reset()}>
          {t('next.delegation.standingReset')}
        </button>
      ) : (
        <span className="hx-subagent-model__from">{t('next.delegation.standingAbove')}</span>
      )}
      {failure && <span className="hx-subagent-model__failure">{failure}</span>}
    </div>
  );
};

export default SubagentModel;
