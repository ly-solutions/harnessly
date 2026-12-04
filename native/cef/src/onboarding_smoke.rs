// Compiled only in the signed CI test app. The release build has no CDP test driver.
use std::{
    env, fs,
    path::PathBuf,
    sync::Mutex,
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{AppHandle, Manager, Webview};

use crate::{Result, cdp::Cdp};

static NOTIFICATION: Mutex<Option<(String, bool)>> = Mutex::new(None);

pub fn record_notification(chat: &str, shown: bool) {
    if !chat.is_empty() && env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE").is_some() {
        *NOTIFICATION.lock().unwrap() = Some((chat.to_owned(), shown));
    }
}

pub fn start(app: &AppHandle, proof: PathBuf) -> Result<()> {
    let app = app.clone();
    thread::spawn(move || {
        let run = run(&app).and_then(|report| Ok(fs::write(proof, serde_json::to_vec(&report)?)?));
        match run {
            Ok(()) => app.exit(0),
            Err(error) => {
                eprintln!("Desktop onboarding journey failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}

fn wait<T>(label: &str, seconds: u64, mut check: impl FnMut() -> Result<Option<T>>) -> Result<T> {
    let until = Instant::now() + Duration::from_secs(seconds);
    while Instant::now() < until {
        if let Some(value) = check()? {
            return Ok(value);
        }
        thread::sleep(Duration::from_millis(150));
    }
    Err(format!("Timed out waiting for {label}").into())
}

fn evaluate(cdp: &Cdp, js: &str) -> Result<Value> {
    let answer = cdp.command(
        None,
        "Runtime.evaluate",
        json!({
            "expression": js, "returnByValue": true, "awaitPromise": true, "userGesture": true
        }),
    )?;
    if let Some(error) = answer.get("exceptionDetails") {
        return Err(format!("Desktop journey script failed: {error}").into());
    }
    Ok(answer["result"]["value"].clone())
}

fn when(cdp: &Cdp, label: &str, seconds: u64, js: &str) -> Result<Value> {
    wait(label, seconds, || {
        let value = evaluate(cdp, js)?;
        Ok((value != Value::Bool(false) && !value.is_null()).then_some(value))
    })
}

fn click(cdp: &Cdp, selector: &str) -> Result<()> {
    let selector = serde_json::to_string(selector)?;
    when(
        cdp,
        &selector,
        25,
        &format!(
            "(() => {{ const button = document.querySelector({selector}); if (!button || button.disabled || !button.getClientRects().length) return false; button.click(); return true; }})()"
        ),
    )?;
    Ok(())
}

fn view(app: &AppHandle, label: &str) -> Result<Webview> {
    wait(label, 30, || {
        Ok(app.webviews().into_iter().find_map(|(name, view)| {
            (name == label || name.starts_with(&format!("{label}-"))).then_some(view)
        }))
    })
}

fn send_prompt(chat: &Cdp, prompt: &str) -> Result<()> {
    evaluate(
        chat,
        "document.querySelector('.hx-stage .hx-composer__input').focus()",
    )?;
    chat.command(None, "Input.insertText", json!({"text": prompt}))?;
    chat.command(
        None,
        "Input.dispatchKeyEvent",
        json!({
            "type": "keyDown", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13
        }),
    )?;
    chat.command(
        None,
        "Input.dispatchKeyEvent",
        json!({
            "type": "keyUp", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13
        }),
    )?;
    Ok(())
}

fn run(app: &AppHandle) -> Result<Value> {
    let hub = env::var("HARNESSLY_CEF_JOURNEY_HUB")?;
    let site = env::var("HARNESSLY_CEF_JOURNEY_BROWSER")?;
    let picker = Cdp::new(view(app, "workspace-picker")?)?;
    let hub_json = serde_json::to_string(&hub)?;
    when(
        &picker,
        "prefilled hub address",
        25,
        &format!(
            "(() => {{ const prefill = document.querySelector('#hub-url')?.value; return Boolean(prefill && new URL(prefill).href === new URL({hub_json}).href); }})()"
        ),
    )?;
    click(&picker, "[data-step=add] button[type=submit]")?;
    click(&picker, "[data-step=sign-in] button.primary")?;
    when(
        &picker,
        "SSO exchange and device permission choices",
        110,
        "document.querySelectorAll('[data-step=permissions] button[data-permission]').length === 3",
    )?;
    click(&picker, "[data-step=permissions] button.primary")?;
    println!("Desktop journey: discovery, consent, SSO exchange and permission screen");

    let ui = view(app, "ui")?;
    let chat = Cdp::new(ui.clone())?;
    when(
        &chat,
        "authenticated hub chat composer",
        100,
        "location.pathname !== '/signin' && Boolean(document.querySelector('.hx-stage .hx-composer__input'))",
    )?;
    send_prompt(&chat, "Desktop journey chat")?;
    let id = when(
        &chat,
        "created conversation with an agent reply",
        110,
        r"document.body?.innerText.includes('Fake agent reply: Desktop journey chat') && location.pathname.match(/\/c\/(tab-[^/]+)$/)?.[1]",
    )?;
    println!("Desktop journey: chat answered through the real hub and runtime");

    if evaluate(&chat, "Boolean(document.querySelector('.hx-pane .hx-tl'))")? != json!(true) {
        click(&chat, "button.hx-header__tools[aria-pressed=false]")?;
    }
    click(&chat, ".hx-tl button[id$='-agent-browser']")?;
    when(
        &chat,
        "native browser selector",
        20,
        "Boolean(document.querySelector('.hx-native-browser'))",
    )?;
    if evaluate(
        &chat,
        "Boolean(document.querySelector('.hx-native-browser__locations'))",
    )? == json!(true)
    {
        click(&chat, ".hx-native-browser__locations button:nth-of-type(2)")?;
    }
    when(
        &chat,
        "Mac browser address bar",
        20,
        "Boolean(document.querySelector('.hx-native-browser__body input'))",
    )?;
    evaluate(
        &chat,
        "document.querySelector('.hx-native-browser__body input').focus()",
    )?;
    chat.command(None, "Input.insertText", json!({"text": site}))?;
    evaluate(
        &chat,
        "document.querySelector('.hx-native-browser__body form').requestSubmit()",
    )?;
    let browser = Cdp::new(view(app, "pane")?)?;
    when(
        &browser,
        "test site in the isolated native pane",
        30,
        "document.title === 'Desktop journey site' && typeof window.harnessly === 'undefined' && typeof window.ipc === 'undefined'",
    )?;
    let workspace_id = wait("visible native browser bounds", 15, || {
        let desktop = app.state::<crate::desktop::DesktopState>();
        let desktop = desktop.lock().unwrap();
        let Some(id) = desktop.active else {
            return Ok(None);
        };
        let visible = desktop
            .windows
            .get(&id)
            .is_some_and(|shell| shell.pane.browser_is_visible());
        Ok(visible.then_some(id))
    })?;
    println!("Desktop journey: hosted web opened a visible native CEF pane");

    evaluate(
        &chat,
        "localStorage.setItem('hx-notify', JSON.stringify({system: true})); true",
    )?;
    chat.command(None, "Page.reload", json!({}))?;
    when(
        &chat,
        "the chat reopened with system notifications enabled",
        35,
        "Boolean(document.querySelector('.hx-stage .hx-composer__input')) && document.body.innerText.includes('Fake agent reply: Desktop journey chat')",
    )?;
    send_prompt(&chat, "Desktop journey notification")?;
    let window = ui.window();
    window.hide()?;
    wait("background notification state", 10, || {
        Ok((!window.is_focused()?).then_some(()))
    })?;
    let id = id.as_str().ok_or("Missing chat identifier")?;
    let delivery = wait(
        "native notification from the background chat reply",
        80,
        || {
            let notification = NOTIFICATION.lock().unwrap();
            Ok(notification.as_ref().and_then(|(found, shown)| {
                (found == id).then_some(if *shown { "accepted" } else { "suppressed" })
            }))
        },
    )?;
    println!("Desktop journey: native notification request received from the background chat");
    Ok(json!({
        "workspaceId": workspace_id.to_string(),
        "onboarding": true,
        "chat": true,
        "browser": true,
        "notificationRequest": delivery,
    }))
}
