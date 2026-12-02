// «Свой триггер по API» on /events → Триггеры (docs/hub/event-bus.md): the person names their own system,
// the type of its event and, if they want, a JSON schema of its facts; the hub keeps the kind (PUT /events/types),
// gives a token that only emits events (shown once) and the ready curl. The kind becomes a trigger of the catalog with
// its first event, like every other kind; a declared schema checks the facts of every event.
import { useCallback, useEffect, useState } from 'react';

import { Button, TextArea, TextField } from '@kit';

import { ApiError } from '../lib/api';
import { withBase } from '../lib/base';
import { useApi } from '../lib/env';
import { errorText } from '../lib/errors';
import {
  apiSource,
  type BusEventType,
  curlExample,
  type EmitLimits,
  type EmitToken,
  EVENTS_API,
  type FieldProblem,
  readSchema,
  sampleFacts,
  validType,
} from '../lib/events';
import { t } from '../lib/i18n';
import { CopyBox, Msg, Note } from '../ui/parts';

const problemsOf = (e: unknown): FieldProblem[] =>
  e instanceof ApiError && Array.isArray(e.details.fields) ? (e.details.fields as FieldProblem[]) : [];

export const ApiTrigger = () => {
  const api = useApi();
  const [name, setName] = useState('');
  const [type, setType] = useState('');
  const [schemaText, setSchemaText] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [problems, setProblems] = useState<FieldProblem[]>([]);
  const [made, setMade] = useState<{
    source: string;
    type: string;
    schema: Record<string, unknown> | null;
  } | null>(null);
  const [token, setToken] = useState<EmitToken | null>(null);
  const [types, setTypes] = useState<BusEventType[]>([]);
  const [rate, setRate] = useState('');
  const [limits, setLimits] = useState<EmitLimits | null>(null);

  const load = useCallback(() => {
    api.events
      .types()
      .then((r) => setTypes(r.types))
      .catch(() => setTypes([]));
  }, [api]);
  useEffect(load, [load]);
  useEffect(() => {
    api.events
      .limits()
      .then(setLimits)
      .catch(() => setLimits(null));
  }, [api]);

  const source = apiSource(name);
  const schema = readSchema(schemaText);
  const nameOk = source.length > 'api:'.length;
  const typeOk = validType(type.trim());
  const rateNum = rate.trim() === '' ? 0 : Number(rate);
  const rateOk = Number.isInteger(rateNum) && rateNum >= 0;
  const ready = nameOk && typeOk && !schema.error && rateOk && !busy;

  const create = async () => {
    setBusy(true);
    setError('');
    setProblems([]);
    setToken(null);
    try {
      const kind = { source, type: type.trim(), schema: schema.schema };
      await api.events.putType(kind);
      setToken(await api.events.issueToken(name.trim(), rateNum || undefined));
      setMade(kind);
      load();
    } catch (e) {
      setError(errorText(e));
      setProblems(problemsOf(e));
    } finally {
      setBusy(false);
    }
  };

  const drop = async (k: BusEventType) => {
    try {
      await api.events.dropType(k.source, k.type);
      load();
    } catch (e) {
      setError(errorText(e));
    }
  };

  const url = `${window.location.origin}${withBase(EVENTS_API)}`;
  return (
    <section className="hub-ev__api" aria-label={t('events.api.title')}>
      <h3>{t('events.api.title')}</h3>
      <Note>{t('events.api.lead')}</Note>
      <TextField
        label={t('events.api.name')}
        hint={nameOk ? t('events.api.source', { source }) : t('events.api.nameHint')}
        value={name}
        maxLength={60}
        onChange={(e) => setName(e.target.value)}
      />
      <TextField
        label={t('events.api.type')}
        hint={t('events.api.typeHint')}
        error={type && !typeOk ? t('events.api.typeBad') : undefined}
        placeholder="deploy.finished"
        value={type}
        maxLength={64}
        onChange={(e) => setType(e.target.value)}
      />
      <TextArea
        label={t('events.api.schema')}
        hint={t('events.api.schemaHint')}
        error={schema.error ? t(`events.api.schemaBad.${schema.error}`) : undefined}
        placeholder={'{"required": ["env"], "properties": {"env": {"enum": ["prod", "stage"]}}}'}
        rows={4}
        value={schemaText}
        onChange={(e) => setSchemaText(e.target.value)}
      />
      <TextField
        label={t('events.api.rate')}
        hint={
          limits
            ? t(limits.max ? 'events.api.rateHintAdmin' : 'events.api.rateHint', {
                rate: limits.default.rate,
                burst: limits.default.burst,
                batch: limits.batch,
                max: limits.max?.rate ?? 0,
              })
            : undefined
        }
        error={rateOk ? undefined : t('events.api.rateBad')}
        inputMode="numeric"
        value={rate}
        onChange={(e) => setRate(e.target.value)}
      />
      <div className="hub-row">
        <Button appearance="primary" disabled={!ready} onClick={() => void create()}>
          {t('events.api.create')}
        </Button>
      </div>
      {error && (
        <Msg tone="danger">
          {error}
          {problems.length > 0 && (
            <ul>
              {problems.map((p) => (
                <li key={p.field}>
                  <code>{p.field}</code>: {p.problem}
                </li>
              ))}
            </ul>
          )}
        </Msg>
      )}
      {made && token && (
        <div className="hub-ev__api-made">
          <Msg tone="success">{t('events.api.made', { source: made.source, type: made.type })}</Msg>
          <Note>{t('events.api.tokenOnce')}</Note>
          <CopyBox text={token.token} label={t('events.api.copyToken')} />
          {token.limit && (
            <Note>{t('events.api.gotLimit', { rate: token.limit.rate, burst: token.limit.burst })}</Note>
          )}
          <Note>{t('events.api.curl')}</Note>
          <CopyBox
            wrap
            text={curlExample(url, made.source, made.type, token.token, sampleFacts(made.schema))}
          />
          <Note>{t('events.api.after')}</Note>
        </div>
      )}
      {types.length > 0 && (
        <table className="hub-ev__subs">
          <thead>
            <tr>
              <th>{t('events.f.source')}</th>
              <th>{t('events.f.type')}</th>
              <th>{t('events.api.schemaCol')}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {types.map((k) => (
              <tr key={`${k.source}|${k.type}`}>
                <td>
                  <b>{k.source}</b>
                </td>
                <td className="hub-ev__type">{k.type}</td>
                <td>{k.schema ? t('events.api.withSchema') : t('events.api.noSchema')}</td>
                <td>
                  <Button size="xs" appearance="ghost" onClick={() => void drop(k)}>
                    {t('events.api.drop')}
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
};
