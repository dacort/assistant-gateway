// Serves the test pages for the harness. Prints "PORT OUTSIDE_PORT" and runs until stopped.
import BrowserFixtures
import Foundation

let main = try FixtureServer(), outside = try FixtureServer()
main.outside = outside.port
print("\(main.port) \(outside.port)")
fflush(stdout)
dispatchMain()
