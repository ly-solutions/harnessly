use super::*;
use std::path::Component;

const REQUEST_TTL_MS: u64 = 10 * 60 * 1000;
const MAX_REQUESTS: usize = 96;
const MAX_WORKSPACE_REQUESTS: usize = 12;

#[derive(Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct Pending {
    request_id: String,
    workspace_id: String,
    kind: Group,
    tool: String,
    target: String,
    reason: &'static str,
    agent: RequestAgent,
    started_at: u64,
    expires_at: u64,
    #[serde(skip)]
    denied: bool,
}

#[derive(Clone, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
struct RequestAgent {
    machine_id: String,
    conversation_id: String,
}

pub(crate) fn file_path(args: &serde_json::Map<String, Value>) -> Option<PathBuf> {
    let path = Path::new(args.get("path")?.as_str()?);
    if !path.is_absolute()
        || path.as_os_str().len() >= 4096
        || path.components().any(|c| matches!(c, Component::ParentDir))
        || path.as_os_str().as_encoded_bytes().contains(&0)
    {
        return None;
    }
    Some(path.components().collect())
}

pub(super) fn verified_root(path: &Path) -> bool {
    path.is_absolute() && path.is_dir() && path.canonicalize().is_ok_and(|real| real == path)
}

impl Pending {
    pub(super) fn workspace_id(&self) -> &str {
        &self.workspace_id
    }
}

impl Registry {
    pub fn asking(&self, id: &str) -> Vec<Group> {
        let state = self.state.lock().unwrap();
        if state.paused || !state.links.contains_key(id) {
            return Vec::new();
        }
        state
            .entries
            .get(id)
            .map(|w| w.ask.iter().copied().collect())
            .unwrap_or_default()
    }

    pub(crate) fn queue_permission(
        &self,
        id: &str,
        kind: Group,
        call: &ToolCall,
    ) -> Option<Pending> {
        let mut state = self.state.lock().unwrap();
        let entry = state.entries.get(id)?;
        if state.paused
            || !entry.ask.contains(&kind)
            || (kind != Group::Files
                && (kind.granted(&entry.grants)
                    || state.active.as_deref().is_some_and(|active| active != id)))
        {
            return None;
        }
        let target = match kind {
            Group::Files => {
                let path = file_path(&call.arguments)?;
                if entry.grants.files.iter().any(|root| path.starts_with(root)) {
                    return None;
                }
                let folder = if call.name == "files_list" {
                    &path
                } else {
                    path.parent()?
                };
                if folder == Path::new("/") {
                    return None;
                }
                folder.to_str()?.to_owned()
            }
            Group::Computer => call
                .arguments
                .get("app")
                .and_then(Value::as_str)
                .filter(|value| {
                    !value.is_empty() && value.len() <= 150 && !value.chars().any(char::is_control)
                })
                .unwrap_or("Mac")
                .to_owned(),
            Group::Browser => call
                .arguments
                .get("url")
                .and_then(Value::as_str)
                .and_then(|value| Url::parse(value).ok())
                .filter(|url| matches!(url.scheme(), "http" | "https"))
                .map(|url| url.origin().ascii_serialization())
                .unwrap_or_else(|| "Браузер панели".into()),
        };
        let reason = match call.name.as_str() {
            "files_list" => "Просмотреть список файлов в папке",
            "files_read" => "Прочитать файл в папке",
            "files_write" => "Записать файл в папке",
            _ if kind == Group::Computer => "Использовать экран или ввод на Mac",
            _ => "Использовать браузер панели",
        };
        let agent = RequestAgent {
            machine_id: call.meta.machine_id.clone(),
            conversation_id: call.meta.conversation.clone(),
        };
        let now = crate::protocol::now_ms();
        state.requests.retain(|p| p.expires_at > now);
        if let Some(old) = state.requests.iter().find(|p| {
            p.workspace_id == id
                && p.kind == kind
                && p.target == target
                && p.agent == agent
                && p.tool == call.name
        }) {
            return (!old.denied).then(|| old.clone());
        }
        if state.requests.len() >= MAX_REQUESTS
            || state
                .requests
                .iter()
                .filter(|p| p.workspace_id == id)
                .count()
                >= MAX_WORKSPACE_REQUESTS
        {
            return None;
        }
        let pending = Pending {
            request_id: Uuid::from_bytes(device_link::new_seed().ok()?[..16].try_into().ok()?)
                .to_string(),
            workspace_id: id.into(),
            kind,
            tool: call.name.clone(),
            target,
            reason,
            agent,
            started_at: now,
            expires_at: now.saturating_add(REQUEST_TTL_MS),
            denied: false,
        };
        state.requests.push(pending.clone());
        self.announce_local_change();
        Some(pending)
    }

