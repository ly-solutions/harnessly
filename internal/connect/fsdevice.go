package connect

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// maxRead bounds one read: the kernel asks for 128 KiB at most anyway.
const maxRead = 1 << 20

func toStat(fi fs.FileInfo) *Stat {
	st := &Stat{Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Atime: fi.ModTime().UnixNano()}
	m := fi.Mode()
	perm := uint32(m.Perm())
	switch {
	case m&fs.ModeSymlink != 0:
		st.Mode = SIFLNK | 0o777
	case m.IsDir():
		st.Mode = SIFDIR | perm
	default:
		st.Mode = SIFREG | perm
	}
	fixPerm(st, fi)
	return st
}

// errno names an error the POSIX way, whatever the device's system.
func errno(err error) string {
	if err == nil {
		return ""
	}
	var en syscall.Errno
	if errors.As(err, &en) {
		if name := errnoName(en); name != "" {
			return name
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, fs.ErrExist):
		return "EEXIST"
	case errors.Is(err, fs.ErrPermission):
		return "EACCES"
	}
	return "EIO"
}

// A device uses absolute shell paths. Reject traversal before converting them
// to root-relative names. The root is a mount boundary, not a pairing policy.
func devicePath(raw string) (string, bool) {
	p := fromShellPath(raw)
	if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) || strings.HasPrefix(p, `\\`) {
		return "", false
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return "", false
		}
	}
	return filepath.Clean(p), true
}

func mountName(base, raw string) (string, bool) {
	p, ok := devicePath(raw)
	if !ok {
		return "", false
	}
	name, err := filepath.Rel(base, p)
	return name, err == nil && filepath.IsLocal(name)
}

// fsOp runs one file operation on this device.
func (d *Device) fsOp(r *FSReq) *FSResp {
	absolute, ok := devicePath(r.Path)
	if !ok {
		return &FSResp{Errno: "EINVAL"}
	}
	base := filepath.VolumeName(absolute) + string(filepath.Separator)
	if r.Root != "" {
		base, ok = devicePath(r.Root)
		if !ok {
			return &FSResp{Errno: "EINVAL"}
		}
	}
	p, ok := mountName(base, r.Path)
	if !ok {
		return &FSResp{Errno: "EACCES"}
	}
	root, openErr := os.OpenRoot(base)
	if openErr != nil {
		return &FSResp{Errno: errno(openErr)}
	}
	defer root.Close()
	resp := &FSResp{}
	switch r.Op {
	case "write", "create", "mkdir", "unlink", "rmdir", "rename", "truncate", "chmod", "symlink":
		// The journal keeps what the agent changed; reads are too many to write down.
		if r.Op != "write" || r.Off == 0 {
			d.logf("fs %s %s %s", r.Op, r.Path, r.To)
		}
	}
	var err error
	switch r.Op {
	case "stat", "lstat":
		var fi fs.FileInfo
		if r.Op == "stat" {
			fi, err = root.Stat(p)
		} else {
			fi, err = root.Lstat(p)
		}
		if err == nil {
			resp.Stat = toStat(fi)
		}
	case "readdir":
		var ents []fs.DirEntry
		ents, err = fs.ReadDir(root.FS(), filepath.ToSlash(p))
		for _, e := range ents {
			var mode uint32 = SIFREG
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				mode = SIFLNK
			case e.IsDir():
				mode = SIFDIR
			}
			resp.Entries = append(resp.Entries, Dirent{Name: e.Name(), Mode: mode})
		}
	case "read":
		var f *os.File
		if f, err = root.Open(p); err == nil {
			size := r.Size
			if size < 0 {
				f.Close()
				return &FSResp{Errno: "EINVAL"}
			}
			if size > maxRead {
				size = maxRead
			}
			buf := make([]byte, size)
			var n int
			n, err = f.ReadAt(buf, r.Off)
			if errors.Is(err, io.EOF) {
				err = nil
			}
			resp.Data = buf[:n]
			f.Close()
		}
	case "write":
		var f *os.File
		if f, err = root.OpenFile(p, os.O_WRONLY, 0); err == nil {
			resp.N, err = f.WriteAt(r.Data, r.Off)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
	case "create":
		flags := os.O_WRONLY | os.O_CREATE
		if r.Excl {
			flags |= os.O_EXCL
		}
		var f *os.File
		if f, err = root.OpenFile(p, flags, fs.FileMode(r.Mode&0o777)); err == nil {
			f.Close()
		}
	case "mkdir":
		err = root.Mkdir(p, fs.FileMode(r.Mode&0o777))
	case "unlink":
		var fi fs.FileInfo
		if fi, err = root.Lstat(p); err == nil {
			if fi.IsDir() {
				err = syscall.EISDIR
			} else {
				err = root.Remove(p)
			}
		}
	case "rmdir":
		err = removeDir(root, p)
	case "rename":
		err = func() error {
			to, ok := mountName(base, r.To)
			if !ok {
				return syscall.EACCES
			}
			return root.Rename(p, to)
		}()
	case "truncate":
		err = func() error {
			f, err := root.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			return f.Truncate(r.Off)
		}()
	case "chmod":
		err = root.Chmod(p, fs.FileMode(r.Mode&0o777))
	case "utimens":
		var fi fs.FileInfo
		if fi, err = root.Stat(p); err == nil {
			mt, at := fi.ModTime(), fi.ModTime()
			if r.Mtime != 0 {
				mt = time.Unix(0, r.Mtime)
			}
			if r.Atime != 0 {
				at = time.Unix(0, r.Atime)
			}
			err = root.Chtimes(p, at, mt)
		}
	case "readlink":
		resp.Target, err = root.Readlink(p)
		resp.Target = filepath.ToSlash(resp.Target)
	case "symlink":
		err = root.Symlink(r.To, p)
	default:
		resp.Errno = "ENOSYS"
		return resp
	}
	resp.Errno = errno(err)
	return resp
}

func removeDir(root *os.Root, p string) error {
	fi, err := root.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return syscall.ENOTDIR
	}
	f, err := root.Open(p)
	if err != nil {
		return err
	}
	names, _ := f.Readdirnames(1)
	f.Close()
	if len(names) > 0 {
		return syscall.ENOTEMPTY
	}
	return root.Remove(p)
}
