// «Папки проектов» in the general settings: how many chats a folder shows, whether a closed folder still shows
// its live chats, whether the app suggests a folder for a chat. The person's own choices, kept as the settings' prefs.
// Above it, «Список чатов»: the list in project folders, or as one inbox across the projects, and the inbox's choices.
import { Group, MenuRow, SwitchRow } from '@/next/features/settings/rows';
import {
  FOLDER_ROWS_CHOICES,
  setFolderPrefs,
  SIDEBAR_LAYOUT,
  useFolderPrefs,
} from '@/next/features/sidebar/folder-prefs';
import { t } from '@/next/i18n';

const FoldersGroup = () => {
  const prefs = useFolderPrefs();
  // A value the person once had is never lost from the list: it stays among the choices.
  const rows = FOLDER_ROWS_CHOICES.includes(prefs.rows as (typeof FOLDER_ROWS_CHOICES)[number])
    ? [...FOLDER_ROWS_CHOICES]
    : [...FOLDER_ROWS_CHOICES, prefs.rows].sort((a, b) => a - b);
  const inbox = prefs.layout === SIDEBAR_LAYOUT.inbox;
  return (
    <>
      <Group title={t('next.settings.general.sidebar')}>
        <MenuRow
          label={t('next.settings.general.sidebar.layout')}
          hint={t('next.settings.general.sidebar.layout.hint')}
          value={prefs.layout}
          choices={[
            {
              value: SIDEBAR_LAYOUT.folders,
              label: t('next.settings.general.sidebar.layout.folders'),
              sub: t('next.settings.general.sidebar.layout.foldersSub'),
            },
            {
              value: SIDEBAR_LAYOUT.inbox,
              label: t('next.settings.general.sidebar.layout.inbox'),
              sub: t('next.settings.general.sidebar.layout.inboxSub'),
            },
          ]}
          onPick={(value) => {
            if (value === SIDEBAR_LAYOUT.folders || value === SIDEBAR_LAYOUT.inbox)
              setFolderPrefs({ layout: value });
          }}
        />
        {inbox && (
          <SwitchRow
            label={t('next.settings.general.sidebar.working')}
            hint={t('next.settings.general.sidebar.working.hint')}
            on={prefs.working}
            onChange={(working) => setFolderPrefs({ working })}
          />
        )}
        {inbox && (
          <SwitchRow
            label={t('next.settings.general.sidebar.tag')}
            hint={t('next.settings.general.sidebar.tag.hint')}
            on={prefs.tag}
            onChange={(tag) => setFolderPrefs({ tag })}
          />
        )}
      </Group>
      <Group title={t('next.settings.general.folders')}>
        <MenuRow
          label={t('next.settings.general.folders.rows')}
          hint={t('next.settings.general.folders.rows.hint')}
          value={prefs.rows}
          choices={rows.map((n) => ({ value: n, label: String(n), sub: null }))}
          onPick={(value) => {
            if (typeof value === 'number') setFolderPrefs({ rows: value });
          }}
        />
        <SwitchRow
          label={t('next.settings.general.folders.peek')}
          hint={t('next.settings.general.folders.peek.hint')}
          on={prefs.peek}
          onChange={(peek) => setFolderPrefs({ peek })}
        />
        <SwitchRow
          label={t('next.settings.general.folders.suggest')}
          hint={t('next.settings.general.folders.suggest.hint')}
          on={prefs.suggest}
          onChange={(suggest) => setFolderPrefs({ suggest })}
        />
      </Group>
    </>
  );
};

export default FoldersGroup;
