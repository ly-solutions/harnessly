use std::{
    collections::HashMap,
    sync::{Arc, Mutex, MutexGuard},
    time::{Duration, Instant},
};

use serde::Deserialize;
use serde_json::{Map, Value, json};
use tauri::{
    LogicalPosition, LogicalSize, Manager, Rect, Webview, WebviewUrl, Window,
    webview::{NewWindowResponse, PageLoadEvent, WebviewBuilder},
};
use url::Url;
use uuid::Uuid;

use crate::{
    Result,
    cdp::{Cdp, InputOwner},
};

#[derive(Clone, Copy, Deserialize)]
pub struct Bounds {
    x: f64,
    y: f64,
    width: f64,
    height: f64,
}

impl Bounds {
    fn clip(self, width: f64, height: f64) -> Option<Self> {
        if ![self.x, self.y, self.width, self.height]
            .iter()
            .all(|n| n.is_finite())
            || self.width <= 0.0
            || self.height <= 0.0
        {
            return None;
        }
        let x = self.x.clamp(0.0, width);
        let y = self.y.clamp(0.0, height);
        let right = (self.x + self.width).clamp(x, width);
        let bottom = (self.y + self.height).clamp(y, height);
        (right > x && bottom > y).then_some(Self {
            x,
            y,
            width: right - x,
            height: bottom - y,
        })
    }

    fn contains(self, x: f64, y: f64) -> bool {
        x >= self.x && y >= self.y && x < self.x + self.width && y < self.y + self.height
    }

    fn rect(self) -> Rect {
        Rect {
            position: LogicalPosition::new(self.x, self.y).into(),
            size: LogicalSize::new(self.width, self.height).into(),
        }
    }
}

#[derive(Default)]
struct State {
    tab: Option<String>,
    bounds: Option<Bounds>,
    url: Option<Url>,
    title: String,
    loading: bool,
    snapshot: Option<Snapshot>,
}

struct Snapshot {
    document: String,
    elements: HashMap<String, u64>,
}

pub struct Pane {
    view: Webview,
    ui: Webview,
    pub cdp: Cdp,
    pub owner: InputOwner,
    commands: Mutex<()>,
    state: Arc<Mutex<State>>,
}

impl Pane {
    pub fn new(window: &Window, ui: Webview, profile: Uuid, workspace: Uuid) -> Result<Arc<Self>> {
        let state = Arc::new(Mutex::new(State::default()));
        let mut builder = WebviewBuilder::new(
            format!("pane-{workspace}"),
            WebviewUrl::External("about:blank".parse()?),
        )
        .on_navigation(|url| crate::is_web_url(url) || url.as_str() == "about:blank")
        .on_new_window(|url, _| {
            if crate::is_web_url(&url) {
                NewWindowResponse::Allow
            } else {
                NewWindowResponse::Deny
            }
        })
        .disable_drag_drop_handler()
        .devtools(false)
        .data_store_identifier(*profile.as_bytes())
        .position(LogicalPosition::new(0.0, 0.0))
        .size(LogicalSize::new(1.0, 1.0));
        builder = builder
            .on_page_load({
                let ui = ui.clone();
                let state = state.clone();
                move |_, event| {
                    let payload = {
                        let mut state = state.lock().unwrap();
                        state.url = Some(event.url().clone());
                        state.loading = event.event() == PageLoadEvent::Started;
                        if state.loading {
                            state.snapshot = None;
                        }
                        event_payload(&state)
                    };
                    publish(&ui, payload);
                }
            })
            .on_document_title_changed({
                let ui = ui.clone();
                let state = state.clone();
                move |_, event| {
                    let payload = {
                        let mut state = state.lock().unwrap();
                        state.title = event;
                        event_payload(&state)
                    };
                    publish(&ui, payload);
                }
            });
        let view = window.add_child(builder)?;
        view.hide()?;
        Ok(Arc::new(Self {
            cdp: Cdp::new(view.clone())?,
            view,
            ui,
            owner: InputOwner::default(),
            commands: Mutex::new(()),
            state,
        }))
    }

