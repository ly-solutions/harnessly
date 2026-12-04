import Foundation
import Darwin

@_cdecl("hl_app_create_folder_bookmark")
func createFolderBookmark(_ path: UnsafePointer<CChar>) -> UnsafeMutablePointer<CChar>? {
    let url = URL(fileURLWithPath: String(cString: path), isDirectory: true)
    if let scoped = try? url.bookmarkData(options: [.withSecurityScope], includingResourceValuesForKeys: nil, relativeTo: nil) {
        return strdup("scoped:" + scoped.base64EncodedString())
    }
    guard let bookmark = try? url.bookmarkData(options: [.withoutImplicitSecurityScope], includingResourceValuesForKeys: nil, relativeTo: nil) else {
        return nil
    }
    return strdup(bookmark.base64EncodedString())
}

@_cdecl("hl_app_resolve_folder_bookmark")
func resolveFolderBookmark(_ encoded: UnsafePointer<CChar>) -> UnsafeMutablePointer<CChar>? {
    let value = String(cString: encoded)
    let scoped = value.hasPrefix("scoped:")
    guard let data = Data(base64Encoded: scoped ? String(value.dropFirst(7)) : value) else { return nil }
    var options: URL.BookmarkResolutionOptions = [.withoutUI, .withoutMounting]
    if scoped { options.insert(.withSecurityScope) }
    var stale = false
    guard let url = try? URL(resolvingBookmarkData: data, options: options, relativeTo: nil, bookmarkDataIsStale: &stale) else {
        return nil
    }
    return strdup(url.path)
}
