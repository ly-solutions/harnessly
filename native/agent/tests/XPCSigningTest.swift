import Foundation
import Security

@main
struct XPCSigningTest {
    static func main() {
        let expected = URL(fileURLWithPath: CommandLine.arguments[1])
        let other = URL(fileURLWithPath: CommandLine.arguments[2])
        let identifier = "ru.harnessly.desktop"
        guard let text = AgentXPCSigning.requirement(peerAt: expected, identifier: identifier),
              text.contains("cdhash"),
              verifies(expected, as: text),
              !verifies(other, as: text),
              AgentXPCSigning.requirement(peerAt: expected, identifier: "ru.harnessly.unrelated") == nil else {
            fatalError("The XPC check must pin the exact ad hoc peer and reject arbitrary matching identifiers")
        }
    }

    private static func verifies(_ file: URL, as expression: String) -> Bool {
        let flags = SecCSFlags(rawValue: 0)
        var code: SecStaticCode?
        var requirement: SecRequirement?
        return SecStaticCodeCreateWithPath(file as CFURL, flags, &code) == errSecSuccess
            && SecRequirementCreateWithString(expression as CFString, flags, &requirement) == errSecSuccess
            && code.map { SecStaticCodeCheckValidity($0, flags, requirement) == errSecSuccess } == true
    }
}
