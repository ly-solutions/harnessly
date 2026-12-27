// The pieces both team screens draw: the loading skeleton, the failure row, the four tiles, the people table.
import { type ReactNode } from 'react';

import { orgErrorText } from '../../../org/api/errors';
import { Btn, Icon, initial } from '../../ui';

/** The shimmering boxes of the screen while the hub answers. */
export const TeamsSkeleton = ({ rows = 6 }: { rows?: number }) => (
  <div className="tm-sk" aria-busy="true" aria-label="Загружаем">
    <div className="tm-sk__tiles">
      {[0, 1, 2, 3].map((i) => (
        <span key={i} className="hx-sk" style={{ height: 118 }} />
      ))}
    </div>
    <span className="hx-sk" style={{ height: 40, width: '60%' }} />
    <div className="tm-sk__rows">
      {Array.from({ length: rows }, (_, i) => (
        <span key={i} className="hx-sk" style={{ height: 52 }} />
      ))}
    </div>
  </div>
);

/** One row: what went wrong and the way to try again. */
export const LoadFailed = ({ error, onRetry }: { error: unknown; onRetry: () => void }) => (
  <div className="tm-fail" role="alert">
    <Icon i="circle-alert" />
    <span>{orgErrorText(error)}</span>
    <Btn size="sm" onClick={onRetry}>
      Повторить
    </Btn>
  </div>
);

/** An action the hub refused: the change is already taken back, this says why. */
export const Problem = ({ text, onClose }: { text: string; onClose: () => void }) => (
  <div className="tm-fail" role="alert">
    <Icon i="circle-alert" />
    <span>{text}</span>
    <Btn variant="ghost" size="sm" shape="icon" onClick={onClose} aria-label="Закрыть">
      <Icon i="x" />
    </Btn>
  </div>
);

export const Empty = ({ children }: { children: ReactNode }) => <div className="mo-empty">{children}</div>;

export { initial };
