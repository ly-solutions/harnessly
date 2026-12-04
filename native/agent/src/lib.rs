#![cfg(any(target_os = "macos", test))]

#[path = "../../src/device_link.rs"]
#[allow(dead_code)]
mod device_link;
#[path = "../../bridge/agent_xpc.gen.rs"]
mod wire;

mod files;
mod protocol;
mod workspace;

#[cfg(all(target_os = "macos", not(test)))]
mod mac;

#[cfg(any(target_os = "macos", test))]
mod local_mcp;

#[cfg(target_os = "macos")]
mod runtime;

#[cfg(target_os = "macos")]
mod keychain {
    pub const SERVICE: &str = "ru.harnessly.desktop.agent";
}