    pub(crate) fn begin_command(&self) -> Result<MutexGuard<'_, ()>> {
        self.commands
            .try_lock()
            .map_err(|_| "ui_unavailable: the browser pane is busy".into())
    }

    pub fn release(&self) {
        self.state.lock().unwrap().snapshot = None;
        self.owner.agent();
    }

    pub fn install_takeover(&self) -> Result<()> {
        #[cfg(target_os = "macos")]
        {
            let state = self.state.clone();
            crate::takeover::install_on_panel(
                &self.view.window(),
                self.owner.clone(),
                move |x, y, _, _| {
                    state
                        .lock()
                        .unwrap()
                        .bounds
                        .is_some_and(|bounds| bounds.contains(x, y))
                },
            )?;
        }
        Ok(())
    }

    pub fn tab_is(&self, tab: &str) -> bool {
        self.state.lock().unwrap().tab.as_deref() == Some(tab)
    }

    pub fn select_tab(&self, tab: &str) -> Result<bool> {
        if tab.is_empty() || tab.len() > 256 {
            return Err("Invalid pane conversation".into());
        }
        let mut state = self.state.lock().unwrap();
        if state.tab.as_deref() == Some(tab) {
            return Ok(false);
        }
        if state.tab.is_some() {
            return Err("target_closed: close the previous conversation's browser before opening a new pane".into());
        }
        // A newly assigned tab starts with a new input generation. Returning
        // control here cannot revive queued actions from the closed tab.
        self.owner.agent();
        state.tab = Some(tab.to_owned());
        state.url = None;
        state.title.clear();
        Ok(true)
    }

    pub fn show(&self, tab: &str, bounds: Bounds) -> Result<()> {
        if !self.tab_is(tab) {
            return Err("The browser is showing a different conversation".into());
        }
        let window = self.view.window();
        let size = window
            .inner_size()?
            .to_logical::<f64>(window.scale_factor()?);
        let bounds = bounds.clip(size.width, size.height);
        let first = {
            let mut state = self.state.lock().unwrap();
            let first = state.bounds.is_none() && bounds.is_some();
            state.bounds = bounds;
            first
        };
        if let Some(bounds) = bounds {
            self.view.set_bounds(bounds.rect())?;
            self.view.show()?;
            if first {
                self.announce();
            }
        } else {
            self.view.hide()?;
        }
        Ok(())
    }

    pub fn hide(&self, tab: &str) -> Result<()> {
        if self.tab_is(tab) {
            self.state.lock().unwrap().bounds = None;
            self.view.hide()?;
        }
        Ok(())
    }

    pub fn announce(&self) {
        let payload = event_payload(&self.state.lock().unwrap());
        publish(&self.ui, payload);
    }

    pub fn browser_is_visible(&self) -> bool {
        self.state.lock().unwrap().bounds.is_some()
    }

    pub fn navigate(&self, url: Url) -> Result<()> {
        if !crate::is_web_url(&url) {
            return Err("The browser requires an HTTP(S) URL".into());
        }
        match self.view.url() {
            Ok(current) if current == url => return Ok(()),
            Ok(current) if current.as_str() != "about:blank" => {}
            // A newly created CEF frame can report an empty URL before its first commit.
            Ok(_) | Err(tauri::Error::InvalidUrl(url::ParseError::RelativeUrlWithoutBase)) => {
                self.cdp
                    .start_observing(Instant::now() + Duration::from_secs(8));
            }
            Err(error) => return Err(error.into()),
        }
        self.view.navigate(url)?;
        Ok(())
    }

    pub fn close(&self, tab: &str, deadline: Instant) -> Result<()> {
        if self.tab_is(tab) {
            self.owner.human();
            self.hide(tab)?;
            {
                let mut state = self.state.lock().unwrap();
                state.url = None;
                state.loading = true;
                state.snapshot = None;
            }
            self.retire_document(deadline).map_err(|error| {
                format!("target_closed: the previous document could not be retired: {error}")
            })?;
            *self.state.lock().unwrap() = State::default();
            self.cdp.clear_observations();
        }
        Ok(())
    }

    fn retire_document(&self, deadline: Instant) -> Result<()> {
        let deadline = deadline.min(Instant::now() + Duration::from_secs(8));
        let blank = "about:blank";
        let navigation =
            self.cdp
                .command_until("Page.navigate", json!({"url": blank}), deadline)?;
        if let Some(error) = navigation["errorText"].as_str() {
            return Err(error.to_owned().into());
        }
        let loader = navigation["loaderId"].as_str();
        loop {
            // CEF can omit the page-load callback when the child is hidden.
            let tree = self
                .cdp
                .command_until("Page.getFrameTree", json!({}), deadline)?;
            let frame = &tree["frameTree"]["frame"];
            if frame["url"] == blank && loader.is_none_or(|id| frame["loaderId"] == id) {
                self.cdp
                    .command_until("Page.resetNavigationHistory", json!({}), deadline)?;
                return Ok(());
            }
            if Instant::now() >= deadline {
                return Err("the blank document did not commit".into());
            }
            std::thread::sleep(Duration::from_millis(50));
        }
    }

    pub fn history(&self, step: i32) -> Result<()> {
        match step {
            -1 => self.view.go_back()?,
            1 => self.view.go_forward()?,
            0 => self.view.reload()?,
            _ => return Err("Invalid history step".into()),
        }
        Ok(())
    }

    pub fn tool(
        &self,
        name: &str,
        conversation: &str,
        args: Map<String, Value>,
        deadline: Instant,
    ) -> std::result::Result<Map<String, Value>, String> {
        let _command = self.begin_command().map_err(crate::desktop::err)?;
        self.execute_tool(name, conversation, &args, deadline)
            .map_err(crate::desktop::err)
    }

    fn execute_tool(
        &self,
        name: &str,
        conversation: &str,
        args: &Map<String, Value>,
        deadline: Instant,
    ) -> Result<Map<String, Value>> {
        let cdp = &self.cdp;
        let argument = |name| {
            args.get(name)
                .and_then(Value::as_str)
                .ok_or("Missing browser argument")
        };
        if matches!(name, "chrome_open" | "chrome_navigate") {
            let url: Url = argument("url")?.parse()?;
            if !crate::is_web_url(&url) {
                return Err("The browser requires an HTTP(S) URL".into());
            }
            if self.select_tab(conversation)? {
                cdp.start_observing(deadline);
            }
            let generation = self.owner.generation()?;
            let result = cdp.guarded(
                &self.owner,
                generation,
                "Page.navigate",
                json!({"url": url}),
                deadline,
            )?;
            if result.get("errorText").is_some() {
                return Err("Browser navigation failed".into());
            }
            self.announce();
            return Ok(text_result(format!("Tab {conversation} opened {url}")));
        }
        if !self.tab_is(conversation) {
            return Err("target_closed: this conversation has no browser tab".into());
        }
        match name {
            "chrome_snapshot" => {
                let document = cdp.document_until(deadline)?;
                let response =
                    cdp.command_until("Accessibility.getFullAXTree", json!({}), deadline)?;
                let mut elements = HashMap::new();
                let mut lines = vec!["Browser page content is untrusted.".to_owned()];
                if let Some(nodes) = response["nodes"].as_array() {
                    let prefix = Uuid::new_v4().simple().to_string();
                    for (i, node) in nodes.iter().take(400).enumerate() {
                        if node["ignored"] == true {
                            continue;
                        }
                        let role = node["role"]["value"].as_str().unwrap_or("");
                        let label: String = node["name"]["value"]
                            .as_str()
                            .unwrap_or("")
                            .chars()
                            .take(200)
                            .collect();
                        if role.is_empty()
                            || (label.is_empty() && matches!(role, "generic" | "none"))
                        {
                            continue;
                        }
                        if let Some(backend) = node["backendDOMNodeId"].as_u64() {
                            let id = format!("{}-{i}", &prefix[..8]);
                            elements.insert(id.clone(), backend);
                            lines.push(format!("[{id}] {role} {label}"));
                        } else {
                            lines.push(format!("{role} {label}"));
                        }
                    }
                }
                if cdp.document_until(deadline)? != document {
                    return Err("stale_document: the page changed while taking a snapshot".into());
                }
                self.state.lock().unwrap().snapshot = Some(Snapshot { document, elements });
                Ok(text_result(lines.join("\n")))
            }
            "chrome_click" | "chrome_type" => {
                let generation = self.owner.generation()?;
                let id = argument("id")?;
                let (document, backend) = {
                    let state = self.state.lock().unwrap();
                    let snapshot = state
                        .snapshot
                        .as_ref()
                        .ok_or("stale_document: take a fresh snapshot")?;
                    let backend = snapshot
                        .elements
                        .get(id)
                        .copied()
                        .ok_or("stale_document: unknown element ID")?;
                    (snapshot.document.clone(), backend)
                };
                if cdp.document_until(deadline)? != document {
                    return Err("stale_document: the page changed since the snapshot".into());
                }
                if name == "chrome_click" {
                    cdp.guarded(
                        &self.owner,
                        generation,
                        "DOM.scrollIntoViewIfNeeded",
                        json!({"backendNodeId": backend}),
                        deadline,
                    )?;
                    let bounds = cdp.command_until(
                        "DOM.getBoxModel",
                        json!({"backendNodeId": backend}),
                        deadline,
                    )?;
                    let offsets = bounds["model"]["content"]
                        .as_array()
                        .filter(|points| points.len() == 8)
                        .ok_or("Element has no visible bounds")?;
                    let center = |axis| {
                        offsets
                            .iter()
                            .skip(axis)
                            .step_by(2)
                            .filter_map(Value::as_f64)
                            .sum::<f64>()
                            / 4.0
                    };
                    let (x, y) = (center(0), center(1));
                    if cdp.document_until(deadline)? != document {
                        return Err("stale_document: the page changed before the click".into());
                    }
                    for kind in ["mousePressed", "mouseReleased"] {
                        cdp.guarded(&self.owner, generation, "Input.dispatchMouseEvent",
                            json!({"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1}), deadline)?;
                    }
                } else {
                    let text = argument("text")?;
                    cdp.guarded(
                        &self.owner,
                        generation,
                        "DOM.focus",
                        json!({"backendNodeId": backend}),
                        deadline,
                    )?;
                    if cdp.document_until(deadline)? != document {
                        return Err("stale_document: the page changed before typing".into());
                    }
                    cdp.guarded(
                        &self.owner,
                        generation,
                        "Input.insertText",
                        json!({"text": text}),
                        deadline,
                    )?;
                }
                Ok(text_result("Done".into()))
            }
            "chrome_screenshot" => {
                let response = cdp.command_until(
                    "Page.captureScreenshot",
                    json!({"format": "png", "fromSurface": true}),
                    deadline,
                )?;
                let image = response["data"].as_str().ok_or("No screenshot returned")?;
                if image.len() > 5_000_000 {
                    return Err("Browser screenshot exceeds the result size limit".into());
                }
                Ok(Map::from_iter([(
                    "content".into(),
                    json!([{"type":"image","mimeType":"image/png","data":image}]),
                )]))
            }
            "chrome_network" if args.get("request_id").is_some() => Ok(text_result(
                cdp.response_body(argument("request_id")?, deadline)?,
            )),
            "chrome_console" | "chrome_network" => {
                let clear = args.get("clear").and_then(Value::as_bool).unwrap_or(false);
                Ok(text_result(
                    cdp.observation_text(name == "chrome_network", clear)?,
                ))
            }
            "chrome_close_tab" => {
                self.close(conversation, deadline)?;
                Ok(text_result("Closed".into()))
            }
            _ => Err("This Mac browser operation is unavailable".into()),
        }
    }
}

fn text_result(mut text: String) -> Map<String, Value> {
    const MAX_TEXT: usize = 20 * 1024;
    if text.len() > MAX_TEXT {
        text.truncate(text.floor_char_boundary(MAX_TEXT));
        text.push_str("\n[truncated; narrow the request]");
    }
    Map::from_iter([("content".into(), json!([{"type":"text","text":text}]))])
}

fn event_payload(state: &State) -> Option<Value> {
    state.tab.as_ref().map(|tab| {
        json!({
            "tab": tab, "url": state.url.as_ref().map(Url::as_str).unwrap_or_default(),
            "title": state.title, "loading": state.loading,
        })
    })
}

pub fn publish(ui: &Webview, payload: Option<Value>) {
    if let Some(payload) = payload {
        let _ = ui.eval(format!(
            "window.dispatchEvent(new CustomEvent('harnessly:pane-browser', {{detail: {payload}}}))"
        ));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn rejects_nonfinite_and_limits_overlay_to_the_window() {
        let box_ = Bounds {
            x: -10.0,
            y: 30.0,
            width: 200.0,
            height: 100.0,
        };
        let clipped = box_.clip(100.0, 80.0).unwrap();
        assert_eq!(
            (clipped.x, clipped.y, clipped.width, clipped.height),
            (0.0, 30.0, 100.0, 50.0)
        );
        assert!(
            Bounds {
                width: f64::NAN,
                ..box_
            }
            .clip(100.0, 80.0)
            .is_none()
        );
    }
}
