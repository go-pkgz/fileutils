// Package fileutils provides useful, high-level file operations
package fileutils

import (
	//nolint:gosec // Needed for compatibility
	"crypto/md5"
	"crypto/rand"
	//nolint:gosec // Needed for compatibility
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	slashpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/go-pkgz/fileutils/enum"
)

//go:generate enum -type=hashAlg -path=enum
//nolint:unused // This type is used by the enum generator
type hashAlg int

// These constants are used by the enum generator
//
//nolint:unused // These constants are used by the enum generator
const (
	hashAlgMD5 hashAlg = iota + 1
	hashAlgSHA1
	hashAlgSHA256
	hashAlgSHA224
	hashAlgSHA384
	hashAlgSHA512
	hashAlgSHA512_224
	hashAlgSHA512_256
)

// IsFile returns true if filename exists
func IsFile(filename string) bool {
	return exists(filename, false)
}

// IsDir returns true if directory exists
func IsDir(dirname string) bool {
	return exists(dirname, true)
}

func exists(name string, dir bool) bool {
	info, err := os.Stat(name)
	if err != nil { // any stat failure leaves info nil, not just a missing file
		return false
	}
	if dir {
		return info.IsDir()
	}
	return !info.IsDir()
}

// CopyFile copies a file from source to dest, preserving mode.
// Any existing file will be overwritten, unless it is the source file itself,
// i.e. both paths resolve to the same file, in which case the copy is refused.
func CopyFile(src, dst string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("can't stat %s: %w", src, err)
	}

	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("can't copy non-regular source file %s (%s)", src, srcInfo.Mode().String())
	}

	srcFh, err := os.Open(src) //nolint:gosec // file path is provided by the caller
	if err != nil {
		return fmt.Errorf("can't open source file %s: %w", src, err)
	}
	defer func() { _ = srcFh.Close() }()

	// use the descriptor's own info from here on, the path may resolve elsewhere after the open,
	// and re-check the type so a source swapped for a directory can't get past the check above
	if srcInfo, err = srcFh.Stat(); err != nil {
		return fmt.Errorf("can't stat source file %s: %w", src, err)
	}
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("can't copy non-regular source file %s (%s)", src, srcInfo.Mode().String())
	}

	dstDir, err := parentDir(dst)
	if err != nil {
		return fmt.Errorf("can't find destination directory of %s: %w", dst, err)
	}
	err = os.MkdirAll(dstDir, 0o750)
	if err != nil {
		return fmt.Errorf("can't make destination directory %s: %w", dstDir, err)
	}

	// no O_TRUNC, the destination must be checked against the source before any data is discarded
	dstFh, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE, srcInfo.Mode()) //nolint:gosec // file path is provided by the caller
	if err != nil {
		return fmt.Errorf("can't create destination file %s: %w", dst, err)
	}
	defer func() { _ = dstFh.Close() }()

	dstInfo, err := dstFh.Stat()
	if err != nil {
		return fmt.Errorf("can't stat destination file %s: %w", dst, err)
	}
	if os.SameFile(srcInfo, dstInfo) {
		return fmt.Errorf("can't copy %s to itself (%s)", src, dst)
	}

	// truncate and chmod are for regular files only, which is what the replaced O_TRUNC and
	// OpenFile mode amounted to, the kernel ignores both on a fifo or a device
	dstRegular := dstInfo.Mode().IsRegular()

	if dstRegular {
		if err = dstFh.Truncate(0); err != nil {
			return fmt.Errorf("can't truncate destination file %s: %w", dst, err)
		}
	}

	size, err := io.Copy(dstFh, srcFh)
	if err != nil {
		return fmt.Errorf("can't copy data: %w", err)
	}
	if size != srcInfo.Size() {
		return fmt.Errorf("incomplete copy, %d of %d", size, srcInfo.Size())
	}

	// the mode passed to OpenFile applies to a newly created file only, and is filtered by umask
	if dstRegular {
		if err = dstFh.Chmod(srcInfo.Mode()); err != nil {
			return fmt.Errorf("can't set mode on destination file %s: %w", dst, err)
		}
	}

	return dstFh.Sync()
}

// CopyDir copies all files from src to dst, recursively. An empty dst is an error, use "." for the current directory.
func CopyDir(src, dst string) error {
	if dst == "" {
		return errors.New("empty destination path")
	}
	root, err := resolveDots(src)
	if err != nil {
		return fmt.Errorf("can't find source directory %s: %w", src, err)
	}
	if dst, err = resolveDots(dst); err != nil {
		return fmt.Errorf("can't find destination directory: %w", err)
	}
	list, err := ListFiles(root)
	if err != nil {
		return fmt.Errorf("can't list source files in %s: %w", src, err)
	}
	for _, srcFile := range list {
		relFile, err := filepath.Rel(root, srcFile)
		if err != nil {
			return fmt.Errorf("can't get path of %s in %s: %w", srcFile, root, err)
		}
		dstFile := filepath.Join(dst, relFile)
		if err = CopyFile(srcFile, dstFile); err != nil {
			return fmt.Errorf("can't copy %s to %s: %w", srcFile, dstFile, err)
		}
	}
	return nil
}

