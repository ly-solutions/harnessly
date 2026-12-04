use crate::device_link;
use crate::wire::RefusalCode;
use serde_json::{json, Map, Value};
use std::ffi::{CStr, CString};
use std::fs::File;
use std::io::{self, Read, Write};
use std::os::fd::{AsRawFd, FromRawFd, IntoRawFd};
use std::os::unix::ffi::OsStrExt;
use std::path::{Component, Path};

const MAX_READ: u64 = 2 << 20;
const MAX_WRITE: usize = 32 << 10;
const MAX_ENTRIES: usize = 2_000;

type FileResult<T> = Result<T, (RefusalCode, String)>;

pub fn call(
    name: &str,
    args: &Map<String, Value>,
    roots: &[String],
    before_write: impl FnOnce() -> bool,
) -> FileResult<Value> {
    let path = args
        .get("path")
        .and_then(Value::as_str)
        .filter(|path| path.len() < 4_096)
        .map(Path::new)
        .filter(|path| path.is_absolute())
        .ok_or_else(|| invalid("An absolute path is required"))?;
    if path.components().any(|c| matches!(c, Component::ParentDir)) {
        return Err(invalid("Parent directory traversal is not allowed"));
    }
    let root = roots
        .iter()
        .map(Path::new)
        .filter(|root| path.starts_with(root))
        .max_by_key(|root| root.components().count())
        .ok_or((
            RefusalCode::NeedsPermission,
            "The path is outside the folders shared with this workspace".into(),
        ))?;
    let root_fd =
        open_directory(File::open("/").map_err(unavailable)?, root).map_err(unavailable)?;
    let relative = path.strip_prefix(root).unwrap();
    let result = if name == "files_list" {
        let parent = open_directory(root_fd, relative).map_err(unavailable)?;
        list(parent)?
    } else {
        let filename = relative
            .file_name()
            .ok_or_else(|| invalid("A file is required"))?;
        let filename =
            CString::new(filename.as_bytes()).map_err(|_| invalid("Invalid file name"))?;
        let parent = open_directory(root_fd, relative.parent().unwrap_or(Path::new("")))
            .map_err(unavailable)?;
        match name {
            "files_read" => {
                let max = args
                    .get("maxBytes")
                    .and_then(Value::as_u64)
                    .filter(|&n| n > 0)
                    .unwrap_or(MAX_READ)
                    .min(MAX_READ);
                read(&parent, &filename, max)?
            }
            "files_write" => {
                let text = args
                    .get("text")
                    .and_then(Value::as_str)
                    .filter(|text| text.len() <= MAX_WRITE)
                    .ok_or_else(|| invalid("Text up to 32 KiB is required"))?;
                write(&parent, &filename, text.as_bytes(), before_write)?;
                json!({"written": text.len()})
            }
            _ => return Err(invalid("Unknown file tool")),
        }
    };
    Ok(
        json!({"content": [{"type": "text", "text": result.to_string()}], "structuredContent": result}),
    )
}

fn invalid(message: &str) -> (RefusalCode, String) {
    (RefusalCode::InvalidRequest, message.into())
}

fn unavailable(err: io::Error) -> (RefusalCode, String) {
    (RefusalCode::UiUnavailable, err.to_string())
}

fn open_directory(mut parent: File, path: &Path) -> io::Result<File> {
    for component in path.components() {
        if let Component::Normal(name) = component {
            let name = CString::new(name.as_bytes()).map_err(io::Error::other)?;
            parent = open(&parent, &name, libc::O_RDONLY | libc::O_DIRECTORY)?;
        }
    }
    Ok(parent)
}

fn open(parent: &File, name: &CStr, flags: i32) -> io::Result<File> {
    // All operations use directory descriptors and never follow a symbolic link.
    let fd = unsafe {
        libc::openat(
            parent.as_raw_fd(),
            name.as_ptr(),
            flags | libc::O_CLOEXEC | libc::O_NOFOLLOW,
            0o600,
        )
    };
    if fd < 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(unsafe { File::from_raw_fd(fd) })
}

struct Directory(*mut libc::DIR);

impl Drop for Directory {
    fn drop(&mut self) {
        unsafe { libc::closedir(self.0) };
    }
}

pub(crate) fn has_git_marker(path: &Path) -> bool {
    let Ok(parent) = File::open("/").and_then(|root| open_directory(root, path)) else {
        return false;
    };
    let mut stat = std::mem::MaybeUninit::uninit();
    let ok = unsafe {
        libc::fstatat(
            parent.as_raw_fd(),
            c".git".as_ptr(),
            stat.as_mut_ptr(),
            libc::AT_SYMLINK_NOFOLLOW,
        ) == 0
    };
    ok && matches!(
        unsafe { stat.assume_init() }.st_mode & libc::S_IFMT,
        libc::S_IFDIR | libc::S_IFREG
    )
}

pub(crate) fn list_folder(path: &Path) -> FileResult<Value> {
    list(open_directory(File::open("/").map_err(unavailable)?, path).map_err(unavailable)?)
}

