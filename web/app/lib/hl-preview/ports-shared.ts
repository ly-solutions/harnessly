/** The part of the port list the browser needs too: no node imports here. */
export type TPortGroup = 'chat' | 'agent' | 'other';
export type TPortKind = 'site' | 'api' | 'unknown';

export interface IPreviewPort {
  port: number;
  pid: number | null;
  command: string | null;
  cwd: string | null;
  group: TPortGroup;
  owner: { repo: string; task: string } | null;
  kind: TPortKind;
  responding: boolean;
}
