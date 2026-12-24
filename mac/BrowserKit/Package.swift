// swift-tools-version:6.0
import PackageDescription

let package = Package(
    name: "BrowserKit",
    platforms: [.macOS("15.1")],
    products: [.library(name: "BrowserKit", targets: ["BrowserKit"])],
    targets: [
        .target(name: "BrowserKit"),
        // Local test pages and the server for them. A separate executable because a sandboxed
        // app without network.server can't listen, and that is how the harness has to run.
        .target(name: "BrowserFixtures"),
        .executableTarget(name: "browserkit-fixtures", dependencies: ["BrowserFixtures"]),
        .executableTarget(name: "browserkit-harness", dependencies: ["BrowserKit"]),
        .testTarget(name: "BrowserKitTests", dependencies: ["BrowserKit", "BrowserFixtures"]),
    ]
)