fn list(file: File) -> FileResult<Value> {
    let fd = file.into_raw_fd();
    let dir = unsafe { libc::fdopendir(fd) };
    if dir.is_null() {
        let err = io::Error::last_os_error();
        unsafe { libc::close(fd) };
        return Err(unavailable(err));
    }
    let dir = Directory(dir);
    let mut entries = Vec::new();
    let mut truncated = false;
    loop {
        let entry = unsafe { libc::readdir(dir.0) };
        if entry.is_null() {
            break;
        }
        let name = unsafe { CStr::from_ptr((*entry).d_name.as_ptr()) };
        if matches!(name.to_bytes(), b"." | b"..") {
            continue;
        }
        if entries.len() == MAX_ENTRIES {
            truncated = true;
            break;
        }
        let mut stat = std::mem::MaybeUninit::uninit();
        if unsafe {
            libc::fstatat(
                fd,
                name.as_ptr(),
                stat.as_mut_ptr(),
                libc::AT_SYMLINK_NOFOLLOW,
            )
        } != 0
        {
            continue;
        }
        let stat = unsafe { stat.assume_init() };
        let kind = stat.st_mode & libc::S_IFMT;
        if kind == libc::S_IFDIR || kind == libc::S_IFREG {
            entries.push(json!({"name": name.to_string_lossy(), "dir": kind == libc::S_IFDIR, "size": stat.st_size}));
        }
    }
    entries.sort_by(|left, right| left["name"].as_str().cmp(&right["name"].as_str()));
    Ok(json!({"entries": entries, "truncated": truncated}))
}

fn read(parent: &File, filename: &CStr, limit: u64) -> FileResult<Value> {
    let file = open(parent, filename, libc::O_RDONLY | libc::O_NONBLOCK).map_err(unavailable)?;
    let metadata = file.metadata().map_err(unavailable)?;
    if !metadata.is_file() {
        return Err(invalid("Only regular files can be read"));
    }
    let mut bytes = Vec::new();
    file.take(limit + 1)
        .read_to_end(&mut bytes)
        .map_err(unavailable)?;
    let truncated = bytes.len() as u64 > limit;
    bytes.truncate(limit as usize);
    Ok(
        json!({"data": device_link::b64_std(&bytes), "size": metadata.len(), "truncated": truncated}),
    )
}

fn write(
    parent: &File,
    name: &CStr,
    data: &[u8],
    before_write: impl FnOnce() -> bool,
) -> FileResult<()> {
    let suffix = device_link::b64_url(
        &device_link::new_seed().map_err(|err| (RefusalCode::UiUnavailable, err))?,
    );
    let temp = CString::new(format!(".harnessly-write-{suffix}")).unwrap();
    let mut file =
        open(parent, &temp, libc::O_WRONLY | libc::O_CREAT | libc::O_EXCL).map_err(unavailable)?;
    let result = (|| {
        use std::os::unix::fs::PermissionsExt;
        // A regular file keeps its ordinary permission bits. New files are private by default.
        match open(parent, name, libc::O_RDONLY | libc::O_NONBLOCK) {
            Ok(existing) => {
                let meta = existing.metadata().map_err(unavailable)?;
                if !meta.is_file() {
                    return Err(invalid("Only regular files can be replaced"));
                }
                file.set_permissions(std::fs::Permissions::from_mode(
                    meta.permissions().mode() & 0o777,
                ))
                .map_err(unavailable)?;
            }
            Err(err) if err.kind() == io::ErrorKind::NotFound => {}
            Err(err) => return Err(unavailable(err)),
        }
        file.write_all(data)
            .and_then(|_| file.sync_all())
            .map_err(unavailable)?;
        if !before_write() {
            return Err((
                RefusalCode::NeedsPermission,
                "File access was revoked before the write".into(),
            ));
        }
        let fd = parent.as_raw_fd();
        if unsafe { libc::renameat(fd, temp.as_ptr(), fd, name.as_ptr()) } != 0 {
            return Err(unavailable(io::Error::last_os_error()));
        }
        Ok(())
    })();
    if result.is_err() {
        unsafe { libc::unlinkat(parent.as_raw_fd(), temp.as_ptr(), 0) };
    }
    result
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{fs, os::unix::fs::symlink};

    #[test]
    fn refuses_symlinks_for_reads_and_writes() {
        let root =
            std::env::temp_dir().join(format!("harnessly-files-test-{}", std::process::id()));
        let folder = root.join("share");
        fs::create_dir_all(&folder).unwrap();
        let folder = fs::canonicalize(folder).unwrap();
        let outside = root.join("private.txt");
        fs::write(&outside, "private").unwrap();
        let roots = vec![folder.to_str().unwrap().into()];
        let path = folder.join("linked.txt");
        symlink(&outside, &path).unwrap();
        let args = json!({"path": path, "text": "replaced"});
        assert!(call("files_read", args.as_object().unwrap(), &roots, || true).is_err());
        assert!(call("files_write", args.as_object().unwrap(), &roots, || true).is_err());
        assert_eq!(fs::read_to_string(outside).unwrap(), "private");
        let file = folder.join("allowed.txt");
        let args = json!({"path": file, "text": "local"});
        assert!(call("files_write", args.as_object().unwrap(), &roots, || false).is_err());
        assert!(!file.exists());
        call("files_write", args.as_object().unwrap(), &roots, || true).unwrap();
        assert_eq!(fs::read_to_string(file).unwrap(), "local");
        fs::remove_dir_all(root).unwrap();
    }
}
