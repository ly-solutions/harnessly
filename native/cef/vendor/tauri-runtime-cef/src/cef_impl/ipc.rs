// Copyright 2019-2024 Tauri Programme within The Commons Conservancy
// SPDX-License-Identifier: Apache-2.0
// SPDX-License-Identifier: MIT

use std::{cell::RefCell, collections::HashMap, sync::{Arc, Mutex}};

use cef::*;
use tauri_runtime::{UserEvent, webview::DetachedWebview};

use crate::{
  cef_impl::client::TauriCefBrowserClient, runtime::CefRuntime, webview::CefWebviewDispatcher,
};

const IPC_MESSAGE_NAME: &str = "tauri:ipc";
pub(crate) const IPC_ORIGIN_KEY: &str = "harnessly-ipc-origin";
pub(crate) const IPC_PRELOAD_KEY: &str = "harnessly-ipc-preload";

struct TrustedIpc {
  origin: String,
  preload: Option<String>,
}

thread_local! {
  static IPC_WEBVIEWS: RefCell<HashMap<i32, TrustedIpc>> = RefCell::new(HashMap::new());
}
const IPC_POST_MESSAGE_FUNCTION: &str = "postMessage";

pub(crate) type IpcHandler<T> =
  dyn Fn(DetachedWebview<T, CefRuntime<T>>, http::Request<String>) + Send;

wrap_v8_handler! {
  struct IpcPostMessageV8Handler;

  impl V8Handler {
    fn execute(
      &self,
      name: Option<&CefString>,
      _object: Option<&mut V8Value>,
      arguments: Option<&[Option<V8Value>]>,
      retval: Option<&mut Option<V8Value>>,
      exception: Option<&mut CefString>,
    ) -> std::os::raw::c_int {
      let Some(name) = name else {
        return 0;
      };
      if name.to_string() != IPC_POST_MESSAGE_FUNCTION {
        return 0;
      }

      let Some(message) = arguments
        .filter(|arguments| arguments.len() == 1)
        .and_then(|arguments| arguments[0].as_ref())
        .filter(|argument| argument.is_string() != 0)
      else {
        if let Some(exception) = exception {
          *exception = CefString::from("window.ipc.postMessage expects a string argument");
        }
        return 1;
      };

      let Some(context) = v8_context_get_current_context() else {
        return 1;
      };
      let Some(frame) = context.frame().filter(|frame| frame.is_main() != 0) else {
        return 1;
      };

      let body = CefString::from(&message.string_value()).to_string();
      let mut process_message = process_message_create(Some(&CefString::from(IPC_MESSAGE_NAME)));
      if let Some(args) = process_message
        .as_ref()
        .and_then(ProcessMessage::argument_list)
      {
        args.set_string(0, Some(&CefString::from(body.as_str())));
        frame.send_process_message(ProcessId::BROWSER, process_message.as_mut());
      }

      if let Some(retval) = retval {
        *retval = v8_value_create_undefined();
      }
      1
    }
  }
}

fn install_ipc_post_message(context: Option<&mut V8Context>) {
  let Some(window) = context.and_then(|context| context.global()) else {
    return;
  };
  let attributes = sys::cef_v8_propertyattribute_t(
    [
      sys::cef_v8_propertyattribute_t::V8_PROPERTY_ATTRIBUTE_READONLY,
      sys::cef_v8_propertyattribute_t::V8_PROPERTY_ATTRIBUTE_DONTENUM,
      sys::cef_v8_propertyattribute_t::V8_PROPERTY_ATTRIBUTE_DONTDELETE,
    ]
    .into_iter()
    .fold(0, |acc, attr| acc | attr.0),
  )
  .into();
  let Some(mut ipc) = v8_value_create_object(None, None) else {
    return;
  };
  let mut handler = IpcPostMessageV8Handler::new();
  let post_message_name = CefString::from(IPC_POST_MESSAGE_FUNCTION);
  let Some(mut post_message) =
    v8_value_create_function(Some(&post_message_name), Some(&mut handler))
  else {
    return;
  };
  ipc.set_value_bykey(
    Some(&post_message_name),
    Some(&mut post_message),
    attributes,
  );
  window.set_value_bykey(Some(&CefString::from("ipc")), Some(&mut ipc), attributes);
}

