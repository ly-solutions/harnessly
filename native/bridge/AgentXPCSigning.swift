import Foundation
import Security

/// Create the code requirement for the peer executable installed in this app bundle.
/// Callers derive `peerAt` from their installed bundle, never from IPC or a launch argument.
enum AgentXPCSigning {
    private static let adHoc: UInt32 = 0x0000_0002 // CS_ADHOC in the CodeDirectory flags.

    static func currentInstallIsAdHoc() -> Bool {
        guard let own = currentCode(),
              SecStaticCodeCheckValidity(own, SecCSFlags(rawValue: 0), nil) == errSecSuccess,
              let info = signingInfo(own), info[kSecCodeInfoTeamIdentifier as String] == nil else { return false }
        return hasAdHocFlag(info)
    }

    static func requirement(peerAt peerURL: URL, identifier: String) -> String? {
        guard identifier.range(of: #"^[a-zA-Z0-9.-]+$"#, options: .regularExpression) != nil else { return nil }

        let flags = SecCSFlags(rawValue: 0)
        var peer: SecStaticCode?
        guard let ownStatic = currentCode(),
              SecStaticCodeCreateWithPath(peerURL as CFURL, flags, &peer) == errSecSuccess, let peer,
              SecStaticCodeCheckValidity(ownStatic, flags, nil) == errSecSuccess,
              SecStaticCodeCheckValidity(peer, flags, nil) == errSecSuccess,
              let ownInfo = signingInfo(ownStatic), let peerInfo = signingInfo(peer),
              peerInfo[kSecCodeInfoIdentifier as String] as? String == identifier else { return nil }

        let expected = "identifier \"\(identifier)\""
        let ownTeam = ownInfo[kSecCodeInfoTeamIdentifier as String] as? String
        let peerTeam = peerInfo[kSecCodeInfoTeamIdentifier as String] as? String
        if let team = ownTeam {
            guard peerTeam == team, team.range(of: "^[A-Z0-9]{10}$", options: .regularExpression) != nil else { return nil }
            return "anchor apple generic and certificate leaf[subject.OU] = \"\(team)\" and \(expected)"
        }
        // A CI bundle signed ad hoc has no team. Pin the verified peer's exact
        // CodeDirectory hash as well as its identifier. A copied identifier alone has no authority.
        guard peerTeam == nil, hasAdHocFlag(ownInfo), hasAdHocFlag(peerInfo),
              let hash = peerInfo[kSecCodeInfoUnique as String] as? Data, hash.count == 20 else { return nil }
        return expected + " and cdhash H\"" + hash.map { String(format: "%02x", $0) }.joined() + "\""
    }

    private static func currentCode() -> SecStaticCode? {
        let flags = SecCSFlags(rawValue: 0)
        var running: SecCode?
        var executable: SecStaticCode?
        guard SecCodeCopySelf(flags, &running) == errSecSuccess, let running,
              SecCodeCopyStaticCode(running, flags, &executable) == errSecSuccess else { return nil }
        return executable
    }

    private static func hasAdHocFlag(_ info: [String: Any]) -> Bool {
        let flags = info[kSecCodeInfoFlags as String] as? NSNumber
        return (flags?.uint32Value ?? 0) & adHoc != 0
    }

    static func exactCopy(of source: URL, at destination: URL) -> Bool {
        let flags = SecCSFlags(rawValue: 0)
        let nested = SecCSFlags(
            rawValue: kSecCSCheckNestedCode | kSecCSCheckAllArchitectures | kSecCSStrictValidate
        )
        var original: SecStaticCode?
        var copy: SecStaticCode?
        guard SecStaticCodeCreateWithPath(source as CFURL, flags, &original) == errSecSuccess, let original,
              SecStaticCodeCreateWithPath(destination as CFURL, flags, &copy) == errSecSuccess, let copy,
              SecStaticCodeCheckValidity(copy, nested, nil) == errSecSuccess,
              let originalHash = signingInfo(original)?[kSecCodeInfoUnique as String] as? Data,
              let copyHash = signingInfo(copy)?[kSecCodeInfoUnique as String] as? Data else { return false }
        return originalHash == copyHash
    }

    private static func signingInfo(_ code: SecStaticCode) -> [String: Any]? {
        var info: CFDictionary?
        guard SecCodeCopySigningInformation(code, SecCSFlags(rawValue: kSecCSSigningInformation), &info) == errSecSuccess else {
            return nil
        }
        return info as? [String: Any]
    }
}
