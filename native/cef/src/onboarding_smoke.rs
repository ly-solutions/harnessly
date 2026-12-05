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
    fs::write(proof.with_extension("pid"), std::process::id().to_string())?;
    let app = app.clone();
    thread::spawn(move || {
        let run = run(&app, &proof)
            .and_then(|report| Ok(fs::write(proof, serde_json::to_vec(&report)?)?));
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
            let profiling = env::var("HARNESSLY_CEF_BENCH_PROFILE").as_deref() == Ok("1");
            if profiling {
                chat.command(None, "Profiler.enable", json!({}))?;
                chat.command(None, "Profiler.start", json!({}))?;
            }
            let interactive = wait("interactive hub after relaunch", 45, || {
                let ready = evaluate(
                    &chat,
                    r"(() => {
                        const field = document.querySelector('.hx-composer__input');
                        return field && !field.disabled && field.getClientRects().length
                            ? performance.now() : null;
                    })()",
                )?;
                Ok(ready.as_f64())
            })?;
            crate::startup_mark("hub_interactive");
            let profile = if profiling {
                Some(chat.command(None, "Profiler.stop", json!({}))?["profile"].clone())
            } else {
                None
            };
            let mut document = evaluate(
                &chat,
                r"(() => {
                    const nav = performance.getEntriesByType('navigation')[0];
                    const resources = performance.getEntriesByType('resource').map(r => {
                        const url = new URL(r.name);
                        const path = url.origin === location.origin ? url.pathname
                            .replace(/[0-9a-f]{8}(-[0-9a-f-]{27})?/ig, ':id')
                            .replace(/tab-[a-z0-9]+/g, 'tab-:id') : '<external>';
                        return [r.initiatorType, path, r.startTime, r.responseStart, r.responseEnd, r.transferSize];
                    });
                    return {
                        path: location.pathname, visibility: document.visibilityState,
                        navigationEpochMs: performance.timeOrigin, responseStartMs: nav?.responseStart,
                        workerStartMs: nav?.workerStart, documentBytes: nav?.transferSize,
                        fetchStartMs: nav?.fetchStart, connectStartMs: nav?.connectStart,
                        connectEndMs: nav?.connectEnd, connectSecureMs: nav?.secureConnectionStart,
                        requestStartMs: nav?.requestStart,
                        deliveryType: nav?.deliveryType, workerMatchedSource: nav?.workerMatchedSourceType,
                        workerFinalSource: nav?.workerFinalSourceType,
                        firstPaint: performance.getEntriesByType('paint').map(p => [p.name, p.startTime]),
                        transferBytes: resources.reduce((n, r) => n + r[5], 0),
                        document: [nav?.responseStart, nav?.responseEnd, nav?.domInteractive, nav?.domComplete],
                        slowest: resources.toSorted((a, b) => (b[4] - b[2]) - (a[4] - a[2])).slice(0, 20),
                        api: resources.filter(r => ['fetch', 'xmlhttprequest'].includes(r[0])).slice(0, 30)
                    };
                })()",
            )?;
            let frames = evaluate(
                &chat,
                r"new Promise(resolve => {
                    const observer = new PerformanceObserver(list => {
                        observer.disconnect();
                        resolve(list.getEntries().map(f => ({
                            start: f.startTime, duration: f.duration, blocking: f.blockingDuration,
                            scripts: f.scripts.map(s => {
                                const url = s.sourceURL && new URL(s.sourceURL, location.href);
                                return [s.invokerType, s.duration, url && url.origin === location.origin ? url.pathname : '',
                                        s.sourceFunctionName, s.sourceCharPosition];
                            })
                        })));
                    });
                    observer.observe({type: 'long-animation-frame', buffered: true});
                    setTimeout(() => { observer.disconnect(); resolve([]); }, 100);
                })",
            )?;
            document["documentReadyMs"] = json!(interactive);
            document["longFrames"] = frames;
            if let Some(profile) = profile {
                document["mainThreadProfile"] = profile;
            }
            if let Ok(mode) = env::var("HARNESSLY_CEF_BENCH_NAV_MODE") {
                wait_for_cached_workspace_shell(&chat)?;
                let expected = serde_json::to_string(&mode)?;
                when(&chat, "the correct navigation strategy controls the workspace", 25, &format!(r"(() => {{
                    const script = navigator.serviceWorker.controller?.scriptURL;
                    return Boolean(script && new URL(script).searchParams.get('bench-shell') === {expected});
                }})()"))?;
                document["workspaceShellReady"] = json!(true);
                if env::var_os("HARNESSLY_CEF_BENCH_PRIME_NAV").is_some() && mode == "http" {
                    let primed = evaluate(&chat, r"(async () => {
                        const nav = performance.getEntriesByType('navigation')[0];
                        const protocol = window.harnesslyWorkspaceProtocol;
                        const reply = await fetch(nav.name, { cache: 'reload', headers: { 'X-Harnessly-Shell-Protocol': protocol } });
                        await reply.arrayBuffer();
                        return reply.ok && reply.headers.get('cache-control')?.includes('stale-while-revalidate');
                    })()")?;
                    if primed != Value::Bool(true) {
                        return Err("The benchmark could not prime its authenticated HTTP cache".into());
                    }
                }
            }
            fs::write(proof, serde_json::to_vec(&document)?)?;
            Ok(())
        };
        match measure() {
            Ok(()) => {
                if env::var_os("HARNESSLY_CEF_BENCH_NETLOG").is_some() {
                    // This is the measurement thread. CEF keeps pumping while
                    // its bounded network trace flushes to disk.
                    thread::sleep(Duration::from_secs(15));
                }
                app.exit(0);
            }
            Err(error) => {
                eprintln!("Desktop startup measurement failed: {error}");
                app.exit(1);
            }
        }
    });
    Ok(())
}

