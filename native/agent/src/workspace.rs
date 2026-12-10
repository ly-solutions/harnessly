#[path = "access.rs"]
mod access;
pub(crate) use access::{file_path, Pending};

use crate::device_link::{self, Grants, Identity, KeyStore, LinkHandle, Shared};
use crate::protocol::{Group, ToolCall};
use crate::wire::{RefusalCode, WorkspaceAction, WorkspaceUpdate, VERSION};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::{BTreeMap, BTreeSet};
use std::fs::{self, OpenOptions};
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use tokio::runtime::Handle;
use url::Url;
use uuid::Uuid;

#[derive(Clone, Debug, Serialize, Deserialize)]
struct Workspace {
    origin: String,
    device: Option<String>,
    #[serde(default)]
    grants: Grants,
    #[serde(default = "default_ask_policy")]
    ask: BTreeSet<Group>,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    bookmarks: BTreeMap<String, String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    tools_folder: Option<PathBuf>,
}

fn default_ask_policy() -> BTreeSet<Group> {
    [Group::Files, Group::Computer, Group::Browser].into()
}

impl Default for Workspace {
    fn default() -> Self {
        Self {
            origin: String::new(),
            device: None,
            grants: Grants::default(),
            ask: default_ask_policy(),
            bookmarks: BTreeMap::new(),
            tools_folder: None,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DesktopChat {
    conversation_id: String,
    machine_id: String,
    title: String,
    state: String,
    #[serde(default)]
    started_at: u64,
    updated_at: u64,
    #[serde(default)]
    completed_at: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    progress: Option<f64>,
    unread: bool,
    online: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    provider: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    question_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    permission_id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    result: Option<DesktopResult>,
    #[serde(skip_serializing_if = "Option::is_none")]
    gate: Option<DesktopGate>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct DesktopGate {
    id: String,
    items: Vec<DesktopGateItem>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct DesktopGateItem {
    text: String,
    #[serde(default)]
    multi: bool,
    options: Vec<DesktopGateOption>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct DesktopGateOption {
    id: String,
    label: String,
    scope: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct DesktopResult {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    answer: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    artifacts: Vec<DesktopArtifact>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
struct DesktopArtifact {
    kind: String,
    title: String,
    url: Option<String>,
}

#[derive(Debug, PartialEq, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DesktopFeed {
    chats: Vec<DesktopChat>,
    #[serde(default)]
    limits: Vec<DesktopLimit>,
    #[serde(default)]
    inbox: Vec<DesktopInboxItem>,
    #[serde(default)]
    desktop_requests: Vec<DesktopRequest>,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DesktopRequest {
    request_id: String,
    kind: String,
    agent: DesktopRequestAgent,
    started_at: u64,
    expires_at: u64,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DesktopRequestAgent {
    machine_id: String,
    conversation_id: String,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct DesktopLimit {
    machine_id: String,
    provider: String,
    model: Option<String>,
    window: String,
    used_pct: f64,
    resets_at: u64,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
struct DesktopInboxItem {
    id: String,
    kind: String,
    title: String,
    text: Option<String>,
    url: Option<String>,
    at: u64,
}

#[derive(Default)]
struct State {
    entries: BTreeMap<String, Workspace>,
    links: BTreeMap<String, (LinkHandle, Arc<Shared>)>,
    active: Option<String>,
    paused: bool,
    requests: Vec<Pending>,
    generations: BTreeMap<String, u64>,
    chat_feeds: BTreeMap<String, DesktopFeed>,
}

pub struct Registry {
    root: PathBuf,
    runtime: Handle,
    state: Mutex<State>,
    #[cfg(any(target_os = "macos", test))]
    local_updates: tokio::sync::watch::Sender<()>,
    #[cfg(all(target_os = "macos", not(test)))]
    executors: crate::remote::Executors,
}

impl Registry {
    pub fn open(root: PathBuf, runtime: Handle) -> io::Result<Arc<Self>> {
        fs::create_dir_all(&root)?;
        let mut entries = match fs::read(root.join("workspaces.json")) {
            Ok(raw) => serde_json::from_slice(&raw)?,
            Err(err) if err.kind() == io::ErrorKind::NotFound => Default::default(),
            Err(err) => return Err(err),
        };
        Self::restore_bookmarks(&mut entries);
        let registry = Arc::new(Self {
            root,
            #[cfg(all(target_os = "macos", not(test)))]
            executors: Default::default(),
            runtime,
            #[cfg(any(target_os = "macos", test))]
            local_updates: tokio::sync::watch::channel(()).0,
            state: Mutex::new(State {
                entries,
                ..Default::default()
            }),
        });
        {
            let mut state = registry.state.lock().unwrap();
            let ids: Vec<_> = state.entries.keys().cloned().collect();
            for id in ids {
                if valid_id(&id) {
                    registry.start(&mut state, &id);
                }
            }
        }
        Ok(registry)
    }

    pub fn update(self: &Arc<Self>, update: WorkspaceUpdate) -> Result<Value, RefusalCode> {
        use RefusalCode::{InvalidRequest, UiUnavailable};
        if update.version != VERSION || !valid_id(&update.workspace_id) {
            return Err(InvalidRequest);
        }
        let id = update.workspace_id;
        let mut state = self.state.lock().unwrap();
        let keys = KeyStore::new(self.root.clone());
        let result = match update.action {
            WorkspaceAction::Upsert if update.device_id.is_none() => {
                let origin = hub_origin(update.origin.as_deref().ok_or(InvalidRequest)?)
                    .ok_or(InvalidRequest)?;
                if state
                    .entries
                    .get(&id)
                    .is_some_and(|existing| existing.origin != origin)
                {
                    return Err(InvalidRequest);
                }
                let seed = keys.get_or_create(&id).map_err(|_| UiUnavailable)?;
                if !state.entries.contains_key(&id) {
                    let mut entries = state.entries.clone();
                    entries.insert(
                        id.clone(),
                        Workspace {
                            origin,
                            ..Default::default()
                        },
                    );
                    self.persist(&mut state, entries)
                        .map_err(|_| UiUnavailable)?;
                }
                let entry = &state.entries[&id];
                let key = device_link::public_key(&seed).map_err(|_| UiUnavailable)?;
                let mut out = json!({"publicKey": key, "name": "Harnessly Agent", "os": "macos",
                    "arch": if std::env::consts::ARCH == "aarch64" { "arm64" } else { std::env::consts::ARCH }});
                if let Some(device) = &entry.device {
                    out["deviceId"] = json!(device);
                }
                out
            }
            WorkspaceAction::Pair => {
                let origin = hub_origin(update.origin.as_deref().ok_or(InvalidRequest)?)
                    .ok_or(InvalidRequest)?;
                let device = update
                    .device_id
                    .filter(|id| valid_device(id))
                    .ok_or(InvalidRequest)?;
                let mut entries = state.entries.clone();
                let entry = entries.get_mut(&id).ok_or(InvalidRequest)?;
                if entry.origin != origin
                    || entry
                        .device
                        .as_ref()
                        .is_some_and(|paired| paired != &device)
                {
                    return Err(InvalidRequest);
                }
                keys.get(&id).map_err(|_| UiUnavailable)?;
                entry.device = Some(device);
                self.persist(&mut state, entries)
                    .map_err(|_| UiUnavailable)?;
                if !state.links.contains_key(&id) {
                    self.start(&mut state, &id);
                }
                json!({})
            }
            WorkspaceAction::Remove if update.origin.is_none() && update.device_id.is_none() => {
                state.chat_feeds.remove(&id);
                Self::clear_requests(&mut state, &id);
                #[cfg(all(target_os = "macos", not(test)))]
                self.executors.stop(Some(&id));
                if let Some((link, _)) = state.links.remove(&id) {
                    link.stop();
                }
                if state.active.as_deref() == Some(&id) {
                    state.active = None;
                }
                // Erase the key first so a crash during removal cannot reconnect on restart.
                keys.erase(&id).map_err(|_| UiUnavailable)?;
                let mut entries = state.entries.clone();
                entries.remove(&id);
                self.persist(&mut state, entries)
                    .map_err(|_| UiUnavailable)?;
                json!({})
            }
            WorkspaceAction::Activate if update.origin.is_none() && update.device_id.is_none() => {
                if !state.entries.contains_key(&id) {
                    return Err(InvalidRequest);
                }
                if let Some(old) = state.active.replace(id.clone()) {
                    if old != id {
                        *state.generations.entry(old).or_default() += 1;
                    }
                }
                json!({})
            }
            _ => return Err(InvalidRequest),
        };
        Ok(result)
    }

    #[cfg(any(target_os = "macos", test))]
    pub fn has_workspace(&self, id: &str) -> bool {
        valid_id(id) && self.state.lock().unwrap().entries.contains_key(id)
    }

    #[cfg(any(target_os = "macos", test))]
    pub fn local_changes(&self) -> tokio::sync::watch::Receiver<()> {
        self.local_updates.subscribe()
    }

    fn announce_local_change(&self) {
        #[cfg(any(target_os = "macos", test))]
        let _ = self.local_updates.send(());
        #[cfg(all(target_os = "macos", not(test)))]
        crate::mac::state_changed();
    }

    fn persist(&self, state: &mut State, entries: BTreeMap<String, Workspace>) -> io::Result<()> {
        write_json(&self.root.join("workspaces.json"), &entries)?;
        state.entries = entries;
        self.announce_local_change();
        Ok(())
    }

    fn start(self: &Arc<Self>, state: &mut State, id: &str) {
        let workspace = &state.entries[id];
        let Some(device) = workspace.device.clone() else {
            return;
        };
        let Ok(seed) = KeyStore::new(self.root.clone()).get(id) else {
            return;
        };
        let me = Identity {
            id: device.clone(),
            hub: workspace.origin.clone(),
            seed,
            shell_version: env!("CARGO_PKG_VERSION").into(),
        };
        let keeper = Arc::downgrade(self);
        let revoked = keeper.clone();
        let caller = keeper.clone();
        let grants_id = id.to_owned();
        let revoked_id = id.to_owned();
        let call_id = id.to_owned();
        let feed_id = id.to_owned();
        let feeds = Arc::downgrade(self);
        let shared = Shared::new_mcp(
            workspace.grants.clone(),
            Box::new(move |grants, revoked| {
                keeper
                    .upgrade()
                    .ok_or("Agent stopping")?
                    .record_revoke(&grants_id, grants, revoked)
                    .map_err(|_| "Failed to save revoked permissions".to_string())
            }),
            Box::new(move || {
                if let Some(registry) = revoked.upgrade() {
                    registry.unpair(&revoked_id, &device);
                }
            }),
            Box::new(move |session, request| {
                let caller = caller.clone();
                let id = call_id.clone();
                Box::pin(async move {
                    crate::protocol::handle(caller, &id, session, request, true).await
                })
            }),
            Box::new(move |feed| {
                if let Some(registry) = feeds.upgrade() {
                    registry.update_feed(&feed_id, feed);
                }
            }),
            Box::new(|| {
                #[cfg(all(target_os = "macos", not(test)))]
                crate::mac::state_changed();
            }),
        );
        let (link, task) = device_link::start(me, shared.clone());
        state.links.insert(id.into(), (link, shared));
        self.runtime.spawn(task);
    }

    fn record_revoke(&self, id: &str, grants: &Grants, revoked: &[String]) -> io::Result<()> {
        let mut state = self.state.lock().unwrap();
        let mut entries = state.entries.clone();
        Self::clear_requests(&mut state, id);
        let mut grants = grants.clone();
        if !grants.screen || !grants.apps || !grants.clipboard {
            grants.screen = false;
            grants.apps = false;
            grants.clipboard = false;
        }
        if let Some(entry) = entries.get_mut(id) {
            #[cfg(all(target_os = "macos", not(test)))]
            if entry.grants.files != grants.files {
                self.executors.stop(Some(id));
                let id = id.to_owned();
                std::thread::spawn(move || crate::mac::stop_runtime(&id));
            }
            for name in revoked {
                match name.as_str() {
                    "files" => {
                        entry.ask.remove(&Group::Files);
                    }
                    "browser" => {
                        entry.ask.remove(&Group::Browser);
                    }
                    "screen" | "apps" | "clipboard" => {
                        entry.ask.remove(&Group::Computer);
                    }
                    _ => {}
                }
            }
            entry
                .bookmarks
                .retain(|root, _| grants.files.contains(root));
            entry.grants = grants.clone();
        }
        *state.generations.entry(id.into()).or_default() += 1;
        if let Some((_, link)) = state.links.get(id) {
            link.set_grants(grants);
        }
        self.persist(&mut state, entries)
    }

    fn unpair(&self, id: &str, device: &str) {
        let mut state = self.state.lock().unwrap();
        let mut entries = state.entries.clone();
        let Some(entry) = entries.get_mut(id) else {
            return;
        };
        if entry.device.as_deref() != Some(device) {
            return;
        }
        state.links.remove(id);
        state.chat_feeds.remove(id);
        Self::clear_requests(&mut state, id);
        #[cfg(all(target_os = "macos", not(test)))]
        self.executors.stop(Some(id));
        let _ = KeyStore::new(self.root.clone()).erase(id);
        entry.grants = Grants::default();
        entry.device = None;
        entry.tools_folder = None;
        entry.ask.clear();
        entry.bookmarks.clear();
        let _ = self.persist(&mut state, entries);
    }

    pub fn grants(&self, id: &str) -> Grants {
        let state = self.state.lock().unwrap();
        if state.paused {
            return Grants::default();
        }
        state
            .links
            .get(id)
            .map(|(_, link)| link.grants.lock().unwrap().clone())
            .unwrap_or_default()
    }

    pub fn authorize(
        &self,
        id: &str,
        group: Group,
        call: &ToolCall,
    ) -> Result<(u64, Grants), RefusalCode> {
        let state = self.state.lock().unwrap();
        let checked = permit(&state, id, group).and_then(|grants| {
            if group == Group::Files
                && access::file_path(&call.arguments)
                    .is_some_and(|path| !grants.files.iter().any(|root| path.starts_with(root)))
            {
                return Err(RefusalCode::NeedsPermission);
            }
            Ok(grants)
        });
        if matches!(checked, Err(RefusalCode::NeedsPermission))
            && state
                .entries
                .get(id)
                .is_some_and(|entry| entry.ask.contains(&group))
        {
            // Reserve a refused ask too. An approval authorizes a fresh call,
            // never a retry using the request's original idempotency key.
            reserve_call(&self.root, id, call)?;
        }
        let grants = checked?;
        reserve_call(&self.root, id, call)?;
        Ok((
            state.generations.get(id).copied().unwrap_or_default(),
            grants,
        ))
    }

    pub fn may_dispatch(&self, id: &str, group: Group, generation: u64) -> bool {
        let state = self.state.lock().unwrap();
        state.generations.get(id).copied().unwrap_or_default() == generation
            && permit(&state, id, group).is_ok()
    }

    #[cfg(all(target_os = "macos", not(test)))]
    pub fn configure_tools(&self, id: &str, folder: Option<&Path>) -> io::Result<()> {
        let mut state = self.state.lock().unwrap();
        let mut entries = state.entries.clone();
        let entry = entries
            .get_mut(id)
            .ok_or_else(|| io::Error::from(io::ErrorKind::NotFound))?;
        let root = folder.map(Path::canonicalize).transpose()?;
        if root.as_ref().is_some_and(|root| {
            !root.is_dir()
                || !entry
                    .grants
                    .files
                    .iter()
                    .any(|allowed| root.starts_with(allowed))
        }) {
            return Err(io::Error::from(io::ErrorKind::PermissionDenied));
        }
        entry.tools_folder = root;
        self.executors.stop(Some(id));
        self.persist(&mut state, entries)?;
        if let Some((_, link)) = state.links.get(id) {
            link.announce_mcp_tools();
        }
        Ok(())
    }

    pub fn executor_available(&self, id: &str) -> bool {
        let state = self.state.lock().unwrap();
        !state.paused
            && state.entries.get(id).is_some_and(|entry| {
                entry.tools_folder.as_ref().is_some_and(|root| {
                    entry
                        .grants
                        .files
                        .iter()
                        .any(|allowed| root.starts_with(allowed))
                })
            })
    }

    #[cfg(all(target_os = "macos", not(test)))]
    pub async fn executor_request(
        &self,
        id: &str,
        request: crate::remote::Request,
    ) -> Result<Value, (RefusalCode, String)> {
        let path = {
            let state = self.state.lock().unwrap();
            state
                .entries
                .get(id)
                .filter(|_| !state.paused)
                .and_then(|entry| {
                    entry.tools_folder.as_ref().filter(|root| {
                        entry
                            .grants
                            .files
                            .iter()
                            .any(|allowed| root.starts_with(allowed))
                    })
                })
                .cloned()
        }
        .ok_or((
            RefusalCode::NeedsPermission,
            "Enable this workspace's Mac CLI tools and share its root folder locally".into(),
        ))?;
        let stable = path
            .canonicalize()
            .ok()
            .filter(|resolved| resolved == &path && resolved.is_dir())
            .ok_or((
                RefusalCode::NeedsPermission,
                "The Mac executor folder moved or is unavailable".into(),
            ))?;
        self.executors
            .request(id, &stable, &self.root, request)
            .await
    }

    #[cfg(target_os = "macos")]
    pub fn runtime_access(&self, id: &str) -> Option<(String, Vec<String>, PathBuf)> {
        let state = self.state.lock().unwrap();
        let entry = state.entries.get(id)?;
        entry.device.as_ref()?;
        Some((
            entry.origin.clone(),
            entry.grants.files.clone(),
            self.root.join(format!("runtime-{id}")),
        ))
    }

    fn update_feed(&self, id: &str, feed: Value) {
        let Ok(mut feed) = serde_json::from_value::<DesktopFeed>(feed) else {
            return;
        };
        feed.chats.truncate(64);
        feed.limits.truncate(24);
        feed.inbox.truncate(12);
        feed.desktop_requests.truncate(96);
        feed.desktop_requests.retain(|request| {
            request.request_id.len() == 20
                && request
                    .request_id
                    .bytes()
                    .all(|ch| ch.is_ascii_lowercase() || (b'2'..=b'7').contains(&ch))
                && matches!(request.kind.as_str(), "enableDevices" | "openMacApp")
                && (1..=128).contains(&request.agent.machine_id.len())
                && (1..=128).contains(&request.agent.conversation_id.len())
        });
        feed.chats.retain(|chat| {
            !chat.conversation_id.is_empty()
                && chat.conversation_id.len() <= 128
                && !chat.machine_id.is_empty()
                && chat.machine_id.len() <= 128
        });
        for chat in &mut feed.chats {
            if let Some(result) = &mut chat.result {
                result.artifacts.truncate(4);
            }
        }
        let mut state = self.state.lock().unwrap();
        if !state.links.contains_key(id) || state.chat_feeds.get(id) == Some(&feed) {
            return;
        }
        state.chat_feeds.insert(id.into(), feed);
        drop(state);
        #[cfg(all(target_os = "macos", not(test)))]
        crate::mac::state_changed();
    }

    pub fn display(&self) -> Value {
        let state = self.state.lock().unwrap();
        let spaces: Vec<Value> = state.entries.iter().map(|(id, entry)| {
            let link_status = state.links.get(id).map(|(_, link)| link.status.lock().unwrap().clone());
            let link_state = link_status.as_ref().map(|s| s.state.as_str()).unwrap_or("off");
            let link_error = link_status.as_ref().and_then(|s| s.error.clone());
            json!({
                "id": id, "origin": entry.origin, "grants": entry.grants,
                "name": Url::parse(&entry.origin).ok().and_then(|url| url.host_str().map(str::to_owned)),
                "chats": state.chat_feeds.get(id).map(|feed| feed.chats.as_slice()).unwrap_or_default(),
                "limits": state.chat_feeds.get(id).map(|feed| feed.limits.as_slice()).unwrap_or_default(),
                "inbox": state.chat_feeds.get(id).map(|feed| feed.inbox.as_slice()).unwrap_or_default(),
                "desktopRequests": state.chat_feeds.get(id).map(|feed| feed.desktop_requests.as_slice()).unwrap_or_default(),
                "feedReady": state.chat_feeds.contains_key(id),
                "paired": entry.device.is_some(),
                "deviceId": entry.device,
                "tools": entry.tools_folder.is_some(),
                "online": link_state == "online",
                "linkState": link_state,
                "linkError": link_error,
            })
        }).collect();
        json!({"paused": state.paused, "spaces": spaces, "permissionRequests": Self::active_requests(&state, None)})
    }

    pub fn reconnect(self: &Arc<Self>, id: &str) -> bool {
        let mut state = self.state.lock().unwrap();
        let reconnected = if let Some((handle, _)) = state.links.get(id) {
            handle.reconnect();
            true
        } else if state.entries.get(id).is_some_and(|e| e.device.is_some()) {
            self.start(&mut state, id);
            state.links.contains_key(id)
        } else {
            false
        };
        drop(state);
        if reconnected {
            #[cfg(all(target_os = "macos", not(test)))]
            crate::mac::state_changed();
        }
        reconnected
    }

    pub fn reconnect_all(self: &Arc<Self>) {
        let mut state = self.state.lock().unwrap();
        let ids: Vec<String> = state.entries.keys().cloned().collect();
        for id in ids {
            if let Some((handle, _)) = state.links.get(&id) {
                handle.reconnect();
            } else if state.entries.get(&id).is_some_and(|e| e.device.is_some()) {
                self.start(&mut state, &id);
            }
        }
        drop(state);
        #[cfg(all(target_os = "macos", not(test)))]
        crate::mac::state_changed();
    }

    pub fn pause(&self, paused: bool) {
        let mut state = self.state.lock().unwrap();
        state.paused = paused;
        self.announce_local_change();
        if paused {
            state.requests.clear();
            #[cfg(all(target_os = "macos", not(test)))]
            self.executors.stop(None);
            let ids: Vec<_> = state.entries.keys().cloned().collect();
            for id in ids {
                *state.generations.entry(id).or_default() += 1;
            }
        }
        for (handle, link) in state.links.values() {
            if !paused && link.status.lock().unwrap().state != "online" {
                handle.reconnect();
            }
            link.announce_mcp_tools();
        }
    }

    pub fn local_grant(
        &self,
        id: &str,
        group: Group,
        enabled: bool,
        folders: Vec<String>,
    ) -> io::Result<()> {
        let mut state = self.state.lock().unwrap();
        self.set_grant(&mut state, id, group, enabled, folders)?;
        if !enabled {
            Self::clear_requests(&mut state, id);
            self.announce_local_change();
        }
        Ok(())
    }

    fn set_grant(
        &self,
        state: &mut State,
        id: &str,
        group: Group,
        enabled: bool,
        folders: Vec<String>,
    ) -> io::Result<()> {
        let mut entries = state.entries.clone();
        let entry = entries
            .get_mut(id)
            .ok_or_else(|| io::Error::from(io::ErrorKind::NotFound))?;
        let mut grants = entry.grants.clone();
        match group {
            Group::Browser => grants.browser = enabled,
            Group::Computer => {
                grants.screen = enabled;
                grants.apps = enabled;
                grants.clipboard = enabled;
            }
            Group::Files => {
                #[cfg(all(target_os = "macos", not(test)))]
                self.executors.stop(Some(id));
                if enabled {
                    for folder in folders {
                        if !grants.files.contains(&folder) {
                            grants.files.push(folder);
                        }
                    }
                } else {
                    grants.files.clear();
                    entry.bookmarks.clear();
                }
            }
        }
        let grants = grants.clean();
        entry.grants = grants.clone();
        self.persist(state, entries)?;
        *state.generations.entry(id.into()).or_default() += 1;
        if let Some((_, link)) = state.links.get(id) {
            link.set_grants(grants);
        }
        Ok(())
    }

    fn clear_requests(state: &mut State, id: &str) {
        state.requests.retain(|p| p.workspace_id() != id);
    }

    pub fn audit(&self, id: &str, tool: &str, stage: &str) {
        // The metadata is local. Tool arguments and output can contain user data.
        let _guard = self.state.lock().unwrap();
        let path = self.root.join("activity.jsonl");
        if fs::metadata(&path).is_ok_and(|meta| meta.len() >= 1 << 20) {
            let _ = fs::rename(&path, self.root.join("activity.previous.jsonl"));
        }
        let mut options = OpenOptions::new();
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        if let Ok(mut file) = options.create(true).append(true).open(path) {
            let _ = writeln!(
                file,
                "{}",
                json!({"time": crate::protocol::now_ms(), "workspace": id, "tool": tool, "stage": stage})
            );
        }
    }
}

fn permit(state: &State, id: &str, group: Group) -> Result<Grants, RefusalCode> {
    let (_, link) = state.links.get(id).ok_or(RefusalCode::UiUnavailable)?;
    let grants = link.grants.lock().unwrap().clone();
    if state.paused
        || (group != Group::Files && state.active.as_deref().is_some_and(|active| active != id))
    {
        return Err(RefusalCode::UiUnavailable);
    }
    if !group.granted(&grants) {
        return Err(RefusalCode::NeedsPermission);
    }
    Ok(grants)
}

fn valid_id(id: &str) -> bool {
    Uuid::parse_str(id).is_ok_and(|uuid| uuid.hyphenated().to_string() == id)
}

fn valid_device(id: &str) -> bool {
    id.starts_with("dv_")
        && (4..=128).contains(&id.len())
        && id
            .bytes()
            .all(|c| c.is_ascii_alphanumeric() || c == b'_' || c == b'-')
}

fn hub_origin(origin: &str) -> Option<String> {
    let url = Url::parse(origin).ok()?;
    if url.scheme() != "https"
        || url.host_str().is_none()
        || !url.username().is_empty()
        || url.password().is_some()
        || url.query().is_some()
        || url.fragment().is_some()
        || url.path() != "/"
    {
        return None;
    }
    Some(url.origin().ascii_serialization())
}

fn write_json(path: &Path, value: &impl Serialize) -> io::Result<()> {
    let pending = path.with_extension("pending");
    let mut options = OpenOptions::new();
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options
        .write(true)
        .truncate(true)
        .create(true)
        .open(&pending)?;
    serde_json::to_writer(&mut file, value)?;
    file.flush()?;
    file.sync_all()?;
    fs::rename(pending, path)?;
    fs::File::open(path.parent().unwrap())?.sync_all()
}

// An executed key stays on disk until expiry. The deadline is a mandatory prefix
// of the key, so expired entries can be collected even after a process restart.
fn reserve_call(root: &Path, id: &str, call: &ToolCall) -> Result<(), RefusalCode> {
    use RefusalCode::{OutcomeUnknown, UiUnavailable};
    let now = crate::protocol::now_ms();
    if call.meta.deadline <= now {
        return Err(UiUnavailable);
    }
    let path = root.join(format!("calls-{id}.json"));
    let mut calls: BTreeMap<String, u64> = match fs::read(&path) {
        Ok(raw) => serde_json::from_slice(&raw).map_err(|_| UiUnavailable)?,
        Err(err) if err.kind() == io::ErrorKind::NotFound => BTreeMap::new(),
        Err(_) => return Err(UiUnavailable),
    };
    calls.retain(|_, expiry| *expiry > now);
    if calls.contains_key(&call.meta.key) {
        return Err(OutcomeUnknown);
    }
    if calls.len() >= 256 {
        return Err(UiUnavailable);
    }
    calls.insert(call.meta.key.clone(), call.meta.deadline);
    write_json(&path, &calls).map_err(|_| UiUnavailable)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    #[test]
    fn chat_result_and_gate_are_optional_and_round_trip() {
        let mut payload = json!({
            "conversationId": "chat",
            "machineId": "machine",
            "title": "Сборка",
            "state": "working",
            "updatedAt": 3,
            "unread": false,
            "online": true
        });
        let old_hub: DesktopChat = serde_json::from_value(payload.clone()).unwrap();
        assert!(old_hub.result.is_none());
        assert!(old_hub.question_id.is_empty());
        payload["provider"] = json!("codex");
        payload["model"] = json!("gpt-6.2-sol");
        payload["questionId"] = json!("q:fixture");
        payload["gate"] = json!({"id":"q:fixture", "items":[{"text":"Какой вариант?", "multi":false, "options":[{"id":"0","label":"Первый","scope":null}]}]});
        payload["result"] =
            json!({"answer":"Готово", "artifacts":[{"kind":"doc","title":"Отчёт","url":null}]});
        let chat: DesktopChat = serde_json::from_value(payload.clone()).unwrap();
        let exported = serde_json::to_value(chat).unwrap();
        assert_eq!(exported["provider"], payload["provider"]);
        assert_eq!(exported["model"], payload["model"]);
        assert_eq!(exported["questionId"], payload["questionId"]);
        assert_eq!(exported["result"], payload["result"]);
        assert_eq!(exported["gate"], payload["gate"]);
    }

    #[test]
    fn replay_is_refused_after_reloading_the_journal() {
        static ID: AtomicU64 = AtomicU64::new(0);
        let root = std::env::temp_dir().join(format!(
            "harnessly-agent-replay-{}-{}",
            std::process::id(),
            ID.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir_all(&root).unwrap();
        let deadline = crate::protocol::now_ms() + 30_000;
        let call = serde_json::from_value(json!({
            "name": "chrome_click",
            "arguments": {},
            "_meta": {"harnessly/conversationId": "chat", "harnessly/deadlineUnixMs": deadline,
                      "harnessly/idempotencyKey": format!("{deadline}:first")}
        }))
        .unwrap();
        assert_eq!(reserve_call(&root, "workspace-a", &call), Ok(()));
        assert_eq!(
            reserve_call(&root, "workspace-a", &call),
            Err(RefusalCode::OutcomeUnknown)
        );
        assert_eq!(reserve_call(&root, "workspace-b", &call), Ok(()));
        fs::remove_dir_all(&root).unwrap();
    }

    #[tokio::test]
    async fn display_reports_link_state_and_reconnect_handles_missing_workspace() {
        static ID: AtomicU64 = AtomicU64::new(0);
        let root = std::env::temp_dir().join(format!(
            "harnessly-agent-reconnect-{}-{}",
            std::process::id(),
            ID.fetch_add(1, Ordering::Relaxed)
        ));
        let registry = Registry::open(root.clone(), Handle::current()).unwrap();
        assert!(!registry.reconnect("00000000-0000-0000-0000-000000000000"));
        registry.reconnect_all();
        let view = registry.display();
        assert_eq!(view["paused"], false);
        assert_eq!(view["spaces"], json!([]));
        let _ = fs::remove_dir_all(&root);
    }
}
