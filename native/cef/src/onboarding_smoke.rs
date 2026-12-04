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
        let pid = proof.with_extension("pid");
        let run = fs::write(pid, std::process::id().to_string())
            .map_err(Into::into)
            .and_then(|()| run(&app))
            .and_then(|report| {
                fs::write(proof, serde_json::to_vec(&report)?)?;
                if let Some(finish) = env::var_os("HARNESSLY_CEF_JOURNEY_FINISH").map(PathBuf::from)
                {
                    wait("device approval checks", 180, || {
                        Ok(finish.exists().then_some(()))
                    })?;
                }
                Ok(())
            });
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
    let mut last_timeout = None;
    wait(label, seconds, || match evaluate(cdp, js) {
        Ok(value) => Ok((value != Value::Bool(false) && !value.is_null()).then_some(value)),
        Err(error) if error.to_string().contains("timed out") => {
            last_timeout = Some(error.to_string());
            Ok(None)
        }
        Err(error) => Err(format!("{label}: {error}").into()),
    })
    .map_err(|error| match last_timeout {
        Some(timeout) => format!("{error} (last CDP error: {timeout})").into(),
        None => error,
    })
}

fn click(cdp: &Cdp, selector: &str) -> Result<()> {
    let label = format!("click {selector}");
    let target = serde_json::to_string(selector)?;
    when(
        cdp,
        &label,
        25,
        &format!(
            "(() => {{ const button = document.querySelector({target}); return Boolean(button && !button.disabled && button.getClientRects().length); }})()"
        ),
    )?;
    evaluate(
        cdp,
        &format!("document.querySelector({target}).click(); true"),
    )
    .map_err(|error| format!("{label} was not acknowledged: {error}"))?;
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
    let expected = serde_json::to_string(prompt)?;
    when(
        chat,
        "prompt in the chat composer",
        12,
        &format!("document.querySelector('.hx-stage .hx-composer__input')?.value === {expected}"),
    )?;
    click(
        chat,
        ".hx-stage .hx-composer__bar button:is([aria-label='Send'], [aria-label='Отправить'])",
    )
}

fn run(app: &AppHandle) -> Result<Value> {
    let hub = env::var("HARNESSLY_CEF_JOURNEY_HUB")?;
    let picker_view = app
        .get_webview("workspace-picker")
        .ok_or("The local workspace picker was not created")?;
    let picker =
        Cdp::new(picker_view).map_err(|error| format!("Attach to the local picker: {error}"))?;
    let hub_json = serde_json::to_string(&hub)?;
    when(
        &picker,
        "prefilled hub address",
        25,
        &format!(
            "(() => {{ const prefill = document.querySelector('#hub-url')?.value; return Boolean(prefill && new URL(prefill).href === new URL({hub_json}).href); }})()"
        ),
    )?;
    println!("Desktop journey: hub URL appeared in the local picker");
    let site = env::var("HARNESSLY_CEF_JOURNEY_BROWSER")?;
    click(&picker, "[data-step=add] button[type=submit]")?;
    println!("Desktop journey: requested workspace discovery");
    click(&picker, "[data-step=sign-in] button.primary")?;
    println!("Desktop journey: opened the system sign-in request");
    when(
        &picker,
        "sign-in recovery controls while approval is pending",
        15,
        "['open', 'copy', 'cancel'].every(action => { const button = document.querySelector(`[data-sign-in-action='${action}']`); return button && !button.disabled && button.getClientRects().length; })",
    )?;
    click(&picker, "[data-sign-in-action=copy]")?;
    when(
        &picker,
        "confirmation that the sign-in link was copied",
        10,
        "document.querySelector('[data-step=sign-in] [role=status]')?.textContent === 'Ссылка скопирована.'",
    )?;
    when(
        &picker,
        "SSO exchange and device permission choices",
        110,
        "(() => { const modes = [...document.querySelectorAll('[data-step=permissions] [data-permission] select')]; return modes.length === 3 && modes.every(mode => mode.value === 'ask' && !mode.disabled) && document.querySelector('#folder-choices')?.hidden; })()",
    )
    .map_err(|error| {
        let picker_state = evaluate(
            &picker,
            "({step: document.querySelector('[data-step]')?.dataset.step, hidden: document.hidden, modes: [...document.querySelectorAll('[data-permission] select')].map(mode => ({value: mode.value, disabled: mode.disabled})), access: document.querySelector('.access-status')?.textContent})",
        );
        format!("{error} (picker: {picker_state:?})")
    })?;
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
        r"document.body?.innerText.includes('Fake agent reply: Desktop journey chat') && (new URLSearchParams(location.search).get('c')?.match(/^agent:[^:]+:(tab-[^:]+)$/)?.[1] ?? location.pathname.match(/\/c\/(tab-[^/]+)$/)?.[1])",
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
        "conversationId": id,
        "onboarding": true,
        "chat": true,
        "browser": true,
        "notificationRequest": delivery,
    }))
}
