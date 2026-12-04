import CryptoKit
import Foundation

guard CommandLine.arguments.count == 3 else {
    fatalError("Usage: verify-appcast.swift <appcast.xml> <Info.plist>")
}
let feed = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
let plist = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[2]))
let info = try PropertyListSerialization.propertyList(from: plist, options: [], format: nil)
guard let configuration = info as? [String: Any],
      let encodedKey = configuration["SUPublicEDKey"] as? String,
      let key = Data(base64Encoded: encodedKey),
      let marker = feed.range(of: Data("<!-- sparkle-signatures:\n".utf8), options: .backwards),
      let trailer = String(data: feed[marker.upperBound...], encoding: .utf8) else {
    fatalError("Appcast public key or signature is missing")
}
let lines = trailer.split(separator: "\n")
let signaturePrefix = "edSignature: "
let lengthPrefix = "length: "
guard lines.count == 3, lines[2] == "-->",
      lines[0].hasPrefix(signaturePrefix), lines[1].hasPrefix(lengthPrefix),
      let signature = Data(base64Encoded: String(lines[0].dropFirst(signaturePrefix.count))),
      Int(lines[1].dropFirst(lengthPrefix.count)) == marker.lowerBound else {
    fatalError("Appcast signature trailer is malformed")
}
let publicKey = try Curve25519.Signing.PublicKey(rawRepresentation: key)
guard publicKey.isValidSignature(signature, for: feed[..<marker.lowerBound]) else {
    fatalError("Appcast EdDSA signature does not match the pinned public key")
}
print("Verified public appcast against the bundle's EdDSA key")
