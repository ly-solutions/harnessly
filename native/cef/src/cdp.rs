use std::{
    collections::{HashMap, VecDeque},
    sync::{
        Arc, Mutex,
        atomic::{AtomicU64, Ordering},
        mpsc::{Sender, channel},
    },
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{Manager, Webview};
use tauri_runtime_cef::{DevToolsProtocol, WebviewCefExt, allocate_devtools_message_id};
use url::Url;

use crate::Result;

const TIMEOUT: Duration = Duration::from_secs(8);

// Even generations belong to the agent. A release only applies to the generation
// acquired before dispatch, so returning control cannot revive queued input.
#[derive(Clone, Default)]
pub struct InputOwner(Arc<AtomicU64>);

impl InputOwner {
    pub fn human(&self) {
        self.0.fetch_or(1, Ordering::SeqCst);
    }

    pub fn agent(&self) {
        let _ = self
            .0
            .fetch_update(Ordering::SeqCst, Ordering::SeqCst, |n| {
                (n % 2 == 1).then_some(n + 1)
            });
    }

    pub(crate) fn generation(&self) -> Result<u64> {
        let generation = self.0.load(Ordering::SeqCst);
        if generation % 2 == 1 {
            return Err("needs_permission: human controls the browser".into());
        }
        Ok(generation)
    }
}

struct Pending {
    session: Option<String>,
    tx: Sender<Value>,
}

#[derive(Default)]
struct Observations {
    console: VecDeque<Value>,
    network: VecDeque<Value>,
}

impl Observations {
    fn record(&mut self, method: &str, params: &Value) {
        let (channel, item) = match method {
            "Runtime.consoleAPICalled" => {
                let args: Vec<String> = params["args"]
                    .as_array()
                    .into_iter()
                    .flatten()
                    .take(6)
                    .map(|arg| {
                        arg["value"]
                            .as_str()
                            .or_else(|| arg["description"].as_str())
                            .unwrap_or("")
                            .chars()
                            .take(300)
                            .collect()
                    })
                    .collect();
                (
                    &mut self.console,
                    json!({"level": params["type"], "text": args.join(" ")}),
                )
            }
            "Log.entryAdded" => {
                let entry = &params["entry"];
                let text: String = entry["text"]
                    .as_str()
                    .unwrap_or("")
                    .chars()
                    .take(600)
                    .collect();
                (
                    &mut self.console,
                    json!({"level": entry["level"], "text": text}),
                )
            }
            "Network.responseReceived" => {
                let response = &params["response"];
                let mut url = response["url"]
                    .as_str()
                    .and_then(|value| Url::parse(value).ok());
                if let Some(url) = url.as_mut() {
                    if !crate::is_web_url(url) {
                        return;
                    }
                    url.set_query(None);
                    url.set_fragment(None);
                }
                (
                    &mut self.network,
                    json!({
                        "request_id": params["requestId"], "url": url,
                        "status": response["status"], "mime_type": response["mimeType"]
                    }),
                )
            }
            _ => return,
        };
        if channel.len() == 100 {
            channel.pop_front();
        }
        channel.push_back(item);
    }
}

pub struct Cdp {
    view: Webview,
    pending: Arc<Mutex<HashMap<i32, Pending>>>,
    observations: Arc<Mutex<Observations>>,
}

impl Cdp {
    pub fn new(view: Webview) -> Result<Self> {
        let pending = Arc::new(Mutex::new(HashMap::<i32, Pending>::new()));
        let observations = Arc::new(Mutex::new(Observations::default()));
        view.on_dev_tools_protocol({
            let pending = Arc::clone(&pending);
            let observations = Arc::clone(&observations);
            move |message| {
                let DevToolsProtocol::Message(bytes) = message else {
                    return;
                };
                let Ok(message) = serde_json::from_slice::<Value>(&bytes) else {
                    return;
                };
                let Some(id) = message["id"].as_i64().and_then(|id| i32::try_from(id).ok()) else {
                    if let Some(method) = message["method"].as_str() {
                        observations
                            .lock()
                            .unwrap()
                            .record(method, &message["params"]);
                    }
                    return;
                };
                let mut pending = pending.lock().unwrap();
                // Inspect the raw message. CEF's parsed callback omits the
                // session ID used for cross-process iframe targets.
                if pending.get(&id).is_some_and(|request| {
                    request.session.as_deref() == message["sessionId"].as_str()
                }) && let Some(request) = pending.remove(&id)
                {
                    let _ = request.tx.send(message);
                }
            }
        })?;
        Ok(Self {
            view,
            pending,
            observations,
        })
    }

    pub fn start_observing(&self, deadline: Instant) {
        let deadline = deadline.min(Instant::now() + Duration::from_secs(2));
        for method in ["Runtime.enable", "Log.enable", "Network.enable"] {
            if let Err(error) = self.command_until(method, json!({}), deadline) {
                eprintln!("Could not enable browser observations ({method}): {error}");
            }
        }
        self.clear_observations();
    }

    pub fn clear_observations(&self) {
        *self.observations.lock().unwrap() = Observations::default();
    }

    pub fn observation_text(&self, network: bool, clear: bool) -> Result<String> {
        let mut state = self.observations.lock().unwrap();
        let data = if network {
            &mut state.network
        } else {
            &mut state.console
        };
        let report = serde_json::to_string(data)?;
        if clear {
            data.clear();
        }
        Ok(report)
    }

    pub fn response_body(&self, id: &str, deadline: Instant) -> Result<String> {
        let recorded = self
            .observations
            .lock()
            .unwrap()
            .network
            .iter()
            .any(|entry| entry["request_id"].as_str() == Some(id));
        if !recorded {
            return Err("The request is no longer recorded in this tab".into());
        }
        let response =
            self.command_until("Network.getResponseBody", json!({"requestId":id}), deadline)?;
        if response["base64Encoded"] == true {
            return Err("Binary response bodies are unavailable".into());
        }
        Ok(response["body"]
            .as_str()
            .unwrap_or_default()
            .chars()
            .take(8192)
            .collect())
    }

    fn request(
        &self,
        session: Option<&str>,
        method: &str,
        params: Value,
        owner: Option<(&InputOwner, u64)>,
        deadline: Instant,
    ) -> Result<Value> {
        let id = allocate_devtools_message_id()?;
        let mut message = json!({"id": id, "method": method, "params": params});
        if let Some(session) = session {
            message["sessionId"] = json!(session);
        }
        let bytes = serde_json::to_vec(&message)?;
        let (tx, rx) = channel();
        let (dispatch_tx, dispatch_rx) = channel();
        self.pending.lock().unwrap().insert(
            id,
            Pending {
                session: session.map(str::to_owned),
                tx,
            },
        );
        let result = (|| {
            let view = self.view.clone();
            let owner = owner.map(|(owner, generation)| (owner.clone(), generation));
            self.view.run_on_main_thread(move || {
                let result = if Instant::now() >= deadline {
                    Err("deadline exceeded before dispatch".to_owned())
                } else if owner
                    .is_some_and(|(owner, generation)| owner.generation().ok() != Some(generation))
                {
                    Err("needs_permission: human controls the browser".to_owned())
                } else {
                    view.send_dev_tools_message(&bytes)
                        .map_err(|error| error.to_string())
                };
                let _ = dispatch_tx.send(result);
            })?;
            let timeout = |step| {
                let code = if method.starts_with("Input.") {
                    "outcome_unknown: "
                } else {
                    ""
                };
                format!(
                    "{code}CDP {method} timed out {step} in {}",
                    self.view.label()
                )
            };
            dispatch_rx
                .recv_timeout(deadline.saturating_duration_since(Instant::now()))
                .map_err(|_| timeout("before dispatch acknowledgement"))??;
            let response = rx
                .recv_timeout(deadline.saturating_duration_since(Instant::now()))
                .map_err(|_| timeout("waiting for the browser reply"))?;
            if let Some(error) = response.get("error") {
                return Err(format!("{method}: {error}").into());
            }
            response
                .get("result")
                .cloned()
                .ok_or_else(|| format!("{method}: missing result").into())
        })();
        self.pending.lock().unwrap().remove(&id);
        result
    }

    pub fn command(&self, session: Option<&str>, method: &str, params: Value) -> Result<Value> {
        self.request(session, method, params, None, Instant::now() + TIMEOUT)
    }

    pub fn command_until(&self, method: &str, params: Value, deadline: Instant) -> Result<Value> {
        self.request(None, method, params, None, deadline)
    }

    pub fn guarded(
        &self,
        owner: &InputOwner,
        generation: u64,
        method: &str,
        params: Value,
        deadline: Instant,
    ) -> Result<Value> {
        self.request(None, method, params, Some((owner, generation)), deadline)
    }

    pub fn document_until(&self, deadline: Instant) -> Result<String> {
        self.command_until("Page.getFrameTree", json!({}), deadline)?["frameTree"]["frame"]["loaderId"]
            .as_str().map(str::to_owned)
            .ok_or_else(|| "stale_document: no committed browser document".into())
    }

    pub fn open(&self, url: &Url) -> Result<()> {
        if !crate::is_web_url(url) {
            return Err("The panel requires an HTTP(S) URL".into());
        }
        let response = self.command(None, "Page.navigate", json!({"url": url.as_str()}))?;
        if let Some(error) = response["errorText"].as_str() {
            return Err(error.to_owned().into());
        }
        Ok(())
    }

    pub fn snapshot(&self, session: Option<&str>) -> Result<Value> {
        self.command(
            session,
            "DOMSnapshot.captureSnapshot",
            json!({"computedStyles": []}),
        )
    }

    pub fn document(&self) -> Result<String> {
        self.command(None, "Page.getFrameTree", json!({}))?["frameTree"]["frame"]["loaderId"]
            .as_str()
            .map(str::to_owned)
            .ok_or_else(|| "stale_document: no committed browser document".into())
    }

    pub fn click(&self, owner: &InputOwner, document: &str, x: f64, y: f64) -> Result<()> {
        let generation = owner.generation()?;
        let deadline = Instant::now() + TIMEOUT;
        if self.document()? != document {
            return Err("stale_document: page changed since snapshot".into());
        }
        for kind in ["mousePressed", "mouseReleased"] {
            self.request(
                None,
                "Input.dispatchMouseEvent",
                json!({"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1}),
                Some((owner, generation)),
                deadline,
            )?;
        }
        Ok(())
    }

    pub fn type_text(&self, owner: &InputOwner, document: &str, text: &str) -> Result<()> {
        let generation = owner.generation()?;
        let deadline = Instant::now() + TIMEOUT;
        if self.document()? != document {
            return Err("stale_document: page changed since snapshot".into());
        }
        self.request(
            None,
            "Input.insertText",
            json!({"text": text}),
            Some((owner, generation)),
            deadline,
        )?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn network_list_keeps_requests_apart_without_query_strings_or_headers() {
        let mut observations = Observations::default();
        observations.record(
            "Network.responseReceived",
            &json!({
                "requestId": "request-1",
                "response": {
                    "url": "https://example.com/account?session=ignored#profile",
                    "status": 200,
                    "mimeType": "text/html",
                    "headers": {"Set-Cookie": "ignored"}
                }
            }),
        );
        assert_eq!(
            observations.network.pop_front(),
            Some(json!({
                "request_id": "request-1",
                "url": "https://example.com/account",
                "status": 200,
                "mime_type": "text/html",
            }))
        );
    }
}
