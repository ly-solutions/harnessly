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
  /** The chats this page's sidebar lists, for Harnessly Desktop's shared sidebar of all servers. Sent when they change (throttled) by a page whose config asks for the shared sidebar (hl-config desktop.sidebar = 'shared'). */
  'sidebar.publish': { params: { chats: { id: string; title: string; status: string; pinned: boolean; unread: boolean; projectId: string | null; parentId: string | null; lastActivityAt: number; machine: string | null }[]; projects: { id: string; name: string }[]; current: string | null }; result: void };
  /** An operation of Harnessly Desktop itself, for its shared sidebar and its section of the settings: op names it (state, select, open, newChat, navigate, server.add, server.remove, server.proxy, browser, sidebar.mode, sidebar.overlay, appearance, appearance.set: the window's look the app keeps itself, never in the person's settings), args carry its fields. The shell refuses unknown ops; the answer is the op's own. */
  'desktop.call': { params: { op: string; args: Record<string, unknown> }; result: unknown };
  /** Everything this page's own sidebar is drawn from (the Sidebar component's props, functions replaced by references), for Harnessly Desktop's shared sidebar to draw the very same sidebar for all servers. Sent when it changes (throttled) by a page under the shared sidebar. */
  'sidebar.props': { params: { props: Record<string, unknown> }; result: void };
  /** Harnessly Desktop links the browser of this computer to the page's server for the agents of a machine, as the person starts writing a prompt (a gesture in the window in front). The answer says whether it is ready and, when it is, the hint to put under the prompt (the device the agent is to use) (naming computer_task when they may also control this computer); else why not, in words. */
  'browser.local.prepare': { params: { machine: string }; result: { ok: boolean; device?: string; hint?: string; error?: string } };
  /** A prompt the person just sent with the hint of browser.local.prepare: its chat (null for a new chat not made yet) may use the browser of this computer. */
  'browser.local.allow': { params: { machine: string; chat: string | null }; result: { ok: boolean } };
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
  /** What Harnessly Desktop shows now (its servers with their chats, the server and chat in front, its settings), for its shared sidebar and its section of the settings. Sent whenever it changes. */
  'desktop.state': Record<string, unknown>;
  /** Local control panel actions for the active account. The device is supplied only after an explicit link to one conversation. A guest action carries the user's prompt, the isolated browser device and the approved HTTPS origin without a path. Never attach personal desktop control or retry on another device. */
  'desktop.control': { action: 'voice' | 'shortcut' | 'stop' | 'text' | 'wake' | 'arm' | 'disarm' | 'inspect' | 'voiceSettings' | 'provider' | 'guest'; origin?: string; provider?: 'subscription' | 'gemini' | 'key'; text?: string; chat?: string | null; machine?: string | null; device?: string };
  /** Explicit dictation into the active account's local island. Reply only to control.dictation with requestId and phase recording, processing, done or error. Only done carries draft text (up to 2000 characters). Never submit it to a chat. */
  'desktop.dictation': { action: 'dictation'; phase: 'start' | 'finish' | 'cancel'; requestId: string; chat: string | null; machine: string | null };
  /** Capability marker for a separate chat window. It does not own the global microphone or the shared sidebar. */
  'desktop.detached': Record<string, never>;
  /** The shared sidebar of Harnessly Desktop asks the page in front to go somewhere of its own: path is an app route relative to the page's base (for example settings/desktop, or empty for home). */
  'desktop.navigate': { path: string };
  /** The shared sidebar of Harnessly Desktop calls a function of this page's sidebar props (path names it as published by sidebar.props, args are its arguments as plain data). */
  'desktop.sidebarCall': { path: string; args: unknown[] };
  /** The link of the browser of this computer to the page's server is up for a machine, or gone (machine null): a hint the page keeps is no longer good. */
  'browser.local.state': { machine: string | null };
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
  'sidebar.publish',
  'desktop.call',
  'sidebar.props',
  'browser.local.prepare',
  'browser.local.allow',
];
export const NATIVE_EVENTS: readonly NativeEvent[] = [
  'notify.action',
  'notify.open',
  'chat.open',
  'quick.prompt',
  'browser.pane',
  'push.open',
  'browser.helper',
  'desktop.state',
  'desktop.control',
  'desktop.dictation',
  'desktop.detached',
  'desktop.navigate',
  'desktop.sidebarCall',
  'browser.local.state',
];
