// Shapes the runtime's API answers with (only the fields this page reads).

export interface Workspace {
  id: string;
  name: string;
  directories: string[];
  groupId?: string | null;
}

export interface WorkspaceList {
  workspaces: Workspace[];
  groups?: { id: string; name: string; collapsed?: boolean }[];
  activeWorkspaceId?: string;
  sidebarCollapsed?: boolean;
  sidebarWidth?: number;
}
