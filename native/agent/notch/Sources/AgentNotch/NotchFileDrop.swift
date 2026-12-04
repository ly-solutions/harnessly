import AppKit
import Darwin
import UniformTypeIdentifiers

struct NotchFileDrop: Equatable, Sendable {
    let id: UUID
    let name: String
}

typealias NotchDropHandler =
    @MainActor (NotchFileDrop, NotchDropTarget, @escaping (Bool) -> Void) -> Void

struct NotchDropTarget: Equatable, Identifiable, Sendable {
    let target: DesktopChatTarget
    let name: String
    let provider: String?
    let updatedAt: Int64
    let deviceID: String

    var id: NotchChatID { target.id }
}

enum NotchDropState: Equatable {
    case loading, ready(NotchFileDrop), attaching(NotchFileDrop), failed(NotchFileDrop?)

    var file: NotchFileDrop? {
        switch self {
        case .loading: nil
        case .ready(let file), .attaching(let file): file
        case .failed(let file): file
        }
    }

    var attaching: Bool {
        if case .attaching = self { return true }
        return false
    }
}

enum NotchDropFiles {
    private static let lifetime: TimeInterval = 24 * 60 * 60

    private static func root() throws -> URL {
        try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                    appropriateFor: nil, create: true)
            .appendingPathComponent("Harnessly Agent", isDirectory: true)
            .appendingPathComponent("Notch Drops", isDirectory: true)
    }

    static func prune() {
        let files = FileManager.default
        guard let root = try? root(),
              let directories = try? files.contentsOfDirectory(at: root,
                  includingPropertiesForKeys: [.creationDateKey, .isDirectoryKey, .isSymbolicLinkKey])
        else { return }
        let cutoff = Date().addingTimeInterval(-lifetime)
        for directory in directories {
            guard UUID(uuidString: directory.lastPathComponent) != nil,
                  let properties = try? directory.resourceValues(forKeys: [.creationDateKey, .isDirectoryKey, .isSymbolicLinkKey]),
                  properties.isDirectory == true, properties.isSymbolicLink != true,
                  let created = properties.creationDate, created < cutoff
            else { continue }
            try? files.removeItem(at: directory)
        }
    }

    static func remove(_ drop: NotchFileDrop) {
        if let root = try? root() {
            try? FileManager.default.removeItem(at: root.appendingPathComponent(drop.id.uuidString, isDirectory: true))
        }
    }

    static func expire(_ drop: NotchFileDrop) {
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + lifetime) { remove(drop) }
    }

    static func load(_ provider: NSItemProvider, finish: @escaping @MainActor (NotchFileDrop?) -> Void) {
        provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
            let url = (item as? URL) ?? (item as? Data).flatMap { URL(dataRepresentation: $0, relativeTo: nil) }
            DispatchQueue.global(qos: .userInitiated).async {
                prune()
                let drop = url.flatMap { try? stage($0) }
                DispatchQueue.main.async { finish(drop) }
            }
        }
    }

    private static func stage(_ source: URL) throws -> NotchFileDrop {
        let name = source.lastPathComponent
        guard source.isFileURL, !name.isEmpty, name != ".", name != "..", !name.utf8.contains(0)
        else { throw CocoaError(.fileReadUnsupportedScheme) }
        let scoped = source.startAccessingSecurityScopedResource()
        defer { if scoped { source.stopAccessingSecurityScopedResource() } }

        let descriptor = source.withUnsafeFileSystemRepresentation { path in
            path.map { open($0, O_RDONLY | O_NOFOLLOW | O_NONBLOCK) } ?? -1
        }
        guard descriptor >= 0 else { throw CocoaError(.fileReadNoPermission) }
        let input = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        defer { try? input.close() }
        var metadata = stat()
        guard fstat(descriptor, &metadata) == 0,
              metadata.st_mode & mode_t(S_IFMT) == mode_t(S_IFREG)
        else { throw CocoaError(.fileReadUnsupportedScheme) }

        let drop = NotchFileDrop(id: UUID(), name: name)
        let directory = try root().appendingPathComponent(drop.id.uuidString, isDirectory: true)
        let files = FileManager.default
        do {
            try files.createDirectory(at: directory, withIntermediateDirectories: true,
                                      attributes: [.posixPermissions: 0o700])
            let destination = directory.appendingPathComponent(name, isDirectory: false)
            guard files.createFile(atPath: destination.path, contents: nil, attributes: [.posixPermissions: 0o600])
            else { throw CocoaError(.fileWriteUnknown) }
            let output = try FileHandle(forWritingTo: destination)
            defer { try? output.close() }
            while let bytes = try input.read(upToCount: 1 << 20), !bytes.isEmpty {
                try output.write(contentsOf: bytes)
            }
            try output.synchronize()
            return drop
        } catch {
            remove(drop)
            throw error
        }
    }
}
