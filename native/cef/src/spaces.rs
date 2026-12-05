use std::{
    fs::{self, File},
    io::{ErrorKind, Write},
    path::{Path, PathBuf},
};

use serde::{Deserialize, Serialize};
use url::Url;
use uuid::Uuid;

use crate::Result;

#[derive(Clone, Debug, Deserialize, Serialize)]
pub struct Sso {
    pub authorize: Url,
    pub exchange: Url,
    pub pkce: String,
}

#[derive(Clone, Debug, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Workspace {
    pub id: Uuid,
    pub name: String,
    pub url: Url,
    pub icon: Url,
    pub signed_in: bool,
    pub account_email: Option<String>,
    #[serde(skip_serializing)]
    pub(crate) workspace_page_opened: bool,
    #[serde(skip_serializing)]
    pub(crate) sso: Option<Sso>,
    #[serde(skip_serializing)]
    pub(crate) browser_profile: Uuid,
}

impl Workspace {
    pub(crate) fn workspace_page(&self) -> Url {
        let mut page = self.url.clone();
        page.set_path(&format!(
            "{}/agents/",
            self.url.path().trim_end_matches('/')
        ));
        page.set_query(None);
        page.set_fragment(None);
        page
    }

    pub fn start_url(&self) -> Url {
        if self.workspace_page_opened {
            self.workspace_page()
        } else {
            self.url.clone()
        }
    }
}

// Only the unprivileged display data reaches the page. Store the complete
// workspace separately so native endpoints and browser IDs survive restarts.
#[derive(Clone, Debug, Deserialize, Serialize)]
struct StoredWorkspace {
    id: Uuid,
    name: String,
    url: Url,
    icon: Url,
    signed_in: bool,
    #[serde(default)]
    account_email: Option<String>,
    #[serde(default)]
    workspace_page_opened: bool,
    sso: Option<Sso>,
    browser_profile: Uuid,
}

impl From<Workspace> for StoredWorkspace {
    fn from(value: Workspace) -> Self {
        Self {
            id: value.id,
            name: value.name,
            url: value.url,
            icon: value.icon,
            signed_in: value.signed_in,
            account_email: value.account_email,
            workspace_page_opened: value.workspace_page_opened,
            sso: value.sso,
            browser_profile: value.browser_profile,
        }
    }
}

impl From<&StoredWorkspace> for Workspace {
    fn from(value: &StoredWorkspace) -> Self {
        Self {
            id: value.id,
            name: value.name.clone(),
            url: value.url.clone(),
            icon: value.icon.clone(),
            signed_in: value.signed_in,
            account_email: value.account_email.clone(),
            workspace_page_opened: value.workspace_page_opened,
            sso: value.sso.clone(),
            browser_profile: value.browser_profile,
        }
    }
}

#[derive(Clone, Default, Deserialize, Serialize)]
struct Contents {
    active: Option<Uuid>,
    spaces: Vec<StoredWorkspace>,
    pending_wipe: Vec<Uuid>,
}

pub struct Registry {
    file: PathBuf,
    contents: Contents,
}

impl Registry {
    pub fn load(root: &Path) -> Result<Self> {
        fs::create_dir_all(root)?;
        let file = root.join("workspaces.json");
        let contents = match File::open(&file) {
            Ok(file) => serde_json::from_reader(file)?,
            Err(error) if error.kind() == ErrorKind::NotFound => Contents::default(),
            Err(error) => return Err(error.into()),
        };
        Ok(Self { file, contents })
    }

    pub fn active(&self) -> Option<Uuid> {
        self.contents.active
    }

    pub fn views(&self) -> Vec<Workspace> {
        self.contents.spaces.iter().map(Workspace::from).collect()
    }

    pub fn get(&self, id: Uuid) -> Result<Workspace> {
        self.contents
            .spaces
            .iter()
            .find(|space| space.id == id)
            .map(Workspace::from)
            .ok_or_else(|| "Workspace no longer exists".into())
    }

    pub fn add(&mut self, workspace: Workspace) -> Result<()> {
        self.update(|contents| contents.spaces.push(workspace.into()))
    }

    pub fn select(&mut self, id: Uuid) -> Result<()> {
        self.get(id)?;
        if self.contents.active == Some(id) {
            return Ok(());
        }
        self.update(|contents| contents.active = Some(id))
    }

    pub fn signed_in(&mut self, id: Uuid, account: Option<String>) -> Result<()> {
        self.get(id)?;
        self.update(|contents| {
            if let Some(space) = contents.spaces.iter_mut().find(|space| space.id == id) {
                space.signed_in = true;
                space.account_email = account;
            }
        })
    }

    pub fn remember_workspace_page(&mut self, id: Uuid, page: &Url) -> Result<()> {
        let workspace = self.get(id)?;
        let entry = workspace.workspace_page();
        if workspace.workspace_page_opened
            || page.origin() != entry.origin()
            || !page.path().starts_with(entry.path())
        {
            return Ok(());
        }
        self.update(|contents| {
            if let Some(space) = contents.spaces.iter_mut().find(|space| space.id == id) {
                space.workspace_page_opened = true;
            }
        })
    }

