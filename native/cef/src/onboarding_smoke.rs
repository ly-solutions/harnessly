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
            .and_then(|()| run(&app, &proof))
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

pub fn start_relaunch(app: &AppHandle, proof: PathBuf) -> Result<()> {
    let ui = view(app, "ui")?;
    let app = app.clone();
    thread::spawn(move || {
        let measure = || -> Result<()> {
            let chat = Cdp::new(ui)?;
            let mut last = Value::Null;
            let document = wait("interactive hub after relaunch", 45, || {
                last = evaluate(
                    &chat,
                    r"(() => {
                        const field = document.querySelector('.hx-composer__input');
                        const nav = performance.getEntriesByType('navigation')[0];
                        return {
                            ready: Boolean(field && !field.disabled && field.getClientRects().length),
                            path: location.pathname, visibility: document.visibilityState,
                            documentReadyMs: performance.now(), responseStartMs: nav?.responseStart,
                            firstPaint: performance.getEntriesByType('paint').map(p => [p.name, p.startTime]),
                            transferBytes: performance.getEntriesByType('resource').reduce((n, r) => n + r.transferSize, 0)
                        };
                    })()",
                )?;
                Ok((last["ready"] == true).then(|| last.clone()))
            }).map_err(|error| format!("{error}, last document: {last}"))?;
            crate::startup_mark("hub_interactive");
            fs::write(proof, serde_json::to_vec(&document)?)?;
            Ok(())
        };
        match measure() {
            Ok(()) => app.exit(0),
            Err(error) => {
                eprintln!("Desktop startup measurement failed: {error}");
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
        Err(error)
            if [
                "timed out",
                "Inspected target navigated or closed",
                "Execution context was destroyed",
            ]
            .iter()
            .any(|reason| error.to_string().contains(reason)) =>
        {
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

fn check_notch_question(chat: &Cdp, hub: &str, workspace: uuid::Uuid, conversation: &str) -> Result<(String, String)> {
    let hub = serde_json::to_string(hub)?;
    let machine = evaluate(chat, &format!(r"(
        async () => {{
            const opened = new URLSearchParams(location.search).get('c')?.match(/^agent:([^:]+):tab-/)?.[1];
            if (opened) return opened;
            const response = await fetch(new URL('/agents/api/v2/machines', {hub}));
            if (!response.ok) return null;
            const machines = await response.json();
            return Array.isArray(machines) && machines.length === 1 ? machines[0].id : null;
        }}
    )()"))?;
    let machine = machine.as_str().ok_or("The hosted chat did not name its runtime")?;
    let device = when(chat, "the current workspace's paired Mac", 20, &format!(r"(
        async () => {{
            const response = await fetch(new URL('/api/me/devices', {hub}));
            if (!response.ok) return null;
            const {{ devices }} = await response.json();
            return devices?.find(device => device.os === 'macos' && device.online)?.id ?? null;
        }}
    )()"))?;
    let device = device.as_str().ok_or("The signed-in workspace did not list its Mac")?;
    send_prompt(chat, "askquestions please")?;
    let question = when(
        chat,
        "the test agent's open question",
        35,
        "document.querySelector('.hx-stage .hx-ask[data-state=open]')?.dataset.questionId ?? null",
    )?;
    let question = question.as_str().ok_or("The question did not expose its ID")?;
    let mut request = json!({
        "version": 1, "workspaceId": workspace, "deviceId": "dv_wrong_owner",
        "machineId": machine, "conversationId": conversation, "questionId": question,
        "opId": uuid::Uuid::new_v4(),
        "answers": [{"i": 0, "choices": [1]}, {"i": 1, "choices": [0, 2]}]
    });
    if crate::xpc::answer_question_for_smoke(request.clone())? {
        return Err("The App accepted an answer for a Mac the workspace does not own".into());
    }
    request["deviceId"] = json!(device);
    if !crate::xpc::answer_question_for_smoke(request)? {
        return Err("The App did not submit the valid notch answer under the owner's session".into());
    }
    when(
        chat,
        "the agent receives both notch answers",
        35,
        "document.body?.innerText.includes('Fake agent reply: got crust Thick and toppings Cheese, Basil')",
    )?;
    println!("Desktop journey: notch answer reached Claude through the workspace owner's session");
    Ok((machine.to_owned(), device.to_owned()))
}

fn check_notch_file(chat: &Cdp, workspace: uuid::Uuid, machine: &str, device: &str, conversation: &str) -> Result<()> {
    use std::{io::Write, os::unix::fs::OpenOptionsExt};

    struct Stage(PathBuf);
    impl Drop for Stage {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    let id = uuid::Uuid::new_v4();
    let root = dirs::data_dir().ok_or("The test runner has no Application Support folder")?;
    let directory = root.join("Harnessly Agent").join("Notch Drops").join(id.to_string().to_uppercase());
    fs::create_dir_all(&directory)?;
    let stage = Stage(directory);
    let name = "notch-attachment-check.txt";
    fs::OpenOptions::new().create_new(true).write(true).mode(0o600)
        .open(stage.0.join(name))?.write_all(b"Notch drop test fixture\n")?;
    let payload = json!({
        "version": 1, "workspaceId": workspace, "deviceId": device, "machineId": machine,
        "conversationId": conversation, "dropId": id, "name": name,
    });
    if !crate::xpc::attach_notch_file_for_smoke(payload)? {
        return Err("The App did not attach the staged file to the selected chat".into());
    }
    let attachment = ".hx-stage .hx-attach[data-status=ready][title='notch-attachment-check.txt']";
    let selector = serde_json::to_string(attachment)?;
    when(chat, "the dropped file uploaded in the selected draft", 40,
         &format!("Boolean(document.querySelector({selector}))"))?;
    click(chat, &format!("{attachment} .hx-attach__x"))?;
    println!("Desktop journey: notch drop reached the selected chat draft through its normal upload flow");
    Ok(())
}

fn run(app: &AppHandle, proof: &std::path::Path) -> Result<Value> {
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
    if std::env::var_os("HARNESSLY_TEST_MAC_PERF").is_some() {
        return crate::performance_smoke::run(app, &ui, &chat, proof);
    }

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
            .and_then(|shell| shell.browser_pane())
            .is_some_and(|pane| pane.browser_is_visible());
        Ok(visible.then_some(id))
    })?;
    println!("Desktop journey: hosted web opened a visible native CEF pane");
    let id = id.as_str().ok_or("Missing chat identifier")?;
    let (machine, device) = check_notch_question(&chat, &hub, workspace_id, id)?;
    check_notch_file(&chat, workspace_id, &machine, &device, id)?;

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
