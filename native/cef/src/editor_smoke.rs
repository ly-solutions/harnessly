use std::ffi::{CString, c_char, c_void};

use serde_json::json;
use tauri::{Manager, Webview};

use crate::{
    Result,
    cdp::Cdp,
    desktop::on_main,
    smoke::{eval, wait},
};

unsafe extern "C" {
    fn hl_cef_smoke_clipboard(text: *const c_char, write: bool) -> bool;
    fn hl_cef_smoke_menu_key(window: *const c_void, character: u8, code: u16) -> bool;
}

fn clipboard(view: &Webview, text: &str, write: bool) -> Result<bool> {
    let text = CString::new(text)?;
    Ok(on_main(view.app_handle().clone(), move |_| {
        Ok(unsafe { hl_cef_smoke_clipboard(text.as_ptr(), write) })
    })?)
}

fn key(view: &Webview, character: u8, code: u16) -> Result<()> {
    let window = view.window();
    on_main(view.app_handle().clone(), move |_| {
        if unsafe { hl_cef_smoke_menu_key(window.ns_window()?, character, code) } {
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
    key(view, b'q', 12)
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
    key(view, b'v', 9)?;
    let value = format!("{element}.value");
    wait(&format!("{label} Command-V"), || {
        Ok((eval(cdp, None, &value)? == pasted).then_some(()))
    })?;
    key(view, b'a', 0)?;
    let selection = format!("[{element}.selectionStart,{element}.selectionEnd]");
    wait(&format!("{label} Command-A"), || {
        Ok((eval(cdp, None, &selection)? == json!([0, pasted.len()])).then_some(()))
    })?;
    clipboard(view, "", true)?;
    key(view, b'c', 8)?;
    wait(&format!("{label} Command-C"), || {
        Ok(clipboard(view, pasted, false)?.then_some(()))
    })?;

    println!("Passed: {label} AppKit Command-V/C/A");
    Ok(())
}