// ListFiles gets a recursive list of all files in a directory. The directory itself can be a symbolic link,
// links inside it are listed and not followed. If the directory has ".." after a link, the paths can start with
// the directory it leads to, and be absolute even if the directory is relative.
func ListFiles(directory string) (list []string, err error) {
	root, _, err := walkRoot(directory)
	if err != nil {
		return nil, err
	}
	err = filepath.Walk(root, func(path string, info os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if info.IsDir() {
			return nil
		}
		list = append(list, path)
		return nil
	})
	sort.Slice(list, func(i, j int) bool {
		return list[i] < list[j]
	})
	return list, err
}

// walkRoot returns the directory for filepath.Walk, which follows a link to a directory only with a separator at the
// end, and whether a ".." in it follows a link
func walkRoot(directory string) (root string, link bool, err error) {
	root, link, err = resolveDotsLink(directory)
	if err != nil {
		return "", false, err
	}
	if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 && IsDir(root) {
		root += string(filepath.Separator)
	}
	return root, link, nil
}

// parentDir returns the directory of the file
func parentDir(file string) (string, error) {
	file, err := resolveDots(file)
	if err != nil {
		return "", err
	}
	return filepath.Dir(file), nil
}

// resolveDots returns the path for calls that clean it as text, such as filepath.Dir, Join, Walk and fsnotify. Cleaning
// "link/.." can give another directory than the system finds, in this case the part up to ".." gets resolved.
// A path without this problem is returned as it is. A ".." after an element that does not exist only removes this
// element, and one after a link that leads to no directory is an error.
func resolveDots(path string) (string, error) {
	path, _, err := resolveDotsLink(path)
	return path, err
}

// resolveDotsLink is resolveDots that also tells whether a ".." follows a link, even one that doesn't change the path
func resolveDotsLink(path string) (resolved string, link bool, err error) {
	if runtime.GOOS == "windows" { // the system cleans "..", as text too
		return path, false, nil
	}
	start := 0 // of the current element
	for i := 0; i <= len(path); i++ {
		if i < len(path) && !os.IsPathSeparator(path[i]) {
			continue
		}
		before, element := path[:start], path[start:i]
		start = i + 1
		if element != ".." || before == "" {
			continue
		}

		dir := filepath.Clean(before) // safe as text, each ".." in it is checked already
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		link = true

		parentPath := dir + string(filepath.Separator) + ".."
		parent, err := os.Stat(parentPath)
		if err != nil {
			return "", false, err
		}
		if cleaned, e := os.Stat(filepath.Dir(dir)); e == nil && os.SameFile(parent, cleaned) {
			continue
		}
		dir, err = filepath.EvalSymlinks(parentPath)
		if err != nil {
			return "", false, err
		}
		path = dir + path[i:]
		i = len(dir)
		start = i + 1
	}
	return path, link, nil
}

// TempFileName returns a new temporary file name in the directory dir.
// The filename is generated by taking pattern and adding a random
// string to the end. If pattern includes a "*", the random string
// replaces the last "*".
// If dir is the empty string, TempFileName uses the default directory
// for temporary files (see os.TempDir).
// Multiple programs calling TempFileName simultaneously
// will not choose the same file name.
// If dir has ".." after a link, the name can start with the directory
// it leads to, and be absolute even if dir is relative.
func TempFileName(dir, pattern string) (string, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	dir, err := resolveDots(dir)
	if err != nil {
		return "", fmt.Errorf("can't find directory: %w", err)
	}

	// prefixAndSuffix splits pattern by the last wildcard "*", if applicable
	prefix, suffix := pattern, ""
	if pos := strings.LastIndex(pattern, "*"); pos != -1 {
		prefix, suffix = pattern[:pos], pattern[pos+1:]
	}

	// try to generate unique name
	const maxTries = 10000
	const randomBytes = 16 // 32 hex chars

	for i := 0; i < maxTries; i++ {
		// generate random bytes
		b := make([]byte, randomBytes)
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("failed to generate random name: %w", err)
		}

		// create file name and check if it exists
		name := filepath.Join(dir, prefix+hex.EncodeToString(b)+suffix)
		if _, err := os.Stat(name); os.IsNotExist(err) {
			return name, nil
		}
	}

	return "", errors.New("failed to create temporary file name after multiple attempts")
}

var reInvalidPathChars = regexp.MustCompile(`[<>:"|?*]+`) // invalid path characters
const maxPathLength = 1024                                // maximum length for path

