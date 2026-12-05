use std::{
    io::{BufRead, BufReader, Read, Write},
    net::TcpListener,
    process::{Command, Stdio},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    thread,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use reqwest::{blocking::Client, header, redirect};
use serde::Deserialize;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use tauri::webview::Cookie;
use url::Url;
use uuid::Uuid;

use crate::{
    Result,
    cdp::Cdp,
    spaces::{Sso, Workspace},
};

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Discovery {
    name: String,
    url: Url,
    icon: Url,
    sso: Option<Sso>,
    shell_protocols: Vec<u32>,
}

fn client() -> Result<Client> {
    Ok(Client::builder()
        .connect_timeout(Duration::from_secs(8))
        .timeout(Duration::from_secs(15))
        .redirect(redirect::Policy::none())
        .build()?)
}

pub fn discover(value: &str) -> Result<Workspace> {
    let entered = crate::hub_url(value).map_err(|_| "Введите HTTPS-адрес вашего хаба.")?;
    let address = entered.join("/.well-known/harnessly")?;
    let response = client()?
        .get(address)
        .send()
        .map_err(|_| "Не удалось связаться с хабом. Проверьте адрес и подключение к сети.")?;
    if !response.status().is_success() {
        return Err(format!(
            "Хаб не вернул данные пространства (HTTP {}).",
            response.status().as_u16()
        )
        .into());
    }
    let mut body = Vec::new();
    response.take(65_537).read_to_end(&mut body)?;
    if body.len() > 65_536 {
        return Err("Ответ хаба превышает допустимый размер.".into());
    }
    let doc: Discovery = serde_json::from_slice(&body)
        .map_err(|_| "Хаб вернул непонятное описание пространства.")?;
    if !doc.shell_protocols.contains(&2) {
        return Err("Этот хаб не поддерживает текущую версию Harnessly для Mac.".into());
    }
    if !crate::is_web_url(&doc.url)
        || doc.url.origin() != entered.origin()
        || !crate::is_web_url(&doc.icon)
        || doc.icon.origin() != entered.origin()
        || doc.name.trim().is_empty()
        || doc.name.len() > 256
    {
        return Err("Хаб вернул неверные данные пространства.".into());
    }
    if let Some(sso) = &doc.sso
        && (sso.pkce != "S256"
            || [&sso.authorize, &sso.exchange]
                .iter()
                .any(|url| !crate::is_web_url(url) || url.origin() != entered.origin()))
    {
        return Err("Хаб вернул неверный адрес для входа.".into());
    }
    Ok(Workspace {
        id: Uuid::new_v4(),
        browser_profile: Uuid::new_v4(),
        name: doc.name,
        url: doc.url,
        icon: doc.icon,
        signed_in: false,
        account_email: None,
        workspace_page_opened: false,
        sso: doc.sso,
    })
}

pub fn open_external(url: &Url) -> Result<()> {
    if !matches!(url.scheme(), "http" | "https" | "mailto")
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return Err("This kind of link cannot be opened in an external app".into());
    }
    if !Command::new("/usr/bin/open")
        .arg("--")
        .arg(url.as_str())
        .status()?
        .success()
    {
        return Err("Could not open the system browser".into());
    }
    Ok(())
}

const SIGN_IN_TIMEOUT: Duration = Duration::from_secs(180);
const TIMED_OUT: &str = "Браузер не вернул подтверждение за три минуты. Начните вход заново.";
const CANCELED: &str = "Вход отменён. Можно начать заново.";

#[derive(PartialEq)]
enum SignInPhase {
    Waiting,
    Finishing,
    Canceled,
}

pub struct SignInControls {
    address: Url,
    deadline: Instant,
    phase: Mutex<SignInPhase>,
    open_failed: AtomicBool,
}

impl SignInControls {
    fn open(&self) -> Result<()> {
        let result = open_external(&self.address);
        self.open_failed.store(result.is_err(), Ordering::Relaxed);
        result.map_err(|_| {
            "Не удалось открыть браузер. Скопируйте ссылку и откройте её вручную.".into()
        })
    }