fn check_startup_deep_link(app: &AppHandle, ui: &Webview, chat: &Cdp, id: &str) -> Result<()> {
    let workspace = ui.label().strip_prefix("ui-").ok_or("Missing workspace label")?;
    let machine = evaluate(chat, r"fetch(new URL('api/v2/machines', document.baseURI))
        .then(response => response.json()).then(list => list.length === 1 ? list[0].id : null)")?;
    let machine = machine.as_str().ok_or("Expected the fixture's single machine")?;
    let mut link = url::Url::parse("harnessly://open-workspace")?;
    link.query_pairs_mut()
        .append_pair("workspaceId", workspace)
        .append_pair("machineId", machine)
        .append_pair("conversationId", id);
    let target = crate::desktop::parse_notification_link(&link).ok_or("Could not parse the workspace deep link")?;
    evaluate(chat, "history.replaceState(null, '', document.baseURI)")?;
    crate::desktop::on_main(app.clone(), move |app| crate::desktop::open_notification(app, target))?;
    let expected = serde_json::to_string(id)?;
    when(chat, "deep link reopened the fixture conversation", 35, &format!(r"(() => {{
        const chat = new URLSearchParams(location.search).get('c');
        return (chat?.split(':').at(-1) === {expected} || location.pathname.split('/').at(-1) === {expected}) &&
            document.body?.innerText.includes('Fake agent reply: Desktop journey chat');
    }})()"))?;
    println!("Startup journey: authenticated deep link restored the selected conversation");
    Ok(())
}

