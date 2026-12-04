fn main() {
    let commands = &[
        "bridge_ready",
        "bridge_call",
        "desktop_bootstrap",
        "desktop_add_workspace",
        "desktop_sign_in",
        "desktop_sign_in_action",
        "desktop_open_workspace",
        "desktop_remove_workspace",
        "desktop_access",
        "desktop_install_app",
    ];
    tauri_build::try_build(
        tauri_build::Attributes::new()
            .app_manifest(tauri_build::AppManifest::new().commands(commands)),
    )
    .expect("build Tauri app manifest");

    #[cfg(target_os = "macos")]
    build_xpc();
}

#[cfg(target_os = "macos")]
fn build_xpc() {
    use std::{env, path::PathBuf, process::Command};

    for source in [
        "macos/DesktopAgent.swift",
        "macos/StartupWindow.swift",
        "macos/DesktopInstallation.swift",
        "macos/DesktopLegacyAgent.swift",
        "macos/DesktopAgent.h",
        "macos/Microphone.swift",
        "../bridge/AgentXPCSigning.swift",
        "../bridge/AgentXPC.gen.h",
    ] {
        println!("cargo:rerun-if-changed={source}");
    }
    let out = PathBuf::from(env::var_os("OUT_DIR").expect("OUT_DIR"));
    let arch = match env::var("CARGO_CFG_TARGET_ARCH").as_deref() {
        Ok("aarch64") => "arm64",
        Ok("x86_64") => "x86_64",
        _ => panic!("Unsupported macOS architecture"),
    };
    let mut swift = Command::new("xcrun");
    swift.args([
        "swiftc",
        "-target",
        &format!("{arch}-apple-macosx14.0"),
        "-swift-version",
        "5",
        "-O",
        "-parse-as-library",
        "-emit-library",
        "-static",
        "-module-name",
        "HarnesslyDesktopAgent",
        "-import-objc-header",
        "macos/DesktopAgent.h",
        "macos/DesktopAgent.swift",
        "macos/StartupWindow.swift",
        "macos/Microphone.swift",
        "macos/DesktopInstallation.swift",
        "macos/DesktopLegacyAgent.swift",
        "../bridge/AgentXPCSigning.swift",
    ]);
    println!("cargo:rerun-if-changed=macos/EditorSmoke.swift");
    if env::var_os("CARGO_FEATURE_SMOKE").is_some() {
        swift.args(["-D", "HARNESSLY_INSTALL_SMOKE", "macos/EditorSmoke.swift"]);
    }
    let status = swift
        .arg("-o")
        .arg(out.join("libharnessly_desktop_agent.a"))
        .status()
        .expect("run Swift compiler");
    assert!(status.success(), "build the app-side XPC client");
    println!("cargo:rerun-if-changed=macos/SparkleUpdates.m");
    let update_object = out.join("sparkle-updates.o");
    let mut clang = Command::new("xcrun");
    clang.args([
        "clang",
        "-target",
        &format!("{arch}-apple-macosx14.0"),
        "-fobjc-arc",
        "-c",
        "macos/SparkleUpdates.m",
    ]);
    if env::var_os("CARGO_FEATURE_SMOKE").is_some() {
        clang.arg("-DHARNESSLY_SPARKLE_SMOKE=1");
    }
    let status = clang
        .arg("-o")
        .arg(&update_object)
        .status()
        .expect("run Objective-C compiler");
    assert!(status.success(), "build the Sparkle app integration");
    println!("cargo:rustc-link-arg={}", update_object.display());
    swift_rs::SwiftLinker::new("14.0").link();
    println!("cargo:rustc-link-search=native={}", out.display());
    println!("cargo:rustc-link-lib=static=harnessly_desktop_agent");
    for framework in [
        "AppKit",
        "AVFoundation",
        "CoreServices",
        "Foundation",
        "Security",
        "ServiceManagement",
        "UserNotifications",
    ] {
        println!("cargo:rustc-link-lib=framework={framework}");
    }
}
