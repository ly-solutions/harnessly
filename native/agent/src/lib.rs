#![cfg(any(target_os = "macos", test))]

#[path = "../../src/device_link.rs"]
#[allow(dead_code)]
mod device_link;
#[path = "../../bridge/agent_xpc.gen.rs"]
mod wire;

#[cfg(any(all(target_os = "macos", not(test)), test))]
mod claude_search;
mod files;
mod protocol;
mod workspace;

#[cfg(all(target_os = "macos", not(test)))]
mod mac;

#[cfg(any(target_os = "macos", test))]
mod local_mcp;

#[cfg(any(target_os = "macos", test))]
#[allow(dead_code)]
mod remote;

#[cfg(any(target_os = "macos", test))]
#[allow(dead_code)]
mod runtime;

#[cfg(target_os = "macos")]
mod keychain {
    pub const SERVICE: &str = "ru.harnessly.desktop.agent";
}

#[cfg(test)]
mod tests {
    #[test]
    fn wss_client_has_a_tls_crypto_provider() {
        // tokio-tungstenite calls this builder on its native-roots WSS path.
        let _ = rustls::ClientConfig::builder()
            .with_root_certificates(rustls::RootCertStore::empty())
            .with_no_client_auth();
    }
}