fn wait_for_cached_workspace_shell(chat: &Cdp) -> Result<()> {
    let result = when(chat, "the authenticated workspace shell and its active service worker", 20, r"(async () => {
        const documentBuild = document.querySelector('meta[name=harnessly-workspace-build]')?.content;
        const base = new URL(document.baseURI);
        const script = navigator.serviceWorker?.controller?.scriptURL;
        if (!documentBuild || !script || new URL(script).searchParams.get('workspace') !== '1') return false;
        const name = 'hx-app:' + encodeURIComponent(base.pathname) + ':' + documentBuild;
        const cache = await caches.open(name);
        const shell = await cache.match(new URL('_workspace-shell', base).href);
        return shell?.headers.get('X-Harnessly-Workspace-Build') === documentBuild;
    })()");
    if result.is_err() {
        let diagnostics = evaluate(chat, r"(async () => {
            const base = new URL(document.baseURI);
            const config = document.querySelector('meta[name=harnessly-workspace-config]')?.content;
            const build = document.querySelector('meta[name=harnessly-workspace-build]')?.content;
            const service = navigator.serviceWorker;
            const out = { path: location.pathname, base: base.pathname, config, build, secure: isSecureContext,
                protocol: window.harnesslyWorkspaceProtocol, apis: [Boolean(service), Boolean(globalThis.caches)] };
            if (!service) return out;
            const reg = await service.getRegistration(base.href);
            const describe = (worker) => worker && [new URL(worker.scriptURL).search, worker.state];
            out.registration = reg && [describe(reg.installing), describe(reg.waiting), describe(reg.active), describe(service.controller)];
            if (globalThis.caches) {
                out.caches = await Promise.all((await caches.keys()).map(async (name) =>
                    [name, (await (await caches.open(name)).keys()).length]));
            }
            const script = new URL('sw.js?workspace=1', base);
            if (out.protocol) script.searchParams.set('shell', out.protocol);
            const reply = (path) => fetch(path).then(r => [r.status, r.headers.get('content-type'), r.headers.get('x-harnessly-workspace-build')])
                .catch(e => String(e));
            out.resources = await Promise.all([reply(script), reply(new URL('./', base)), reply(config || base)]);
            out.retry = await Promise.race([service.register(script, {scope: base.pathname}).then(r => r.scope, e => String(e)),
                new Promise(resolve => setTimeout(() => resolve('timed out'), 3000))]);
            return out;
        })()");
        eprintln!("Workspace shell diagnostics: {diagnostics:?}");
    }
    result.map(|_| ())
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
    const FIELD: &str = "document.querySelector('.hx-stage .hx-composer__input')";
    when(
        chat,
        "an enabled chat input",
        20,
        &format!(
            "(() => {{ const field = {FIELD}; return Boolean(field && !field.disabled); }})()"
        ),
    )?;
    evaluate(
        chat,
        &format!("(() => {{ const field = {FIELD}; field.focus(); field.select(); }})()"),
    )?;
    chat.command(None, "Input.insertText", json!({"text": prompt}))?;
    let expected = serde_json::to_string(prompt)?;
    when(
        chat,
        "the composer received the full prompt",
        15,
        &format!("{FIELD}?.value === {expected}"),
    )?;
    let position = when(
        chat,
        "the visible Send button can receive a click",
        25,
        r"(async () => {
            const candidate = () => {
                for (const button of document.querySelectorAll('.hx-stage .hx-composer button:has([data-i=arrow-up])')) {
                    if (button.disabled || button.getAttribute('aria-busy') === 'true') continue;
                    const rect = button.getBoundingClientRect();
                    const x = Math.round(rect.left + rect.width / 2);
                    const y = Math.round(rect.top + rect.height / 2);
                    if (button.contains(document.elementFromPoint(x, y))) return {button, x, y};
                }
                return null;
            };
            const first = candidate();
            if (!first) return false;
            await new Promise(requestAnimationFrame);
            const next = candidate();
            if (!next || next.button !== first.button || next.x !== first.x || next.y !== first.y) return false;
            window.__desktopJourneySendClicked = false;
            next.button.addEventListener('click', event => { window.__desktopJourneySendClicked = event.isTrusted; }, {once: true});
            return [next.x, next.y];
        })()",
    )
    .map_err(|error| {
        let state = evaluate(chat, r"(() => ({
            path: location.pathname,
            focused: document.hasFocus(),
            draftLength: document.querySelector('.hx-stage .hx-composer__input')?.value.length,
            sendStatus: document.querySelector('.hx-composer__send-status')?.textContent?.trim(),
            toast: document.querySelector('.hx-toast__text')?.textContent?.trim(),
            buttons: Array.from(document.querySelectorAll('.hx-stage .hx-composer button:has([data-i=arrow-up])'), button => {
                const {left, top, width, height} = button.getBoundingClientRect();
                const at = document.elementFromPoint(left + width / 2, top + height / 2);
                return {disabled: button.disabled, busy: button.getAttribute('aria-busy'), width, height,
                    coveredBy: at && !button.contains(at) ? `${at.tagName}.${at.className}` : null};
            })
        }))()"
        );
        format!("{error} (send state: {state:?})")
    })?;
    let x = position[0]
        .as_i64()
        .ok_or("Missing Send button x coordinate")?;
    let y = position[1]
        .as_i64()
        .ok_or("Missing Send button y coordinate")?;
    for (event, buttons) in [("mousePressed", 1), ("mouseReleased", 0)] {
        chat.command(
            None,
            "Input.dispatchMouseEvent",
            json!({"type": event, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1}),
        )?;
    }
    when(
        chat,
        "Send received the trusted click",
        10,
        "window.__desktopJourneySendClicked === true",
    )?;
    Ok(())
}

