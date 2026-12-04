// Builders of widget trees for code that makes widgets: an app view, a routine, a test or the gallery.
// Each builder returns a node of primitives.gen.ts; the hub checks the tree again (widgetcatalog.CheckTree).
//
//   const w = card({ title: 'Выкат', icon: 'rocket' },
//     stages({ items: [{ label: 'Сборка', progress: 100 }, { label: 'Тесты', progress: 40 }] }),
//     keys({ items: [{ label: 'Открыть', action: 'open', url }] }));
import type {
  IWAgendaProps,
  IWBarsProps,
  IWCardProps,
  IWChartProps,
  IWDraftProps,
  IWFilesProps,
  IWKeysProps,
  IWKvProps,
  IWListProps,
  IWMediaProps,
  IWMeetingProps,
  IWNoticeProps,
  IWOptionsProps,
  IWPreviewProps,
  IWRouteProps,
  IWRowProps,
  IWSilenceProps,
  IWStackProps,
  IWStagesProps,
  IWStatsProps,
  IWStepsProps,
  IWTextProps,
  TWidgetNode,
} from './primitives.gen';

export const card = (props: IWCardProps, ...children: TWidgetNode[]): TWidgetNode => ({
  type: 'card',
  props,
  children,
});
export const stack = (props: IWStackProps, ...children: TWidgetNode[]): TWidgetNode => ({
  type: 'stack',
  props,
  children,
});
export const row = (props: IWRowProps, ...children: TWidgetNode[]): TWidgetNode => ({
  type: 'row',
  props,
  children,
});
export const text = (value: string, props: Omit<IWTextProps, 'text'> = {}): TWidgetNode => ({
  type: 'text',
  props: { ...props, text: value },
});
export const kv = (props: IWKvProps): TWidgetNode => ({ type: 'kv', props });
export const list = (props: IWListProps): TWidgetNode => ({ type: 'list', props });
export const stages = (props: IWStagesProps): TWidgetNode => ({ type: 'stages', props });
export const preview = (props: IWPreviewProps): TWidgetNode => ({ type: 'preview', props });
export const stats = (props: IWStatsProps): TWidgetNode => ({ type: 'stats', props });
export const bars = (props: IWBarsProps): TWidgetNode => ({ type: 'bars', props });
export const options = (props: IWOptionsProps): TWidgetNode => ({ type: 'options', props });
export const draft = (props: IWDraftProps): TWidgetNode => ({ type: 'draft', props });
export const files = (props: IWFilesProps): TWidgetNode => ({ type: 'files', props });
export const media = (props: IWMediaProps): TWidgetNode => ({ type: 'media', props });
export const meeting = (props: IWMeetingProps): TWidgetNode => ({ type: 'meeting', props });
export const agenda = (props: IWAgendaProps): TWidgetNode => ({ type: 'agenda', props });
export const steps = (props: IWStepsProps): TWidgetNode => ({ type: 'steps', props });
export const notice = (props: IWNoticeProps): TWidgetNode => ({ type: 'notice', props });
export const silence = (props: IWSilenceProps): TWidgetNode => ({ type: 'silence', props });
export const keys = (props: IWKeysProps): TWidgetNode => ({ type: 'keys', props });
export const chart = (props: IWChartProps): TWidgetNode => ({ type: 'chart', props });
export const route = (props: IWRouteProps): TWidgetNode => ({ type: 'route', props });
export const divider = (): TWidgetNode => ({ type: 'divider' });