    pub fn action(&self, action: &str) -> Result<&'static str> {
        let mut phase = self.phase.lock().unwrap();
        if action == "status" {
            return Ok(match *phase {
                SignInPhase::Waiting if self.open_failed.load(Ordering::Relaxed) => "open_failed",
                SignInPhase::Waiting => "waiting",
                SignInPhase::Finishing => "finishing",
                SignInPhase::Canceled => "canceled",
            });
        }
        if *phase == SignInPhase::Finishing {
            return Err("Браузер подтвердил вход. Завершаем подключение.".into());
        }
        if *phase == SignInPhase::Canceled {
            return Err(CANCELED.into());
        }
        if Instant::now() >= self.deadline {
            return Err(TIMED_OUT.into());
        }
        if action == "cancel" {
            *phase = SignInPhase::Canceled;
            return Ok("canceled");
        }
        drop(phase);

        match action {
            "open" => self.open()?,
            "copy" => {
                let copy = || -> std::io::Result<()> {
                    let mut child = Command::new("/usr/bin/pbcopy")
                        .stdin(Stdio::piped())
                        .spawn()?;
                    let written = child
                        .stdin
                        .take()
                        .ok_or_else(|| std::io::Error::other("pbcopy stdin unavailable"))?
                        .write_all(self.address.as_str().as_bytes());
                    let status = child.wait()?;
                    written?;
                    if !status.success() {
                        return Err(std::io::Error::other("pbcopy failed"));
                    }
                    Ok(())
                };
                copy().map_err(|_| "Не удалось скопировать ссылку для входа.")?;
            }
            _ => return Err("Неизвестное действие входа.".into()),
        }
        Ok("waiting")
    }

    fn finishing(&self) -> bool {
        let mut phase = self.phase.lock().unwrap();
        if *phase != SignInPhase::Waiting || Instant::now() >= self.deadline {
            return false;
        }
        *phase = SignInPhase::Finishing;
        true
    }
}

pub struct SignInAttempt {
    pub controls: Arc<SignInControls>,
    listener: TcpListener,
    state: String,
    verifier: String,
    exchange: Url,
}

impl SignInAttempt {
    pub fn new(workspace: &Workspace) -> Result<Self> {
        let sso = workspace
            .sso
            .as_ref()
            .ok_or("Этот хаб не поддерживает вход через приложение.")?;
        let listener = TcpListener::bind(("127.0.0.1", 0))
            .map_err(|_| "Не удалось открыть локальный порт для возврата из браузера.")?;
        listener.set_nonblocking(true)?;
        let port = listener.local_addr()?.port();
        let state = random_token()?;
        let verifier = random_token()?;
        let challenge = URL_SAFE_NO_PAD.encode(Sha256::digest(verifier.as_bytes()));
        let mut address = sso.authorize.clone();
        address
            .query_pairs_mut()
            .append_pair("challenge", &challenge)
            .append_pair("state", &state)
            .append_pair("port", &port.to_string())
            .append_pair("lang", "ru");
        let controls = Arc::new(SignInControls {
            address,
            deadline: Instant::now() + SIGN_IN_TIMEOUT,
            phase: Mutex::new(SignInPhase::Waiting),
            open_failed: AtomicBool::new(false),
        });
        Ok(Self {
            controls,
            listener,
            state,
            verifier,
            exchange: sso.exchange.clone(),
        })
    }

    pub fn complete(self, workspace: &Workspace) -> Result<Cookie<'static>> {
        #[cfg(feature = "smoke")]
        if let Some(mut proof) = std::env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE") {
            proof.push(".authorize");
            std::fs::write(proof, self.controls.address.as_str())?;
        }
        // A failed system launch still leaves a live request for “open again” or clipboard.
        let controls = Arc::clone(&self.controls);
        thread::spawn(move || {
            let _ = controls.action("open");
        });
        let code = await_code(self.listener, &self.state, &self.controls)?;
        let response = client()?
            .post(self.exchange)
            .json(&json!({"code": code, "verifier": self.verifier}))
            .send()
            .map_err(|_| "Не удалось связаться с хабом для завершения входа.")?;
        if response.status().as_u16() == 401 {
            return Err("Подтверждение входа устарело. Начните вход заново.".into());
        }
        if response.status() != reqwest::StatusCode::NO_CONTENT {
            return Err(format!(
                "Хаб не завершил вход (HTTP {}). Начните вход заново.",
                response.status().as_u16()
            )
            .into());
        }
        response
            .headers()
            .get_all(header::SET_COOKIE)
            .iter()
            .filter_map(|header| Cookie::parse(header.to_str().ok()?.to_owned()).ok())
            .find(|cookie| {
                matches!(
                    cookie.name(),
                    "hl_session" | "__Host-hl_session" | "__Secure-hl_session"
                ) && cookie.http_only() == Some(true)
                    && cookie.domain().is_none()
                    && (workspace.url.scheme() != "https" || cookie.secure() == Some(true))
            })
            .ok_or_else(|| "Хаб не вернул cookie сессии для приложения.".into())
    }
}

