import Foundation
import Security

/// Create the code requirement for the peer executable installed in this app bundle.
/// Callers derive `peerAt` from their installed bundle, never from IPC or a launch argument.
enum AgentXPCSigning {
    static func requirement(peerAt peerURL: URL, identifier: String) -> String? {
        guard identifier.range(of: #"^[a-zA-Z0-9.-]+$"#, options: .regularExpression) != nil else { return nil }

        let flags = SecCSFlags(rawValue: 0)
        var own: SecCode?
        var ownStatic: SecStaticCode?
        var peer: SecStaticCode?
        guard SecCodeCopySelf(flags, &own) == errSecSuccess, let own,
              SecCodeCopyStaticCode(own, flags, &ownStatic) == errSecSuccess, let ownStatic,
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
        let adHoc: UInt32 = 0x0000_0002 // CS_ADHOC in the CodeDirectory flags.
        guard peerTeam == nil,
              let ownFlags = ownInfo[kSecCodeInfoFlags as String] as? NSNumber, ownFlags.uint32Value & adHoc != 0,
              let peerFlags = peerInfo[kSecCodeInfoFlags as String] as? NSNumber, peerFlags.uint32Value & adHoc != 0,
              let hash = peerInfo[kSecCodeInfoUnique as String] as? Data, hash.count == 20 else { return nil }
        return expected + " and cdhash H\"" + hash.map { String(format: "%02x", $0) }.joined() + "\""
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