    pub fn remove(&mut self, id: Uuid) -> Result<()> {
        let workspace = self.get(id)?;
        self.update(|contents| {
            contents
                .pending_wipe
                .extend([id, workspace.browser_profile]);
            contents.spaces.retain(|other| other.id != id);
            if contents.active == Some(id) {
                contents.active = None;
            }
        })
    }

    /// The Chromium process can hold a request context after its last window
    /// closes. Retry recorded deletions before the next CEF initialization.
    pub fn wipe_closed_profiles(&mut self, cef_root: &Path) -> Result<()> {
        if self.contents.pending_wipe.is_empty() {
            return Ok(());
        }
        let mut done = Vec::new();
        for profile in &self.contents.pending_wipe {
            let directory = cef_root.join(format!("DataStore-{profile}"));
            match fs::remove_dir_all(directory) {
                Ok(()) => done.push(*profile),
                Err(error) if error.kind() == ErrorKind::NotFound => done.push(*profile),
                Err(error) => eprintln!("Could not erase CEF profile {profile}: {error}"),
            }
        }
        self.update(|contents| {
            contents
                .pending_wipe
                .retain(|profile| !done.contains(profile))
        })
    }

    fn update(&mut self, update: impl FnOnce(&mut Contents)) -> Result<()> {
        let mut next = self.contents.clone();
        update(&mut next);
        let mut temp =
            tempfile::NamedTempFile::new_in(self.file.parent().ok_or("Registry has no parent")?)?;
        serde_json::to_writer(&mut temp, &next)?;
        temp.flush()?;
        temp.as_file().sync_all()?;
        temp.persist(&self.file)?;
        self.contents = next;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn remembers_a_workspace_entry_after_opening_the_same_hubs_chat() {
        let root = tempfile::tempdir().unwrap();
        let id = Uuid::new_v4();
        let base: Url = "https://hub.example.com/team".parse().unwrap();
        fs::write(
            root.path().join("workspaces.json"),
            serde_json::to_vec(&serde_json::json!({
                "active": id,
                "pending_wipe": [],
                "spaces": [{
                    "id": id, "name": "Hub", "url": base, "icon": base,
                    "signed_in": true, "browser_profile": Uuid::new_v4(),
                }],
            }))
            .unwrap(),
        )
        .unwrap();
        let mut registry = Registry::load(root.path()).unwrap();
        assert_eq!(registry.get(id).unwrap().start_url(), base);
        for path in [
            "https://different.example.com/team/agents/",
            "https://hub.example.com/team/agents-old/",
        ] {
            registry
                .remember_workspace_page(id, &path.parse().unwrap())
                .unwrap();
            assert_eq!(registry.get(id).unwrap().start_url(), base);
        }
        registry
            .remember_workspace_page(
                id,
                &"https://hub.example.com/team/agents/c/chat?filter=recent"
                    .parse()
                    .unwrap(),
            )
            .unwrap();
        let stored = Registry::load(root.path()).unwrap().get(id).unwrap();
        assert_eq!(
            stored.start_url().as_str(),
            "https://hub.example.com/team/agents/"
        );
        assert_eq!(stored.url, base);
    }

    #[test]
    fn erasing_one_space_keeps_the_other_profile_on_the_same_hub() {
        let root = tempfile::tempdir().unwrap();
        let cache = root.path().join("cef");
        let mut registry = Registry::load(root.path()).unwrap();
        let url: Url = "https://hub.example.com".parse().unwrap();
        let workspace = || Workspace {
            id: Uuid::new_v4(),
            browser_profile: Uuid::new_v4(),
            name: "Hub".into(),
            icon: url.clone(),
            url: url.clone(),
            signed_in: false,
            account_email: None,
            workspace_page_opened: false,
            sso: None,
        };
        let (a, b) = (workspace(), workspace());
        let profile = |id| cache.join(format!("DataStore-{id}"));
        for id in [a.id, a.browser_profile, b.id, b.browser_profile] {
            fs::create_dir_all(profile(id)).unwrap();
        }
        registry.add(a.clone()).unwrap();
        registry.add(b.clone()).unwrap();
        registry
            .signed_in(a.id, Some("alice@example.org".into()))
            .unwrap();
        registry
            .signed_in(b.id, Some("bob@example.org".into()))
            .unwrap();
        registry.select(a.id).unwrap();
        registry.remove(a.id).unwrap();
        drop(registry);
        let mut registry = Registry::load(root.path()).unwrap();
        registry.wipe_closed_profiles(&cache).unwrap();
        assert_eq!(registry.active(), None);
        assert!(registry.get(a.id).is_err());
        assert_eq!(registry.get(b.id).unwrap().url, url);
        assert_eq!(
            registry.get(b.id).unwrap().account_email.as_deref(),
            Some("bob@example.org")
        );
        assert!(!profile(a.id).exists());
        assert!(!profile(a.browser_profile).exists());
        assert!(profile(b.id).is_dir());
        assert!(profile(b.browser_profile).is_dir());
    }
}