pub fn account_email(workspace: &Workspace, cookie: &Cookie<'_>) -> Option<String> {
    let address = workspace_endpoint(workspace, "api/me").ok()?;
    let response: Value = client()
        .ok()?
        .get(address)
        .header(
            header::COOKIE,
            format!("{}={}", cookie.name(), cookie.value()),
        )
        .send()
        .ok()?
        .error_for_status()
        .ok()?
        .json()
        .ok()?;
    response["user"]["email"]
        .as_str()
        .filter(|email| !email.is_empty() && email.len() <= 254)
        .map(str::to_owned)
}

fn workspace_endpoint(workspace: &Workspace, path: &str) -> Result<Url> {
    let mut base = workspace.url.clone();
    if !base.path().ends_with('/') {
        base.set_path(&format!("{}/", base.path()));
    }
    Ok(base.join(path)?)
}

// Owner actions use the cookie store of the hosted workspace, never the isolated browser pane.
pub fn post_as_workspace_owner(
    cdp: &Cdp,
    workspace: &Workspace,
    path: &str,
    machine: Option<&str>,
    paired_device: &str,
    body: &Value,
) -> Result<Value> {
    let mut url = workspace_endpoint(workspace, path)?;
    if let Some(machine) = machine {
        url.query_pairs_mut().append_pair("machine", machine);
    }
    let cookie = workspace_session_cookie(cdp, &url)?;
    let http = client()?;
    require_owned_device(&http, workspace, &cookie, paired_device)?;
    Ok(http
        .post(url)
        .header(header::COOKIE, cookie)
        .header("X-Harnessly-Device", workspace.browser_profile.to_string())
        .json(body)
        .send()?
        .error_for_status()?
        .json()?)
}

fn workspace_session_cookie(cdp: &Cdp, url: &Url) -> Result<String> {
    let cookies = cdp.command(None, "Network.getCookies", json!({"urls": [url.as_str()]}))?;
    let cookie = cookies["cookies"]
        .as_array()
        .into_iter()
        .flatten()
        .find_map(|cookie| {
            let name = cookie["name"].as_str()?;
            let value = cookie["value"].as_str()?;
            let session = matches!(name, "hl_session" | "__Host-hl_session" | "__Secure-hl_session")
                && cookie["httpOnly"] == true
                && (url.scheme() != "https" || cookie["secure"] == true)
                && cookie["domain"].as_str()? == url.host_str()?
                && !value.is_empty()
                && value.bytes().all(|ch| ch.is_ascii_alphanumeric() || matches!(ch, b'-' | b'_'));
            session.then(|| format!("{name}={value}"))
        })
        .ok_or("Sign in to this workspace")?;
    Ok(cookie)
}

fn require_owned_device(http: &Client, workspace: &Workspace, cookie: &str, paired_device: &str) -> Result<()> {
    let response: Value = http
        .get(workspace_endpoint(workspace, "api/me/devices")?)
        .header(header::COOKIE, cookie)
        .send()?
        .error_for_status()?
        .json()?;
    if !response["devices"].as_array().into_iter().flatten().any(|device| device["id"] == paired_device) {
        return Err("The signed-in workspace does not own this Mac".into());
    }
    Ok(())
}

pub fn verify_workspace_device(cdp: &Cdp, workspace: &Workspace, device: &str) -> Result<()> {
    let url = workspace_endpoint(workspace, "api/me/devices")?;
    let cookie = workspace_session_cookie(cdp, &url)?;
    require_owned_device(&client()?, workspace, &cookie, device)
}

