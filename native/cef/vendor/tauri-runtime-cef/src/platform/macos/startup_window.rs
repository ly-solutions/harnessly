// Copyright 2019-2024 Tauri Programme within The Commons Conservancy
// SPDX-License-Identifier: Apache-2.0
// SPDX-License-Identifier: MIT

use std::{ffi::c_void, time::Duration};

use objc2::rc::Retained;
use tauri_runtime::{Error, Result};
use winit::{
  application::ApplicationHandler,
  dpi::LogicalSize,
  event::WindowEvent,
  event_loop::{ActiveEventLoop, EventLoop, pump_events::EventLoopExtPumpEvents},
  window::{Window, WindowAttributes, WindowId},
};

pub(crate) struct StartupWindow {
  label: String,
  title: String,
  size: (f64, f64),
  minimum: (f64, f64),
  prepare: Box<dyn FnOnce(*mut c_void) + Send + Sync>,
}

pub(crate) type PreparedStartupWindow = (String, Box<dyn Window>);

impl StartupWindow {
  pub(crate) fn new(
    label: String,
    title: String,
    size: (f64, f64),
    minimum: (f64, f64),
    prepare: impl FnOnce(*mut c_void) + Send + Sync + 'static,
  ) -> Self {
    Self {
      label,
      title,
      size,
      minimum,
      prepare: Box::new(prepare),
    }
  }

  pub(crate) fn build(self, event_loop: &mut EventLoop) -> Result<PreparedStartupWindow> {
    let mut launch = Launch {
      window: Some(self),
      prepared: None,
    };
    // Winit 0.31 creates native surfaces inside callbacks. End this first
    // iteration without closing the surface so normal run_app emits Ready.
    event_loop.pump_app_events(Some(Duration::ZERO), &mut launch);
    launch
      .prepared
      .ok_or_else(|| Error::CreateWindow("AppKit did not start".into()))?
  }
}

struct Launch {
  window: Option<StartupWindow>,
  prepared: Option<Result<PreparedStartupWindow>>,
}

impl ApplicationHandler for Launch {
  fn can_create_surfaces(&mut self, event_loop: &dyn ActiveEventLoop) {
    if let Some(window) = self.window.take() {
      let attributes = WindowAttributes::default()
        .with_title(window.title)
        .with_surface_size(LogicalSize::new(window.size.0, window.size.1))
        .with_min_surface_size(LogicalSize::new(window.minimum.0, window.minimum.1))
        .with_visible(false);
      self.prepared = Some(
        event_loop
          .create_window(attributes)
          .map(|native| {
            let nswindow = super::nswindow(native.as_ref());
            (window.prepare)(Retained::as_ptr(&nswindow).cast_mut().cast());
            native.set_visible(true);
            nswindow.displayIfNeeded();
            (window.label, native)
          })
          .map_err(|error| Error::CreateWindow(Box::new(error))),
      );
    }
    event_loop.exit();
  }

  fn window_event(&mut self, _loop: &dyn ActiveEventLoop, _window: WindowId, _event: WindowEvent) {}
}