    pub(super) fn active_requests(state: &State, workspace: Option<&str>) -> Vec<Pending> {
        let now = crate::protocol::now_ms();
        state
            .requests
            .iter()
            .filter(|p| {
                !p.denied && p.expires_at > now && workspace.is_none_or(|id| p.workspace_id == id)
            })
            .cloned()
            .collect()
    }

    pub fn permission_requests(&self, id: &str) -> Vec<Pending> {
        Self::active_requests(&self.state.lock().unwrap(), Some(id))
    }

    pub fn access_list(&self, id: &str) -> Result<Value, RefusalCode> {
        let state = self.state.lock().unwrap();
        let entry = state.entries.get(id).ok_or(RefusalCode::TargetClosed)?;
        let mode = |group| {
            if entry.ask.contains(&group) {
                "ask"
            } else {
                "off"
            }
        };
        Ok(json!({
            "policy": {"files": mode(Group::Files), "computerUse": mode(Group::Computer), "browser": mode(Group::Browser)},
            "requests": Self::active_requests(&state, Some(id)), "folders": entry.grants.files
        }))
    }

    pub fn configure_access(&self, id: &str, kind: Group, ask: bool) -> Result<(), RefusalCode> {
        let mut state = self.state.lock().unwrap();
        let mut entries = state.entries.clone();
        let entry = entries.get_mut(id).ok_or(RefusalCode::TargetClosed)?;
        if ask {
            entry.ask.insert(kind);
        } else {
            entry.ask.remove(&kind);
        }
        self.persist(&mut state, entries)
            .map_err(|_| RefusalCode::UiUnavailable)?;
        if !ask {
            state
                .requests
                .retain(|p| p.workspace_id != id || p.kind != kind);
        }
        if let Some((_, link)) = state.links.get(id) {
            link.announce_mcp_tools();
        }
        Ok(())
    }

    pub fn decide_access(
        &self,
        id: &str,
        request_id: &str,
        allow: bool,
    ) -> Result<Value, RefusalCode> {
        let mut state = self.state.lock().unwrap();
        if state.paused {
            return Err(RefusalCode::UiUnavailable);
        }
        let now = crate::protocol::now_ms();
        let index = state
            .requests
            .iter()
            .position(|p| {
                p.workspace_id == id
                    && p.request_id == request_id
                    && !p.denied
                    && p.expires_at > now
            })
            .ok_or(RefusalCode::TargetClosed)?;
        let request = state.requests[index].clone();
        if allow {
            let folders = if request.kind == Group::Files {
                if !verified_root(Path::new(&request.target)) {
                    return Err(RefusalCode::InvalidRequest);
                }
                vec![request.target]
            } else {
                Vec::new()
            };
            self.set_grant(&mut state, id, request.kind, true, folders)
                .map_err(|_| RefusalCode::UiUnavailable)?;
            state.requests.remove(index);
        } else {
            state.requests[index].denied = true;
        }
        self.announce_local_change();
        Ok(json!({"state": if allow {"allowed"} else {"denied"}}))
    }
}