fn exercise_chat_voice(chat: &Cdp) -> Result<()> {
    evaluate(
        chat,
        r"(() => {
            window.voiceFixtureStatus = {};
            const devices = navigator.mediaDevices;
            const capture = devices.getUserMedia.bind(devices);
            devices.getUserMedia = (...args) => {
                window.voiceFixtureStatus.capture = 'started';
                return capture(...args).then(stream => {
                    window.voiceFixtureStatus.capture = stream.getAudioTracks().map(track => ({
                        ready: track.readyState, muted: track.muted
                    }));
                    return stream;
                }, error => {
                    window.voiceFixtureStatus.capture = error.name;
                    throw error;
                });
            };
            const play = HTMLMediaElement.prototype.play;
            HTMLMediaElement.prototype.play = function (...args) {
                if (this instanceof HTMLAudioElement && this.srcObject instanceof MediaStream) {
                    window.voiceFixtureAudio = this;
                }
                return play.apply(this, args).catch(error => {
                    window.voiceFixtureStatus.playback = error.name;
                    throw error;
                });
            };
        })()",
    )?;
    let position = when(
        chat,
        "an enabled chat voice button",
        25,
        r"(() => {
            const button = document.querySelector('.hx-stage .hx-voice-btn');
            if (!button || button.disabled || button.hasAttribute('data-off')) return false;
            const rect = button.getBoundingClientRect();
            const x = Math.round(rect.left + rect.width / 2);
            const y = Math.round(rect.top + rect.height / 2);
            return button.contains(document.elementFromPoint(x, y)) ? [x, y] : false;
        })()",
    )?;
    for event in ["mousePressed", "mouseReleased"] {
        chat.command(
            None,
            "Input.dispatchMouseEvent",
            json!({"type": event, "x": position[0], "y": position[1], "button": "left", "clickCount": 1}),
        )?;
    }
    when(
        chat,
        "the hosted voice mode playing the provider's WebRTC reply",
        30,
        r"(() => {
            const audio = window.voiceFixtureAudio;
            return Boolean(audio && audio.currentTime > 0.1 && !audio.paused && !audio.muted);
        })()",
    )
    .map_err(|error| {
        let state = evaluate(
            chat,
            r"({
            status: window.voiceFixtureStatus,
            audioTime: window.voiceFixtureAudio?.currentTime,
            pressed: document.querySelector('.hx-voice-btn')?.getAttribute('aria-pressed'),
            requests: performance.getEntriesByType('resource').filter(entry =>
                new URL(entry.name).pathname.includes('/voice/live')
            ).map(entry => [new URL(entry.name).pathname, entry.responseStatus])
        })",
        );
        format!("{error} (voice: {state:?})")
    })?;
    evaluate(chat, "window.dispatchEvent(new Event('hx-voice-end'))")?;
    println!("Desktop journey: the hosted chat started voice and played real audio");
    Ok(())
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
    let picker = Cdp::new(picker_view.clone())
        .map_err(|error| format!("Attach to the local picker: {error}"))?;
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
        "SSO exchange and device permission choices",
        110,
        "document.querySelectorAll('[data-step=permissions] button[data-permission]').length === 3",
    )?;
    let clipboard = env::var_os("HARNESSLY_CEF_JOURNEY_CLIPBOARD").is_some();
    if clipboard {
        crate::editor_smoke::wait_for_active_window(
            &picker_view,
            "workspace picker after browser return",
        )?;
    }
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
    if clipboard {
        crate::editor_smoke::wait_for_active_window(&ui, "hosted workspace after opening")?;
        crate::editor_smoke::verify(&ui, &chat, ".hx-stage .hx-composer__input", "chat composer")?;
    }
    evaluate(
        &chat,
        r"(() => {
            window.__desktopJourneyToasts = [];
            new MutationObserver(() => {
                for (const toast of document.querySelectorAll('.hx-toast__text')) {
                    const text = toast.textContent.trim().slice(0, 160);
                    const history = window.__desktopJourneyToasts;
                    if (text && !history.includes(text) && history.length < 8) history.push(text);
                }
            }).observe(document.body, { childList: true, subtree: true });
            return true;
        })()",
    )?;
    send_prompt(&chat, "Desktop journey chat")?;
    let id = when(
        &chat,
        "created conversation with an agent reply",
        110,
        r"document.body?.innerText.includes('Fake agent reply: Desktop journey chat') && (new URLSearchParams(location.search).get('c')?.match(/^agent:[^:]+:(tab-[^:]+)$/)?.[1] ?? location.pathname.match(/\/c\/(tab-[^/]+)$/)?.[1])",
    )
    .map_err(|error| {
        let state = evaluate(
            &chat,
            r"({ path: location.pathname, hasConversation: new URLSearchParams(location.search).has('c'),
                draftLength: document.querySelector('.hx-stage .hx-composer__input')?.value.length,
                creating: document.querySelector('.hx-dock')?.dataset.creating,
                dockNotice: document.querySelector('.hx-dockbar__title')?.textContent?.trim(),
                toasts: window.__desktopJourneyToasts,
                create: performance.getEntriesByType('resource').filter(entry =>
                    new URL(entry.name).pathname.endsWith('/cmd/conversation.create')
                ).map(entry => entry.responseStatus) })",
        );
        format!("{error} (composer: {state:?})")
    })?;
    println!("Desktop journey: chat answered through the real hub and runtime");
    if clipboard && env::var_os("HARNESSLY_CEF_JOURNEY_CLIPBOARD_ONLY").is_some() {
        return Ok(json!({ "clipboard": true, "chat": true }));
    }
    let with_voice = env::var_os("HARNESSLY_CEF_JOURNEY_VOICE").is_some();
    if with_voice {
        exercise_chat_voice(&chat)?;
    }
    if std::env::var_os("HARNESSLY_TEST_MAC_PERF").is_some() {
        if env::var_os("HARNESSLY_TEST_MAC_STARTUP_CHROMIUM_TRACE").is_some() {
            check_startup_deep_link(app, &ui, &chat, id.as_str().ok_or("Missing chat identifier")?)?;
            let state = if wait_for_cached_workspace_shell(&chat).is_ok() { "ready" } else { "unavailable" };
            fs::write(proof.with_extension("shell"), state)?;
        }
        return crate::performance_smoke::run(app, &ui, &chat, proof);
    }

    let id = id.as_str().ok_or("Missing chat identifier")?;
    let question_workspace = app
        .state::<crate::desktop::DesktopState>()
        .lock().unwrap().active
        .ok_or("Missing active chat workspace")?;
    let (machine, device) = check_notch_question(&chat, &hub, question_workspace, id)?;
    check_notch_file(&chat, question_workspace, &machine, &device, id)?;

    let external = env::var("HARNESSLY_CEF_TEST_EXTERNAL_PAGE").ok();
    let external_origin = if let Some(external) = external {
        let cdp = Cdp::new(view(app, "pane")?)?;
        let origin = url::Url::parse(&external)?.origin().ascii_serialization();
        let expected = serde_json::to_string(&origin)?;
        when(
            &cdp,
            "external HTTPS page opened by the conversation's CLI",
            60,
            &format!(
                "location.origin === {expected} && document.readyState === 'complete' && Boolean(document.title && document.body?.innerText.trim()) && typeof window.harnessly === 'undefined' && typeof window.ipc === 'undefined'"
            ),
        ).map_err(|error| {
            let position = evaluate(&cdp, "({origin:location.origin,title:document.title,state:document.readyState})");
            format!("{error}, native pane: {position:?}")
        })?;
        println!("Desktop journey: the CLI opened {origin} in the native pane");
        Some(origin)
    } else {
        if evaluate(&chat, "Boolean(document.querySelector('.hx-pane .hx-tl'))")? != json!(true) {
            click(&chat, "button.hx-header__tools[aria-pressed=false]")?;
        }
        click(&chat, ".hx-tl button[id$='-agent-browser']")?;
        None
    };
    when(
        &chat,
        "native browser selector",
        20,
        "Boolean(document.querySelector('.hx-native-browser'))",
    )?;
    if external_origin.is_none()
        && evaluate(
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
        "(() => { const field = document.querySelector('.hx-native-browser__body input'); field.focus(); field.select(); })()",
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
        "onboarding": true,
        "chat": true,
        "clipboard": clipboard,
        "voice": with_voice,
        "browser": true,
        "externalPage": external_origin,
        "notificationRequest": delivery,
    }))
}