wrap_render_process_handler! {
  pub struct TauriRenderProcessHandler;

  impl RenderProcessHandler {
    fn on_browser_created(
      &self,
      browser: Option<&mut Browser>,
      extra_info: Option<&mut DictionaryValue>,
    ) {
      if let (Some(browser), Some(info)) = (browser, extra_info) {
        let origin = CefString::from(&info.string(Some(&CefString::from(IPC_ORIGIN_KEY))))
          .to_string();
        if !origin.is_empty() {
          let preload = CefString::from(&info.string(Some(&CefString::from(IPC_PRELOAD_KEY))))
            .to_string();
          let trusted = TrustedIpc {
            origin,
            preload: (!preload.is_empty()).then_some(preload),
          };
          IPC_WEBVIEWS.with_borrow_mut(|views| views.insert(browser.identifier(), trusted));
        }
      }
    }

    fn on_browser_destroyed(&self, browser: Option<&mut Browser>) {
      if let Some(browser) = browser {
        IPC_WEBVIEWS.with_borrow_mut(|views| views.remove(&browser.identifier()));
      }
    }

    fn on_context_created(
      &self,
      browser: Option<&mut Browser>,
      frame: Option<&mut Frame>,
      context: Option<&mut V8Context>,
    ) {
      let (Some(browser), Some(frame)) = (browser, frame.filter(|frame| frame.is_main() != 0))
      else { return };
      let Ok(url) = url::Url::parse(&CefString::from(&frame.url()).to_string()) else { return };
      let origin = url.origin().ascii_serialization();
      let trusted = IPC_WEBVIEWS.with_borrow(|views| {
        views.get(&browser.identifier())
          .filter(|view| view.origin == origin)
          .map(|view| view.preload.clone())
      });
      if let Some(preload) = trusted
        && let Some(context) = context
      {
        install_ipc_post_message(Some(&mut *context));
        if let Some(source) = preload {
          let mut result = None;
          let mut error = None;
          if context.eval(
            Some(&CefString::from(source.as_str())),
            None,
            1,
            Some(&mut result),
            Some(&mut error),
          ) == 0 {
            eprintln!("CEF could not initialize the trusted main frame");
          }
        }
      }
    }
  }
}

pub(crate) fn on_process_message_received<T: UserEvent>(
  client: &TauriCefBrowserClient<T>,
  frame: Option<&mut Frame>,
  source_process: ProcessId,
  message: Option<&mut ProcessMessage>,
) -> std::os::raw::c_int {
  if source_process != ProcessId::RENDERER {
    return 0;
  }
  let Some(message) = message else {
    return 0;
  };
  if CefString::from(&message.name()).to_string() != IPC_MESSAGE_NAME {
    return 0;
  }
  let Some(handler) = client.handlers.ipc_handler.as_ref() else {
    return 1;
  };
  let Some(args) = message.argument_list() else {
    return 1;
  };

  let Some(frame) = frame.filter(|frame| frame.is_main() != 0) else {
    return 1;
  };
  // Trust the browser-side frame, never URL data supplied by the renderer.
  let url = CefString::from(&frame.url()).to_string();
  let Ok(parsed_url) = url::Url::parse(&url) else {
    return 1;
  };
  if client.handlers.ipc_origin.as_ref() != Some(&parsed_url.origin()) {
    return 1;
  }
  let body = CefString::from(&args.string(0)).to_string();

  if let Ok(request) = http::Request::builder().uri(url).body(body) {
    handler(
      DetachedWebview {
        label: client.label.clone(),
        dispatcher: CefWebviewDispatcher {
          window_id: Arc::new(Mutex::new(client.window_id)),
          webview_id: client.webview_id,
          context: client.context.clone(),
        },
      },
      request,
    );
  }
  1
}