impl Registry {
    pub fn access_command(&self, id: &str, payload: &Value) -> Result<Value, RefusalCode> {
        use RefusalCode::InvalidRequest;
        match payload["action"].as_str() {
            Some("list") => self.access_list(id),
            Some("configure") => {
                let kind =
                    serde_json::from_value(payload["kind"].clone()).map_err(|_| InvalidRequest)?;
                let ask = match payload["mode"].as_str() {
                    Some("ask") => true,
                    Some("off") => false,
                    _ => return Err(InvalidRequest),
                };
                self.configure_access(id, kind, ask)?;
                self.access_list(id)
            }
            Some("decide") => {
                let request = payload["requestId"].as_str().ok_or(InvalidRequest)?;
                let allow = match payload["decision"].as_str() {
                    Some("allow") => true,
                    Some("deny") => false,
                    _ => return Err(InvalidRequest),
                };
                self.decide_access(id, request, allow)
            }
            Some("repositories") => self.repositories(id),
            Some("grantCandidates") => {
                let ids = payload["candidateIds"]
                    .as_array()
                    .filter(|ids| !ids.is_empty() && ids.len() <= 32)
                    .ok_or(InvalidRequest)?;
                let candidates = candidates(id);
                let mut roots = Vec::new();
                for requested in ids {
                    let token = requested.as_str().ok_or(InvalidRequest)?;
                    let (path, _) = candidates
                        .iter()
                        .find(|(_, candidate)| candidate == token)
                        .ok_or(InvalidRequest)?;
                    if !verified_root(path) {
                        return Err(InvalidRequest);
                    }
                    roots.push(path.to_str().ok_or(InvalidRequest)?.to_owned());
                }
                self.local_grant(id, Group::Files, true, roots.clone())
                    .map_err(|_| RefusalCode::UiUnavailable)?;
                self.remember_folders(id, &roots);
                self.repositories(id)
            }
            _ => Err(InvalidRequest),
        }
    }

    fn repositories(&self, id: &str) -> Result<Value, RefusalCode> {
        let roots = {
            let state = self.state.lock().unwrap();
            state
                .entries
                .get(id)
                .ok_or(RefusalCode::TargetClosed)?
                .grants
                .files
                .clone()
        };
        let proposals = candidates(id)
            .into_iter()
            .filter(|(path, _)| !roots.iter().any(|root| path.starts_with(root)))
            .map(|(path, id)| {
                let name = path
                    .file_name()
                    .and_then(|name| name.to_str())
                    .unwrap_or_default();
                let protected = matches!(
                    name,
                    "Desktop"
                        | "Documents"
                        | "Downloads"
                        | "Library"
                        | "Movies"
                        | "Music"
                        | "Pictures"
                );
                let is_repository = !protected && crate::files::has_git_marker(&path);
                json!({"id": id, "path": path, "name": name, "isRepository": is_repository})
            })
            .collect::<Vec<_>>();
        let mut repositories = BTreeSet::new();
        let mut directories = std::collections::VecDeque::from_iter(
            roots.iter().map(|root| (PathBuf::from(root), 0)),
        );
        for _ in 0..160 {
            let Some((path, level)) = directories.pop_front() else {
                break;
            };
            let Ok(list) = crate::files::list_folder(&path) else {
                continue;
            };
            let Some(entries) = list["entries"].as_array() else {
                continue;
            };
            if entries.iter().any(|entry| entry["name"] == ".git") {
                repositories.insert(path);
            } else if level < 3 {
                let remaining = 160usize.saturating_sub(directories.len());
                directories.extend(
                    entries
                        .iter()
                        .filter_map(|entry| {
                            let name = entry["name"].as_str()?;
                            (entry["dir"] == true
                                && !name.starts_with('.')
                                && name != "node_modules")
                                .then(|| (path.join(name), level + 1))
                        })
                        .take(remaining),
                );
            }
        }
        Ok(json!({
            "repositories": repositories.into_iter().map(|path| json!({"path": path, "name": path.file_name()})).collect::<Vec<_>>(),
            "candidates": proposals,
        }))
    }

    pub fn remember_folders(&self, id: &str, roots: &[String]) {
        #[cfg(all(target_os = "macos", not(test)))]
        {
            for root in roots {
                {
                    let state = self.state.lock().unwrap();
                    if !state.entries.get(id).is_some_and(|entry| {
                        entry.grants.files.contains(root) && !entry.bookmarks.contains_key(root)
                    }) {
                        continue;
                    }
                }
                let Some(bookmark) = crate::mac::create_folder_bookmark(root) else {
                    continue;
                };
                if crate::mac::resolve_folder_bookmark(&bookmark).as_deref() != Some(root.as_str())
                    || !verified_root(Path::new(root))
                {
                    continue;
                }
                let mut state = self.state.lock().unwrap();
                let mut entries = state.entries.clone();
                if let Some(entry) = entries
                    .get_mut(id)
                    .filter(|entry| entry.grants.files.contains(root))
                {
                    entry.bookmarks.insert(root.clone(), bookmark);
                    let _ = self.persist(&mut state, entries);
                }
            }
        }
        #[cfg(not(all(target_os = "macos", not(test))))]
        let _ = (id, roots);
    }

