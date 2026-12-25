// swift-tools-version: 6.1
import PackageDescription

let package = Package(
    name: "AssistantGatewayMac",
    platforms: [.macOS("15.1")],
    dependencies: [
        .package(url: "https://github.com/mattt/TopoText.git", exact: "0.4.1"),
        .package(url: "https://github.com/mattt/Madrid.git", exact: "0.6.0"),
        .package(path: "BrowserKit"),
    ],
    targets: [
        // Everything that doesn't need a window: the connection and the tools.
        .target(name: "HelperCore", dependencies: [
            .product(name: "TopoText", package: "TopoText"),
            .product(name: "TypedStream", package: "Madrid"),
        ]),
        .executableTarget(name: "AssistantGateway", dependencies: ["HelperCore", "BrowserKit"], path: "Sources/App"),
        .testTarget(name: "HelperCoreTests", dependencies: ["HelperCore"]),
    ]
)