pub fn pair_device(
    workspace: &Workspace,
    cookie: &Cookie<'_>,
    device: &serde_json::Map<String, Value>,
) -> Result<String> {
    let address = workspace_endpoint(workspace, "api/me/devices")?;
    let request = json!({
        "publicKey": device.get("publicKey").and_then(Value::as_str).ok_or("Missing Agent public key")?,
        "name": device.get("name").and_then(Value::as_str).unwrap_or("Mac"),
        "os": device.get("os").and_then(Value::as_str).unwrap_or("macos"),
        "arch": device.get("arch").and_then(Value::as_str).unwrap_or(std::env::consts::ARCH),
    });
    let response = client()?
        .post(address)
        .header("Idempotency-Key", workspace.id.to_string())
        .header(
            header::COOKIE,
            format!("{}={}", cookie.name(), cookie.value()),
        )
        .json(&request)
        .send()?;
    #[cfg(feature = "smoke")]
    eprintln!(
        "Harnessly Agent pairing: the hub returned HTTP {}",
        response.status().as_u16()
    );
    let response: Value = response.error_for_status()?.json()?;
    response["id"]
        .as_str()
        .filter(|id| id.starts_with("dv_"))
        .map(str::to_owned)
        .ok_or_else(|| "The hub did not return a paired device ID".into())
}

// A decision uses only the signed-in workspace's own hosted cookie store.
pub fn decide_desktop_request(cdp: &Cdp, workspace: &Workspace, id: &str, decision: &str) -> Result<Value> {
    let url = workspace_endpoint(workspace, &format!("api/me/desktop-requests/{id}"))?;
    let result = cdp.command(None, "Network.getCookies", json!({"urls": [url.as_str()]}))?;
    let name_value = result["cookies"].as_array().into_iter().flatten().find_map(|cookie| {
        let name = cookie["name"].as_str()?;
        let value = cookie["value"].as_str()?;
        if !matches!(name, "hl_session" | "__Host-hl_session" | "__Secure-hl_session")
            || cookie["httpOnly"] != true
            || (url.scheme() == "https" && cookie["secure"] != true)
            || cookie["domain"].as_str()? != url.host_str()?
            || value.is_empty()
            || !value.bytes().all(|ch| ch.is_ascii_alphanumeric() || matches!(ch, b'-' | b'_'))
        {
            return None;
        }
        Some(format!("{name}={value}"))
    }).ok_or("Sign in to this workspace to make the decision")?;
    let response: Value = client()?
        .post(url)
        .header(header::COOKIE, name_value)
        .json(&json!({"decision": decision}))
        .send()?
        .error_for_status()?
        .json()?;
    Ok(response)
}

pub fn install_session(cdp: &Cdp, workspace: &Workspace, cookie: Cookie<'static>) -> Result<()> {
    let mut params = json!({
        "name": cookie.name(),
        "value": cookie.value(),
        "url": workspace.url.as_str(),
        "path": cookie.path().unwrap_or("/"),
        "secure": cookie.secure().unwrap_or(false),
        "httpOnly": true,
        "sameSite": "Lax",
    });
    let expires = if let Some(age) = cookie.max_age() {
        let now = SystemTime::now().duration_since(UNIX_EPOCH)?.as_secs_f64();
        Some(now + age.whole_seconds() as f64)
    } else {
        cookie
            .expires_datetime()
            .map(|expiration| expiration.unix_timestamp() as f64)
    };
    if let Some(expires) = expires {
        params["expires"] = json!(expires);
    }
    let response = cdp.command(None, "Network.setCookie", params);
    // Browser errors may include method parameters. Keep credentials out of
    // errors surfaced to the page or logs.
    if !response.is_ok_and(|value| value["success"] == Value::Bool(true)) {
        return Err("Не удалось сохранить сессию в профиле пространства.".into());
    }
    Ok(())
}

fn random_token() -> Result<String> {
    let mut random = [0u8; 32];
    getrandom::fill(&mut random).map_err(|error| error.to_string())?;
    Ok(URL_SAFE_NO_PAD.encode(random))
}

const RETURN_TO_SIGN_IN: &str = "harnessly://return-to-sign-in";

pub(crate) fn is_return_to_sign_in(url: &Url) -> bool {
    let address = url.as_str();
    address.strip_suffix('/').unwrap_or(address) == RETURN_TO_SIGN_IN
}

