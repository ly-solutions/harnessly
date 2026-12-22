import { locale, t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import Popover from '@/next/ui/popover';
import { toast } from '@/next/ui/toast';
import { markChat, wakeTimes } from './inbox-state';
import type { ISidebarChat } from './types';

export function changeMark(id: string, value: number, notice?: string) {
  if (!markChat(id, value)) {
    toast(t('next.sidebar.inbox.failed'), { tone: 'error' });
    return;
  }
  if (notice)
    toast(notice, { action: { label: t('next.sidebar.inbox.undo'), onClick: () => changeMark(id, 0) } });
}

export function archiveAction(chat: ISidebarChat, inbox: boolean, restore: boolean) {
  return {
    key: 'inbox',
    icon: restore ? 'undo-2' : inbox ? 'check' : 'archive',
    label: restore
      ? t('next.sidebar.inbox.restore')
      : inbox
        ? t('next.sidebar.inbox.settle')
        : t('next.sidebar.inbox.save'),
    onClick: () =>
      changeMark(
        chat.id,
        restore ? 0 : -Math.max(1, chat.lastActivityAt, chat.lastPromptAt),
        restore ? undefined : inbox ? t('next.sidebar.inbox.resolved') : t('next.sidebar.inbox.saved'),
      ),
  };
}

export const wakeLabel = (at: number) =>
  new Intl.DateTimeFormat(locale(), { weekday: 'short', hour: '2-digit', minute: '2-digit' }).format(at);

export function Snooze({ id, open, setOpen }: { id: string; open: number; setOpen: (open: number) => void }) {
  const label = t('next.sidebar.inbox.snooze');
  const trigger = (
    <button type="button" data-snooze="" title={label} aria-label={label} onClick={() => setOpen(Date.now())}>
      <Icon name="clock" size="sm" />
    </button>
  );
  if (!open) return trigger;
  const labels = [
    t('next.sidebar.inbox.hour'),
    t('next.sidebar.inbox.evening'),
    t('next.sidebar.inbox.tomorrow'),
    t('next.sidebar.inbox.monday'),
  ];
  return (
    <Popover
      label={label}
      trigger={trigger}
      open={!!open}
      onOpenChange={(v) => setOpen(v ? Date.now() : 0)}
      className="hx-cmenu hx-inbox-menu hx-sheet-phone"
      align="end"
      side="bottom"
    >
      {wakeTimes(open).map((time, i) => (
        <button
          type="button"
          className="hx-cmenu__item"
          key={labels[i]}
          onClick={() => {
            setOpen(0);
            changeMark(id, time, t('next.sidebar.inbox.paused'));
          }}
        >
          {labels[i]}
          <span className="hx-spacer" />
          {wakeLabel(time)}
        </button>
      ))}
    </Popover>
  );
}
