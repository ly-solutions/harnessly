use std::ffi::{CString, c_char, c_void};

use serde_json::json;
use tauri::{Manager, Webview};
use tauri_runtime_cef::WebviewCefExt;

use crate::{
    Result,
    cdp::Cdp,
    desktop::on_main,
    smoke::{eval, wait},
};

unsafe extern "C" {
    fn hl_cef_smoke_clipboard(text: *const c_char, write: bool) -> bool;
    fn hl_cef_smoke_menu_key(window: *const c_void, character: u8, code: u16, shift: bool) -> bool;
    fn hl_cef_smoke_window_is_active(window: *const c_void) -> bool;
    fn hl_cef_smoke_content_origin(window: *const c_void, x: *mut f64, y: *mut f64) -> bool;
}

fn clipboard(view: &Webview, text: &str, write: bool) -> Result<bool> {
    let text = CString::new(text)?;
    Ok(on_main(view.app_handle().clone(), move |_| {
        Ok(unsafe { hl_cef_smoke_clipboard(text.as_ptr(), write) })
    })?)
}

pub(crate) fn key(view: &Webview, character: u8, code: u16, shift: bool) -> Result<()> {
    let window = view.window();
    on_main(view.app_handle().clone(), move |_| {
        if unsafe { hl_cef_smoke_menu_key(window.ns_window()?, character, code, shift) } {
            Ok(())
        } else {
            Err(format!(
                "The AppKit menu did not handle Command-{}",
                character as char
            )
            .into())
        }
    })?;
    Ok(())
}

pub(crate) fn quit(view: &Webview) -> Result<()> {
    key(view, b'q', 12, false)
}

pub(crate) fn wait_for_active_window(view: &Webview, label: &str) -> Result<()> {
    wait(
        &format!("the {label} to become the active AppKit window"),
        || {
            let window = view.window();
            let active = on_main(view.app_handle().clone(), move |_| {
                Ok(unsafe { hl_cef_smoke_window_is_active(window.ns_window()?) })
            })?;
            Ok(active.then_some(()))
        },
    )?;
    println!("Passed: the {label} became the active AppKit window");
    Ok(())
}

pub(crate) fn content_origin(view: &Webview) -> Result<(f64, f64)> {
    let window = view.window();
    Ok(on_main(view.app_handle().clone(), move |_| {
        let (mut x, mut y) = (0.0, 0.0);
        if unsafe { hl_cef_smoke_content_origin(window.ns_window()?, &mut x, &mut y) } {
            Ok((x, y))
        } else {
            Err("Cannot locate the AppKit content view on screen".into())
        }
    })?)
}

pub fn verify(view: &Webview, cdp: &Cdp, selector: &str, label: &str) -> Result<()> {
    view.window().show()?;
    view.window().set_focus()?;
    view.set_focus()?;
    let element = format!(
        "document.querySelector({})",
        serde_json::to_string(selector)?
    );
    wait(&format!("{label} editor focus"), || {
        let focused = eval(
            cdp,
            None,
            &format!(
                "(() => {{ const input = {element}; if (!input) return false; input.focus(); return document.hasFocus() && document.activeElement === input; }})()"
            ),
        )?;
        Ok((focused == true).then_some(()))
    })?;
    // Reset only the fixture. The editing shortcuts use the native menu.
    eval(cdp, None, &format!("{element}.value = ''"))?;
    let pasted = "https://clipboard.example/";
    if !clipboard(view, pasted, true)? {
        return Err("Could not seed the macOS clipboard".into());
    }
    eval(
        cdp,
        None,
        &format!(
            r"(() => {{
            const original = {element};
            const events = window.harnesslyEditSmokeEvents = [];
            for (const type of ['paste', 'beforeinput', 'input']) {{
                document.addEventListener(type, event => {{
                    if (events.length < 20) events.push([
                        type, event.target === original,
                        event.clipboardData?.getData('text/plain').length ?? -1,
                        event.inputType ?? '', event.defaultPrevented
                    ]);
                }}, true);
            }}
            window.harnesslyEditSmokeState = () => ({{
                focused: document.hasFocus(),
                active: document.activeElement === {element},
                sameEditor: original === {element},
                valueLength: {element}?.value?.length,
                events
            }});
        }})()"
        ),
    )?;
    key(view, b'v', 9, false)?;
    let value = format!("{element}.value");
    wait(&format!("{label} Command-V"), || {
        Ok((eval(cdp, None, &value)? == pasted).then_some(()))
    })
    .map_err(|error| {
        let state = eval(cdp, None, "window.harnesslyEditSmokeState?.()");
        format!("{error}; paste state: {state:?}")
    })?;
    key(view, b'a', 0, false)?;
    let selection = format!("[{element}.selectionStart,{element}.selectionEnd]");
    wait(&format!("{label} Command-A"), || {
        Ok((eval(cdp, None, &selection)? == json!([0, pasted.len()])).then_some(()))
    })?;
    clipboard(view, "", true)?;
    key(view, b'c', 8, false)?;
    wait(&format!("{label} Command-C"), || {
        Ok(clipboard(view, pasted, false)?.then_some(()))
    })?;

    println!("Passed: {label} AppKit Command-V/C/A");
    eval(cdp, None, &format!("{element}.value = ''"))?;
    let context_paste = "https://context.example/";
    clipboard(view, context_paste, true)?;
    let point = eval(
        cdp,
        None,
        &format!(
            "(() => {{ const r = {element}.getBoundingClientRect(); return [Math.floor(r.x + 10), Math.floor(r.y + r.height / 2)]; }})()"
        ),
    )?;
    let x = point[0]
        .as_i64()
        .ok_or("Missing editor horizontal position")? as i32;
    let y = point[1]
        .as_i64()
        .ok_or("Missing editor vertical position")? as i32;
    let (sent, received) = std::sync::mpsc::channel();
    view.with_cef_webview(move |webview| {
        let _ = sent.send(webview.test_paste_from_context_menu(x, y));
    })?;
    if !received.recv_timeout(std::time::Duration::from_secs(8))? {
        return Err("CEF did not accept the context event".into());
    }
    wait(&format!("{label} context-menu Paste"), || {
        Ok((eval(cdp, None, &value)?.as_str() == Some(context_paste)).then_some(()))
    })?;
    println!("Passed: {label} CEF context-menu Paste");

    Ok(())
}
