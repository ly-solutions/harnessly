// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "AgentNotch",
    platforms: [.macOS(.v14)],
    products: [.library(name: "AgentNotch", targets: ["AgentNotch"])],
    targets: [
        .target(name: "AgentNotch", resources: [.process("Resources")]),
        .testTarget(name: "AgentNotchTests", dependencies: ["AgentNotch"]),
    ]
)