    pub fn remember_file_root(&self, id: &str, path: Option<PathBuf>, grants: &Grants) {
        if let Some(path) = path {
            if let Some(root) = grants
                .files
                .iter()
                .filter(|root| path.starts_with(root))
                .max_by_key(|root| Path::new(root).components().count())
            {
                self.remember_folders(id, std::slice::from_ref(root));
            }
        }
    }

    pub(super) fn restore_bookmarks(entries: &mut BTreeMap<String, Workspace>) {
        #[cfg(all(target_os = "macos", not(test)))]
        for entry in entries.values_mut() {
            let previous = std::mem::take(&mut entry.bookmarks);
            entry.grants.files.retain_mut(|folder| {
                let Some(bookmark) = previous.get(folder) else {
                    return true;
                };
                let Some(resolved) = crate::mac::resolve_folder_bookmark(bookmark) else {
                    return false;
                };
                if !verified_root(Path::new(&resolved)) {
                    return false;
                }
                *folder = resolved.clone();
                entry.bookmarks.insert(resolved, bookmark.clone());
                true
            });
        }
        #[cfg(not(all(target_os = "macos", not(test))))]
        let _ = entries;
    }
}

fn candidates(workspace: &str) -> Vec<(PathBuf, String)> {
    use std::os::unix::fs::MetadataExt;

    let Some(home) = std::env::var_os("HOME") else {
        return Vec::new();
    };
    let Ok(entries) = fs::read_dir(home) else {
        return Vec::new();
    };
    let mut result = Vec::new();
    for entry in entries.take(512).filter_map(Result::ok) {
        let name = entry.file_name();
        let Some(name) = name.to_str() else { continue };
        if name.starts_with('.') {
            continue;
        }
        let Ok(meta) = entry.metadata() else { continue };
        if !meta.is_dir() {
            continue;
        }
        let digest = ring::digest::digest(
            &ring::digest::SHA256,
            format!("{workspace}\n{name}\n{}:{}", meta.dev(), meta.ino()).as_bytes(),
        );
        result.push((entry.path(), device_link::b64_url(digest.as_ref())));
    }
    result.sort();
    result
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn scoped_requests_dedupe_deny_approve_and_expire() {
        let root =
            std::env::temp_dir().join(device_link::b64_url(&device_link::new_seed().unwrap()));
        let registry = Registry::open(root.clone(), Handle::current()).unwrap();
        let workspace = "11111111-1111-4111-8111-111111111111";
        let other = "22222222-2222-4222-8222-222222222222";
        for id in [workspace, other] {
            registry
                .state
                .lock()
                .unwrap()
                .entries
                .insert(id.into(), Workspace::default());
        }
        let folder = root.canonicalize().unwrap().join("approved");
        fs::create_dir(&folder).unwrap();
        let call = |path: &Path| {
            serde_json::from_value::<ToolCall>(json!({
                "name": "files_read",
                "arguments": {"path": path.join("data.txt"), "text": "never include this"},
                "_meta": {"harnessly/conversationId":"c", "harnessly/machineId":"m",
                          "harnessly/deadlineUnixMs":0, "harnessly/idempotencyKey":"0:k"},
            }))
            .unwrap()
        };
        for id in [workspace, other] {
            assert_eq!(
                registry.access_list(id).unwrap()["policy"],
                json!({"files":"ask","computerUse":"ask","browser":"ask"})
            );
        }
        registry
            .configure_access(workspace, Group::Files, false)
            .unwrap();
        assert!(registry
            .queue_permission(workspace, Group::Files, &call(&folder))
            .is_none());
        let config = json!({"action":"configure","kind":"files","mode":"ask"});
        assert_eq!(
            registry.access_command(workspace, &config).unwrap()["policy"]["files"],
            "ask"
        );
        let p = registry
            .queue_permission(workspace, Group::Files, &call(&folder))
            .unwrap();
        assert_eq!(
            registry
                .queue_permission(workspace, Group::Files, &call(&folder))
                .unwrap()
                .request_id,
            p.request_id
        );
        assert!(!serde_json::to_string(&p)
            .unwrap()
            .contains("never include this"));
        assert_eq!(
            registry.decide_access(other, &p.request_id, true),
            Err(RefusalCode::TargetClosed)
        );
        assert_eq!(
            registry
                .decide_access(workspace, &p.request_id, true)
                .unwrap()["state"],
            "allowed"
        );
        assert_eq!(
            registry.decide_access(workspace, &p.request_id, false),
            Err(RefusalCode::TargetClosed)
        );
        assert_eq!(
            registry.access_list(workspace).unwrap()["folders"],
            json!([folder])
        );
        let p = registry
            .queue_permission(workspace, Group::Files, &call(&root))
            .unwrap();
        assert_eq!(
            registry
                .decide_access(workspace, &p.request_id, false)
                .unwrap()["state"],
            "denied"
        );
        assert!(registry
            .queue_permission(workspace, Group::Files, &call(&root))
            .is_none());
        let p = registry
            .queue_permission(workspace, Group::Files, &call(&root.join("missing")))
            .unwrap();
        registry
            .state
            .lock()
            .unwrap()
            .requests
            .iter_mut()
            .find(|r| r.request_id == p.request_id)
            .unwrap()
            .expires_at = 0;
        assert_eq!(
            registry.decide_access(workspace, &p.request_id, true),
            Err(RefusalCode::TargetClosed)
        );
        registry.pause(true);
        assert!(registry.permission_requests(workspace).is_empty());
        for kind in [Group::Files, Group::Computer, Group::Browser] {
            registry.configure_access(workspace, kind, false).unwrap();
        }
        let reopened = Registry::open(root.clone(), Handle::current()).unwrap();
        assert_eq!(
            reopened.access_list(workspace).unwrap()["policy"],
            json!({"files":"off","computerUse":"off","browser":"off"})
        );
        let legacy: Workspace =
            serde_json::from_value(json!({"origin":"https://example.com","device":null})).unwrap();
        assert_eq!(legacy.ask, default_ask_policy());
        fs::remove_dir_all(root).unwrap();
    }
}

