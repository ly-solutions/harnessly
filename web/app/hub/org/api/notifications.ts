// Administrative events only. Never merge the person's inbox or chat notices into this feed.
export interface AdminNotification {
  id: string;
  type:
    | 'machine_trust'
    | 'machine_untrusted'
    | 'machine_connection'
    | 'machine_health'
    | 'access_change'
    | 'machine_offline'
    | 'machine_preflight'
    | 'machine_operation'
    | 'env_proposal'
    | 'signal';
  at: string;
  read: boolean;
  orgId?: string;
  tenantId?: string;
  teamId?: string;
  userId?: string;
  spaceName?: string;
  machineId?: string;
  machineName?: string;
  requester?: string;
  reminder?: boolean;
  title?: string;
  detail?: string;
  severity?: string;
  rule?: string;
  canTrust?: boolean;
  /** A link to the administrative card, never permission to enter the workspace. */
  canOpenMachine?: boolean;
}

export interface AdminNotifications {
  enabled: boolean;
  items: AdminNotification[];
  unread: number;
}

export interface NotificationsApi {
  adminNotifications(): Promise<AdminNotifications>;
  setNotificationsRead(ids: string[], read: boolean): Promise<AdminNotifications>;
}
