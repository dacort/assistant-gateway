// swift-tools-version: 6.1
import PackageDescription

let package = Package(
    name: "AssistantGatewayMac",
    platforms: [.macOS("15.1")],
    dependencies: [
        .package(url: "https://github.com/mattt/TopoText.git", exact: "0.4.1"),
        .package(path: "BrowserKit"),
    ],
    targets: [
        // Everything that doesn't need a window: the connection and the tools.
        .target(name: "HelperCore", dependencies: [.product(name: "TopoText", package: "TopoText")]),
        .executableTarget(name: "AssistantGateway", dependencies: ["HelperCore", "BrowserKit"], path: "Sources/App"),
        .testTarget(name: "HelperCoreTests", dependencies: ["HelperCore"]),
    ]
)
