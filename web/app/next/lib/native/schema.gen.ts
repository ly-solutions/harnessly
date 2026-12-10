// Generated from native/bridge/schema.json by tools/native-bridge.mjs (node tools/native-bridge.mjs --write); do not edit.

/** The protocol of window.harnessly this page speaks. */
export const NATIVE_PROTOCOL = 2;

/** Each method of a desktop shell: what it takes and what it answers. */
export interface NativeMethods {
  /** Opens a link in the system (the default browser, the mail app). */
  'external.open': { params: { url: string }; result: void };
  /** A system notification while no window of the app is focused; false when it was not shown. */
  'notify.show': { params: { title: string; body: string }; result: boolean };
  /** A system notification while no window of the app is focused, about a chat or a page: a click brings the window back and fires notify.open with the chat (an id, '' for none) and the address (a path or URL of the same server, '' for none); false when it was not shown. */
  'notify.show.v2': { params: { title: string; body: string; chat: string; url: string }; result: boolean };
  /** A new window of the same server. */
  'window.new': { params: Record<string, never>; result: void };
  /** Closes the window of the page (⌘W on the last tab). */
  'window.close': { params: Record<string, never>; result: void };
  /** Returns the name and icon of the workspace that hosts this view. */
  'workspace.current': { params: Record<string, never>; result: { name: string; icon: string } };
  /** Opens the desktop workspace menu at the given viewport position in CSS pixels. Workspace selection stays in the shell. */
  'workspace.menu': { params: { x: number; y: number }; result: void };
  /** The number on the app's Dock icon; 0 takes it away. */
  'dock.badge': { params: { count: number }; result: void };
  /** The language of the shell's own menus and dialogs. */
  'app.locale': { params: { locale: string }; result: void };
  /** The shell's light or dark appearance, following the page's theme. */
  'app.theme': { params: { theme: 'light' | 'dark' | 'system' }; result: void };
  /** Retired. Current shells and pages disable this capability. */
  'app.connect': { params: { url: string }; result: boolean };
  /** Asks the update feed for a newer shell; it downloads and installs on quit. Null when there is none or no feed. */
  'updates.check': { params: Record<string, never>; result: string | null };
  /** Reports whether the hub rejected this shell's protocol for its web bundle. Shows the native update notice in the calling window. */
  'web.update.required': { params: { required: boolean }; result: void };
  /** Installs the downloaded update and restarts the app into it; false when no update is downloaded yet. */
  'updates.install': { params: Record<string, never>; result: boolean };
  /** What the person's chats are doing, for the menu-bar (tray) icon: the counts and the chats to list (the first few are shown). */
  'tray.status': { params: { working: number; waiting: number; chats: { id: string; title: string; state: 'working' | 'waiting' | 'done' | 'failed' | 'idle' }[] }; result: void };
  /** Keeps the device token of the page's server in the system's keychain (macOS Keychain, Windows Credential Manager); false when it was not kept. */
  'device.token.set': { params: { token: string }; result: boolean };
  /** The device token of the page's server from the keychain; null when none is kept. */
  'device.token.get': { params: Record<string, never>; result: string | null };
  /** Forgets the device token of the page's server. */
  'device.token.clear': { params: Record<string, never>; result: boolean };
  /** Memory and processor load of the computer. */
  'system.resources': { params: Record<string, never>; result: unknown };
  /** The real path on disk of a file dropped on or picked in the page. */
  'files.path': { params: { file: File }; result: string };
  /** Retired. Current shells and pages disable this capability. */
  'browser.pane.open': { params: { tab: string; url: string; script: string; bounds: { x: number; y: number; width: number; height: number } }; result: void };
  /** Opens or shows a native pane tab for an HTTP(S) address. */
  'browser.pane.open.v2': { params: { tab: string; url: string; bounds: { x: number; y: number; width: number; height: number } }; result: void };
  /** Moves or hides the pane's browser webview of a tab. */
  'browser.pane.bounds': { params: { tab: string; bounds: { x: number; y: number; width: number; height: number }; visible: boolean }; result: void };
  /** Navigates the pane's browser webview of a tab. */
  'browser.pane.go': { params: { tab: string; url: string }; result: void };
  /** Back (step < 0), forward (step > 0) or reload (0) in the pane's browser webview of a tab. */
  'browser.pane.history': { params: { tab: string; step: number }; result: void };
  /** Closes the pane's browser webview of a tab. */
  'browser.pane.close': { params: { tab: string }; result: void };
  /** Retired. Current shells and pages disable this capability. */
  'browser.pane.act': { params: { tab: string; message: unknown; timeoutMs: number }; result: unknown };
  /** Asks the system for notifications and answers the device's push token of Apple's service (iOS); null when the person refused or the system gave none. */
  'push.token': { params: Record<string, never>; result: { env: 'production' | 'sandbox'; token: string } | null };
  /** Retired. Current shells and pages disable this capability. */
  'browser.helper.status': { params: Record<string, never>; result: { available: boolean; enabled: boolean; state: 'off' | 'downloading' | 'starting' | 'running' | 'failed'; downloaded: number; error?: string; device: string; computer: string } };
  /** Retired. Current shells and pages disable this capability. */
  'browser.helper.enable': { params: { enabled: boolean }; result: { available: boolean; enabled: boolean; state: 'off' | 'downloading' | 'starting' | 'running' | 'failed'; downloaded: number; error?: string; device: string; computer: string } };
  /** Retired. Current shells and pages disable this capability. */
  'browser.helper.send': { params: { message: string }; result: void };
  /** Starts pairing this computer with the hub of the page (macOS): a new key; the page sends what it answers to POST /api/me/devices and then calls hub.device.finish with the device's id. */
  'hub.device.begin': { params: Record<string, never>; result: { name: string; os: string; arch: string; publicKey: string } };
  /** Ends pairing: the key goes to the keychain under the id the hub gave and the link to the hub starts, with no rights yet. */
  'hub.device.finish': { params: { id: string }; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
  /** This computer as a device of the hub: paired or not, its rights, the link's state, whether macOS lets the app read the screen. Only the paired hub's pages may ask once paired. */
  'hub.device.status': { params: Record<string, never>; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
  /** Sets the rights of the hub's agents on this computer. Taking one away is at once; turning one on asks the person in the app's own dialog (and macOS for the screen); folders are only removed here, hub.device.folder adds one. */
  'hub.device.grants': { params: { grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean } }; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
  /** Adds a folder the hub's agents may read, chosen in the system's folder picker. */
  'hub.device.folder': { params: Record<string, never>; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
  /** Unpairs this computer here: the link stops and the key leaves the keychain (the page removes the device in the hub). */
  'hub.device.forget': { params: Record<string, never>; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
  /** Drops any stuck link or backoff sleep and immediately redials the hub for this paired computer. */
  'hub.device.reconnect': { params: Record<string, never>; result: { paired: boolean; id?: string; hub?: string; grants: { screen?: boolean; browser?: boolean; files?: string[]; apps?: boolean; clipboard?: boolean }; link: { state: 'off' | 'connecting' | 'online' | 'waiting' | 'revoked'; error?: string; lastCall?: string }; screenPermission: boolean } };
}

/** Each event a desktop shell sends the page, with what it carries. */
export interface NativeEvents {
  /** A click on a notification the shell showed. */
  'notify.action': { action?: string };
  /** A click on a notification of notify.show.v2: the chat and the address it was about (absent when none). */
  'notify.open': { chat?: string; url?: string };
  /** A chat picked in the menu-bar (tray) menu: the window comes forward and the page opens it. */
  'chat.open': { chat: string };
  /** The quick prompt's global hotkey (or its tray item): the window comes forward and the page puts the person on a new chat's prompt. */
  'quick.prompt': Record<string, never>;
  /** A move of the pane's browser of a tab: its address, title, loading state. */
  'browser.pane': Record<string, unknown>;
  /** A tap on a push notification of the app (iOS): the conversation it leads to; also the tap that launched the app. */
  'push.open': { tabId: string; workspaceId?: string; machine?: string; kind?: string };
  /** Retired. Current shells and pages disable this capability. */
  'browser.helper': { status?: Record<string, unknown>; messages?: string[] };
}

export type NativeMethod = keyof NativeMethods;
export type NativeEvent = keyof NativeEvents;

export const NATIVE_METHODS: readonly NativeMethod[] = [
  'external.open',
  'notify.show',
  'notify.show.v2',
  'window.new',
  'window.close',
  'workspace.current',
  'workspace.menu',
  'dock.badge',
  'app.locale',
  'app.theme',
  'app.connect',
  'updates.check',
  'web.update.required',
  'updates.install',
  'tray.status',
  'device.token.set',
  'device.token.get',
  'device.token.clear',
  'system.resources',
  'files.path',
  'browser.pane.open',
  'browser.pane.open.v2',
  'browser.pane.bounds',
  'browser.pane.go',
  'browser.pane.history',
  'browser.pane.close',
  'browser.pane.act',
  'push.token',
  'browser.helper.status',
  'browser.helper.enable',
  'browser.helper.send',
  'hub.device.begin',
  'hub.device.finish',
  'hub.device.status',
  'hub.device.grants',
  'hub.device.folder',
  'hub.device.forget',
  'hub.device.reconnect',
];
export const NATIVE_EVENTS: readonly NativeEvent[] = [
  'notify.action',
  'notify.open',
  'chat.open',
  'quick.prompt',
  'browser.pane',
  'push.open',
  'browser.helper',
];
