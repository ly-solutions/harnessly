// A participant's machines: their own and, when there are any, the shared ones. «Открыть» leads to the machine's
// runtime; the address comes from the hub when the button is pressed.
import type { MachinesList, OrgMachine } from '../../../org/api/machines';
import { plural } from '../../../org/format/machines';
import { Btn, Icon } from '../../ui';
import { AcceptMachine } from './accept';
import { hwLine, needsApproval } from './calc';
import { useOpenMachine } from './open';
import { useWorkspaceRequests, WorkspaceRequest } from './workspace-request';
import { ErrorRow } from './parts';

/** «Ubuntu 24.04 · 16 ядер · 64 ГБ · 3 чата идут» (the board's wording). */
export const memberMeta = (m: OrgMachine): string => {
  const chats = m.chats ?? 0;
  const busy =
    chats > 0
      ? `${chats} ${plural(chats, 'чат', 'чата', 'чатов')} ${chats === 1 ? 'идёт' : 'идут'}`
      : 'свободна';
  const tail = m.kind === 'shared' ? [m.purpose ?? '', busy] : [busy];
  return [m.os ?? '', hwLine(m), ...tail].filter(Boolean).join(' · ');
};

export const MemberSkeleton = () => (
  <div className="mx-skel-list" role="status" aria-label="Загрузка">
    {[0, 1, 2].map((i) => (
      <span key={i} className="mx-skel" />
    ))}
  </div>
);

export const MemberView = ({
  list,
  onAdd,
  onAccept,
}: {
  list: MachinesList;
  onAdd?: () => void;
  /** Accepts a machine that waits for the viewer; true once the hub did. */
  onAccept: (id: string) => Promise<boolean>;
}) => {
  const { busyId, error, open } = useOpenMachine();
  const all = list.groups.flatMap((g) => g.machines);
  const mine = all.filter((m) => m.mine === true);
  const requests = useWorkspaceRequests(mine.length > 0);
  const shared = all.filter((m) => !m.mine);

  const group = (title: string, rows: readonly OrgMachine[]) =>
    rows.length === 0 ? null : (
      <div className="hx-set__group" key={title}>
        <div className="hx-set__group-title">{title}</div>
        <div className="hx-set__card">
          {rows.map((m) => {
            const pending = m.mine && requests.pending.find((p) => p.id === m.id);
            const on = m.state === 'online' || m.state === 'idle';
            return (
              <div className="hb-mrow" key={m.id}>
                <span className="hb-mrow__ic">
                  <Icon i="server" />
                </span>
                <span className="hb-mrow__t">
                  <b>{m.name}</b>
                  <small>
                    {needsApproval(m)
                      ? 'Машина не подтверждена. Обратитесь к администратору пространства.'
                      : m.runtime === 'blocked'
                        ? 'Открытие запрещено настройками хаба'
                        : memberMeta(m)}
                  </small>
                </span>
                <span className="hb-live" data-live={on ? '1' : '0'}>
                  {on ? 'на связи' : 'не на связи'}
                </span>
                {pending ? (
                  <WorkspaceRequest machine={pending} requests={requests} />
                ) : (
                  m.opensRuntime !== false &&
                  !needsApproval(m) &&
                  m.runtime !== 'blocked' && (
                    <Btn
                      variant={on ? 'primary' : 'outline'}
                      size="sm"
                      busy={busyId === m.id}
                      onClick={() => void open(m.id)}
                    >
                      Открыть
                    </Btn>
                  )
                )}
              </div>
            );
          })}
        </div>
      </div>
    );

  return (
    <>
      {requests.error && <ErrorRow text={requests.error} onRetry={requests.refresh} />}
      {error && <ErrorRow text={error.text} onRetry={() => void open(error.id)} />}
      {mine.map((m) => (
        <AcceptMachine key={m.id} m={m} onAccept={() => onAccept(m.id)} />
      ))}
      {group('Мои', mine)}
      {group(`Общие в тенанте ${shared[0]?.tenantName ?? ''}`.trim(), shared)}
      {all.length === 0 && (
        <div className="mo-empty">
          У вас пока нет машины.
          {onAdd ? (
            <div style={{ marginTop: 10 }}>
              <Btn variant="primary" icon="plus" onClick={onAdd}>
                Подключить машину
              </Btn>
            </div>
          ) : (
            <div className="mut sm" style={{ marginTop: 6 }}>
              Машины в организации подключает администратор.
            </div>
          )}
        </div>
      )}
    </>
  );
};