#[cfg(test)]
mod retry_tests {
    use super::*;

    #[tokio::test]
    async fn approving_does_not_authorize_the_original_idempotency_key() {
        let root =
            std::env::temp_dir().join(device_link::b64_url(&device_link::new_seed().unwrap()));
        let registry = Registry::open(root.clone(), Handle::current()).unwrap();
        let id = "11111111-1111-4111-8111-111111111111";
        let shared = Shared::new(Grants::default(), Box::new(|_| {}), Box::new(|| {}));
        let (link, _task) = device_link::start(
            Identity {
                id: "dv_replay".into(),
                hub: "https://example.com".into(),
                seed: [0; 32],
                shell_version: "test".into(),
            },
            shared.clone(),
        );
        {
            let mut state = registry.state.lock().unwrap();
            state.entries.insert(id.into(), Workspace::default());
            state.links.insert(id.into(), (link, shared));
        }
        let deadline = crate::protocol::now_ms() + 30_000;
        let mut call: ToolCall = serde_json::from_value(json!({
            "name": "chrome_click",
            "arguments": {"id":"button"},
            "_meta": {"harnessly/conversationId":"c", "harnessly/machineId":"m",
                      "harnessly/deadlineUnixMs":deadline, "harnessly/idempotencyKey":format!("{deadline}:first")},
        })).unwrap();
        assert!(matches!(
            registry.authorize(id, Group::Browser, &call),
            Err(RefusalCode::NeedsPermission)
        ));
        let pending = registry
            .queue_permission(id, Group::Browser, &call)
            .unwrap();
        registry
            .decide_access(id, &pending.request_id, true)
            .unwrap();
        assert!(matches!(
            registry.authorize(id, Group::Browser, &call),
            Err(RefusalCode::OutcomeUnknown)
        ));
        call.meta.key = format!("{deadline}:next");
        assert!(registry.authorize(id, Group::Browser, &call).is_ok());
        fs::remove_dir_all(root).unwrap();
    }
}