// SanitizePath returns a sanitized version of the given path. Backslashes become slashes, a sequence of <>:"|?* becomes
// one underscore, and a result over 1024 bytes is cut. A path that leads above its start loses the ".." elements that do
// it, so the result joined to a directory stays inside it. This is a lexical operation and does not resolve
// symbolic links. A leading slash is kept, and so are names reserved on Windows, such as NUL.
func SanitizePath(s string) string {
	s = strings.TrimSpace(s)
	s = reInvalidPathChars.ReplaceAllString(filepath.Clean(s), "_")

	// normalize path separators to '/'
	s = strings.ReplaceAll(s, `\`, "/")

	if len(s) > maxPathLength {
		s = s[:maxPathLength]
	}

	// after the cleaning, only the ".." elements that lead above the start are left, and they come first
	if rel := slashpath.Clean(strings.TrimLeft(s, "/")); rel != ".." && !strings.HasPrefix(rel, "../") {
		return s
	}
	res := slashpath.Clean("/" + s) // drops them, as nothing is above the root
	switch {
	case strings.HasPrefix(s, "/"):
		return res
	case res == "/":
		return "."
	default:
		return res[1:]
	}
}

// MoveFile moves a file from src to dst.
// If rename fails (e.g., cross-device move), it will fall back to copy+delete.
// It will create destination directories if they don't exist.
func MoveFile(src, dst string) error {
	return moveFile(src, dst, os.Rename)
}

// moveFile is MoveFile with the rename call injected, so the copy+delete fallback can be tested.
func moveFile(src, dst string, rename func(oldpath, newpath string) error) error {
	if src == "" {
		return errors.New("empty source path")
	}
	if dst == "" {
		return errors.New("empty destination path")
	}

	// check if source exists
	srcInfo, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("source file not found: %s", src)
		}
		return fmt.Errorf("failed to stat source file: %w", err)
	}

	// ensure source is a regular file
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("source is not a regular file: %s", src)
	}

	// try atomic rename first
	if err = rename(src, dst); err == nil {
		return nil
	}

	// create destination directory if needed
	dstDir, err := parentDir(dst)
	if err != nil {
		return fmt.Errorf("failed to find destination directory: %w", err)
	}
	if err = os.MkdirAll(dstDir, 0o750); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	// try rename again after creating directory
	if err = rename(src, dst); err == nil {
		return nil
	}

	// fallback to copy+delete if rename fails
	if err = CopyFile(src, dst); err != nil {
		return fmt.Errorf("failed to copy file: %w", err)
	}

	// verify the copy succeeded and sizes match
	dstInfo, err := os.Stat(dst)
	if err != nil {
		return fmt.Errorf("failed to stat destination file: %w", err)
	}
	if srcInfo.Size() != dstInfo.Size() {
		return fmt.Errorf("size mismatch after copy: source %d, destination %d", srcInfo.Size(), dstInfo.Size())
	}

	// remove the source file
	if err := os.Remove(src); err != nil {
		return fmt.Errorf("failed to remove source file: %w", err)
	}

	return nil
}

// TouchFile creates an empty file if it doesn't exist,
// or updates access and modification times if it does.
func TouchFile(path string) error {
	return touchFile(path, os.Stat)
}

// touchFile is TouchFile with the stat call injected, so a file that appears after the check can be tested.
func touchFile(path string, stat func(name string) (os.FileInfo, error)) error {
	if path == "" {
		return errors.New("empty path")
	}

	// try to get file info
	_, err := stat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("failed to stat file: %w", err)
		}
		// create empty file with default mode
		dir, err := parentDir(path)
		if err != nil {
			return fmt.Errorf("failed to find directory: %w", err)
		}
		if err = os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("failed to create directory: %w", err)
		}
		// no O_TRUNC, the file can appear with content after the check above
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o644) //nolint:gosec // intentionally permissive
		if err != nil {
			return fmt.Errorf("failed to create file: %w", err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("failed to close file: %w", err)
		}
		now := time.Now()
		_ = os.Chtimes(path, now, now) // for a file that appeared after the check, a new one has these times already
		return nil
	}

	// file exists, update timestamps
	now := time.Now()
	return os.Chtimes(path, now, now)
}

// Checksum calculates the checksum of a file using the specified hash algorithm.
// Supported algorithms are MD5, SHA1, SHA224, SHA256, SHA384, SHA512, SHA512_224, and SHA512_256.
func Checksum(path string, algo enum.HashAlg) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}

	var h hash.Hash
	switch algo {
	case enum.HashAlgMD5:
		h = md5.New() //nolint:gosec // needed for compatibility
	case enum.HashAlgSHA1:
		h = sha1.New() //nolint:gosec // needed for compatibility
	case enum.HashAlgSHA256:
		h = sha256.New()
	case enum.HashAlgSHA224:
		h = sha256.New224()
	case enum.HashAlgSHA384:
		h = sha512.New384()
	case enum.HashAlgSHA512:
		h = sha512.New()
	case enum.HashAlgSHA512_224:
		h = sha512.New512_224()
	case enum.HashAlgSHA512_256:
		h = sha512.New512_256()
	default:
		return "", fmt.Errorf("unsupported hash algorithm: %v", algo)
	}

	f, err := os.Open(path) //nolint:gosec // path is provided by the caller
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("file not found: %s", path)
		}
		return "", fmt.Errorf("failed to open file %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("failed to read file %s for hashing: %w", path, err)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}