fn await_code(listener: TcpListener, state: &str, controls: &SignInControls) -> Result<String> {
    while Instant::now() < controls.deadline {
        if *controls.phase.lock().unwrap() == SignInPhase::Canceled {
            return Err(CANCELED.into());
        }
        match listener.accept() {
            Ok((mut stream, _)) => {
                stream.set_read_timeout(Some(Duration::from_secs(1)))?;
                stream.set_write_timeout(Some(Duration::from_secs(1)))?;
                let mut line = String::new();
                let mut reader = BufReader::new(&stream).take(4096);
                if reader.read_line(&mut line).is_err() {
                    continue;
                }
                let code = callback_code(&line, state).filter(|_| controls.finishing());
                let (status, mime, body) = if code.is_some() {
                    (
                        "200 OK",
                        "text/html; charset=utf-8",
                        format!(
                            r#"<!doctype html><html lang="ru"><meta charset="utf-8"><title>Harnessly</title><p>Продолжите вход в приложении.</p><a href="{RETURN_TO_SIGN_IN}" rel="noreferrer">Вернуться в Harnessly</a></html>"#
                        ),
                    )
                } else {
                    (
                        "400 Bad Request",
                        "text/plain",
                        "Invalid sign-in callback.".to_owned(),
                    )
                };
                let _ = write!(
                    stream,
                    "HTTP/1.1 {status}\r\nContent-Type: {mime}\r\nCache-Control: no-store\r\nReferrer-Policy: no-referrer\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{body}",
                    body.len()
                );
                if let Some(code) = code {
                    return Ok(code);
                }
            }
            Err(error) if error.kind() == std::io::ErrorKind::WouldBlock => {
                thread::sleep(Duration::from_millis(100))
            }
            Err(error) => return Err(error.into()),
        }
    }
    Err(TIMED_OUT.into())
}

fn callback_code(request_line: &str, state: &str) -> Option<String> {
    let mut fields = request_line.split_whitespace();
    if fields.next()? != "GET" {
        return None;
    }
    let request = fields.next()?;
    if !request.starts_with("/callback?") || fields.next()? != "HTTP/1.1" {
        return None;
    }
    let address = Url::parse(&format!("http://127.0.0.1{request}")).ok()?;
    let mut codes = address.query_pairs().filter(|(key, _)| key == "code");
    let (_, code) = codes.next()?;
    let mut states = address.query_pairs().filter(|(key, _)| key == "state");
    let (_, actual) = states.next()?;
    if actual != state
        || states.next().is_some()
        || codes.next().is_some()
        || URL_SAFE_NO_PAD.decode(code.as_bytes()).ok()?.len() != 32
    {
        return None;
    }
    Some(code.into_owned())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn controls(deadline: Instant) -> SignInControls {
        SignInControls {
            address: Url::parse("https://hub.example.com/api/auth/desktop/authorize").unwrap(),
            deadline,
            phase: Mutex::new(SignInPhase::Waiting),
            open_failed: AtomicBool::new(false),
        }
    }

    #[test]
    fn canceled_and_expired_sign_ins_cannot_accept_callbacks() {
        let active = controls(Instant::now() + SIGN_IN_TIMEOUT);
        assert_eq!(active.action("cancel").unwrap(), "canceled");
        assert!(!active.finishing());
        assert_eq!(active.action("open").unwrap_err().to_string(), CANCELED);

        let expired = controls(Instant::now());
        assert!(!expired.finishing());
        assert_eq!(expired.action("copy").unwrap_err().to_string(), TIMED_OUT);
    }

    #[test]
    fn callbacks_consume_the_attempt_once() {
        let active = controls(Instant::now() + SIGN_IN_TIMEOUT);
        assert!(active.finishing());
        assert!(!active.finishing());
        assert!(active.action("cancel").is_err());
        assert_eq!(active.action("status").unwrap(), "finishing");
    }

    #[test]
    fn return_to_sign_in_accepts_only_the_fixed_handoff_address() {
        let check = |value| is_return_to_sign_in(&Url::parse(value).unwrap());
        assert!(check(RETURN_TO_SIGN_IN));
        assert!(check("harnessly://return-to-sign-in/"));
        assert!(!check(
            "harnessly://return-to-sign-in?workspaceId=elsewhere"
        ));
        assert!(!check("harnessly://return-to-sign-in/another-path"));
        assert!(!check("https://return-to-sign-in"));
    }

    #[test]
    fn callback_requires_the_live_state_and_a_single_code() {
        let code = URL_SAFE_NO_PAD.encode([42; 32]);
        assert_eq!(
            callback_code(
                &format!("GET /callback?code={code}&state=local HTTP/1.1"),
                "local"
            ),
            Some(code.clone())
        );
        assert!(
            callback_code(
                &format!("GET /callback?code={code}&state=other HTTP/1.1"),
                "local"
            )
            .is_none()
        );
        assert!(
            callback_code(
                &format!("GET /callback?code={code}&code={code}&state=local HTTP/1.1"),
                "local"
            )
            .is_none()
        );
    }
}
