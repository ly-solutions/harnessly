use std::{cell::RefCell, ptr::NonNull};

use block2::RcBlock;
use objc2::{MainThreadMarker, rc::Retained, runtime::AnyObject};
use objc2_app_kit::{NSEvent, NSEventMask, NSWindow};
use tauri::Window;

use crate::{Result, cdp::InputOwner};

thread_local! {
    static MONITOR: RefCell<Option<Retained<AnyObject>>> = const { RefCell::new(None) };
}

fn window_number(window: &Window) -> Result<isize> {
    // Tauri provides an NSWindow owned by the active app. Read it on the main thread.
    let native = unsafe { &*window.ns_window()?.cast::<NSWindow>() };
    Ok(native.windowNumber())
}

pub fn install(window: &Window, owner: InputOwner) -> Result<()> {
    install_on_panel(window, owner, |x, y, width, height| {
        x >= crate::hub_width(width) && x < width && y >= 0.0 && y < height
    })
}

pub fn install_on_panel(
    window: &Window,
    owner: InputOwner,
    hits_panel: impl Fn(f64, f64, f64, f64) -> bool + 'static,
) -> Result<()> {
    let number = window_number(window)?;
    let mtm = MainThreadMarker::new().ok_or("Install AppKit event monitor on the main thread")?;
    let handler = RcBlock::new(move |event: NonNull<NSEvent>| {
        // AppKit runs local event monitors on the main thread and owns this event.
        let mouse = unsafe { event.as_ref() };
        if number == mouse.windowNumber()
            && let Some(view) = mouse.window(mtm).and_then(|window| window.contentView())
        {
            let point = mouse.locationInWindow();
            let size = view.bounds().size;
            if hits_panel(point.x, size.height - point.y, size.width, size.height) {
                owner.human();
            }
        }
        event.as_ptr()
    });
    let flags =
        NSEventMask::LeftMouseDown | NSEventMask::RightMouseDown | NSEventMask::OtherMouseDown;
    // The block returns the live event borrowed from AppKit, without replacing it.
    let monitor = unsafe { NSEvent::addLocalMonitorForEventsMatchingMask_handler(flags, &handler) }
        .ok_or("Could not install the browser input monitor")?;
    MONITOR.with_borrow_mut(|slot| {
        if let Some(old) = slot.replace(monitor) {
            // This token came from addLocalMonitor above.
            unsafe { NSEvent::removeMonitor(&old) };
        }
    });
    Ok(())
}

#[cfg(feature = "smoke")]
pub fn post_test_click(window: &Window) -> Result<()> {
    use objc2_app_kit::{NSApplication, NSEventModifierFlags, NSEventType};
    use objc2_foundation::NSPoint;

    let mtm = MainThreadMarker::new().ok_or("AppKit event injection requires the main thread")?;
    let number = window_number(window)?;
    let app = NSApplication::sharedApplication(mtm);
    for kind in [NSEventType::LeftMouseDown, NSEventType::LeftMouseUp] {
        let event = NSEvent::mouseEventWithType_location_modifierFlags_timestamp_windowNumber_context_eventNumber_clickCount_pressure(
            kind, NSPoint::new(900.0, 100.0), NSEventModifierFlags::empty(), 0.0, number, None, 0, 1, 0.0,
        )
        .ok_or("Could not create the AppKit smoke event")?;
        app.postEvent_atStart(&event, false);
    }
    Ok(())
}
