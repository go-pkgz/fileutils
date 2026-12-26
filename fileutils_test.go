package fileutils

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/go-pkgz/fileutils/enum"
)

func TestExistsFile(t *testing.T) {
	assert.True(t, IsFile("testfiles/file1.txt"))
	assert.False(t, IsFile("testfiles/file-not-found.txt"))
	assert.False(t, IsFile(""))
	assert.False(t, IsFile(".."))
	assert.False(t, IsFile("testfiles"))
}

func TestExistsDir(t *testing.T) {
	assert.True(t, IsDir("testfiles"))
	assert.False(t, IsDir("testfiles/file1.txt"))
	assert.False(t, IsDir(""))
	assert.True(t, IsDir(".."))
	assert.True(t, IsDir("."))
	assert.False(t, IsDir("testfiles-nop"))
}

func TestExistsStatError(t *testing.T) {
	t.Run("invalid path", func(t *testing.T) {
		invalidPath := "invalid\x00path"
		_, err := os.Stat(invalidPath)
		require.Error(t, err)
		require.False(t, os.IsNotExist(err), "this path must produce a stat error other than not-exist")

		assert.False(t, IsFile(invalidPath))
		assert.False(t, IsDir(invalidPath))
	})

	t.Run("unreadable parent directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory permissions")
		}

		locked := filepath.Join(t.TempDir(), "locked")
		require.NoError(t, os.Mkdir(locked, 0o700))
		target := filepath.Join(locked, "file.txt")
		require.NoError(t, os.WriteFile(target, []byte("test content"), 0o600))

		require.NoError(t, os.Chmod(locked, 0o000))
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

		_, err := os.Stat(target)
		require.Error(t, err)
		require.False(t, os.IsNotExist(err), "this path must produce a permission error, not not-exist")

		assert.False(t, IsFile(target))
		assert.False(t, IsDir(target))
	})
}

func TestCopyFile(t *testing.T) {
	tmpDir := t.TempDir()

	// create source file with specific mode
	srcFile := filepath.Join(tmpDir, "src.txt")
	err := os.WriteFile(srcFile, []byte("test content"), 0o600)
	require.NoError(t, err)

	// get source info for comparison
	srcInfo, err := os.Stat(srcFile)
	require.NoError(t, err)

	// copy file
	dstFile := filepath.Join(tmpDir, "dst.txt")
	err = CopyFile(srcFile, dstFile)
	require.NoError(t, err)

	// verify content
	content, err := os.ReadFile(dstFile) //nolint:gosec
	require.NoError(t, err)
	assert.Equal(t, "test content", string(content))

	// verify mode
	dstInfo, err := os.Stat(dstFile)
	require.NoError(t, err)
	assert.Equal(t, srcInfo.Mode(), dstInfo.Mode())

	// verify error cases
	err = CopyFile("notfound.txt", dstFile)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "can't stat")

	err = CopyFile(srcFile, "/dev/null")
	assert.Error(t, err)
}

func TestCopyFileToItself(t *testing.T) {
	t.Run("same path", func(t *testing.T) {
		srcFile := filepath.Join(t.TempDir(), "src.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("test content"), 0o600))

		err := CopyFile(srcFile, srcFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "to itself")

		// the source must survive intact
		content, err := os.ReadFile(srcFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("hard link alias", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcFile := filepath.Join(tmpDir, "src.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("test content"), 0o600))

		linkFile := filepath.Join(tmpDir, "link.txt")
		require.NoError(t, os.Link(srcFile, linkFile))

		err := CopyFile(srcFile, linkFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "to itself")

		content, err := os.ReadFile(srcFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("symlink alias", func(t *testing.T) {
		tmpDir := t.TempDir()
		srcFile := filepath.Join(tmpDir, "src.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("test content"), 0o600))

		linkFile := filepath.Join(tmpDir, "link.txt")
		require.NoError(t, os.Symlink(srcFile, linkFile))

		err := CopyFile(srcFile, linkFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "to itself")

		content, err := os.ReadFile(srcFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("copy dir onto itself", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "f.txt"), []byte("test content"), 0o600))

		err := CopyDir(tmpDir, tmpDir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "to itself")

		content, err := os.ReadFile(filepath.Join(tmpDir, "f.txt")) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})
}

func TestCopyFileOverwrite(t *testing.T) {
	t.Run("replaces content and mode", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcFile := filepath.Join(tmpDir, "src.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("new"), 0o600))

		// pre-existing destination, longer content and a different mode
		dstFile := filepath.Join(tmpDir, "dst.txt")
		require.NoError(t, os.WriteFile(dstFile, []byte("much longer old content"), 0o644))
		require.NoError(t, os.Chmod(dstFile, 0o644))

		require.NoError(t, CopyFile(srcFile, dstFile))

		content, err := os.ReadFile(dstFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "new", string(content), "leftover bytes from the old destination")

		dstInfo, err := os.Stat(dstFile)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), dstInfo.Mode().Perm())
	})

	t.Run("mode not filtered by umask", func(t *testing.T) {
		tmpDir := t.TempDir()

		srcFile := filepath.Join(tmpDir, "src.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("test content"), 0o600))
		require.NoError(t, os.Chmod(srcFile, 0o666))

		dstFile := filepath.Join(tmpDir, "dst.txt")
		require.NoError(t, CopyFile(srcFile, dstFile))

		dstInfo, err := os.Stat(dstFile)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o666), dstInfo.Mode().Perm())
	})
}

func TestListFiles(t *testing.T) {
	list, err := ListFiles("testfiles")
	require.NoError(t, err)
	assert.Equal(t, []string{"testfiles/d1/d21/file21_d21.txt", "testfiles/d1/d21/file22_d21.txt",
		"testfiles/d1/file1_d1.txt", "testfiles/file1.txt"}, list)

	link := filepath.Join(t.TempDir(), "link")
	target, err := filepath.Abs("testfiles/d1/d21")
	require.NoError(t, err)
	require.NoError(t, os.Symlink(target, link))
	list, err = ListFiles(link)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(link, "file21_d21.txt"), filepath.Join(link, "file22_d21.txt")}, list)

	_, err = ListFiles("testfiles.bad")
	assert.Error(t, err)
}

func TestCopyDir(t *testing.T) {
	defer func() { _ = os.RemoveAll("/tmp/copydir.test") }()

	err := CopyDir("testfiles", "/tmp/copydir.test")
	require.NoError(t, err)

	list, err := ListFiles("/tmp/copydir.test")
	assert.NoError(t, err)
	assert.Equal(t, []string{"/tmp/copydir.test/d1/d21/file21_d21.txt", "/tmp/copydir.test/d1/d21/file22_d21.txt",
		"/tmp/copydir.test/d1/file1_d1.txt", "/tmp/copydir.test/file1.txt"}, list)

	err = CopyDir("testfiles-no", "/tmp/copydir.test")
	assert.Error(t, err)

	err = CopyDir("testfiles", "/dev/null")
	assert.Error(t, err)
	t.Log(err)
}

func TestCopyDirSourcePath(t *testing.T) {
	workDir, err := os.Getwd()
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "src")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, ".hidden"), []byte("hidden"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "file.txt"), []byte("file"), 0o600))
	require.NoError(t, os.Symlink(src, src+"-link"))
	// ../other has files with the same names as the parent of the directory that ../other/link points to
	other := filepath.Join(filepath.Dir(src), "other")
	require.NoError(t, os.MkdirAll(filepath.Join(other, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(other, ".hidden"), []byte("other"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(other, "sub", "file.txt"), []byte("other"), 0o600))
	require.NoError(t, os.Symlink("../src/sub", filepath.Join(other, "link")))
	require.NoError(t, os.Chdir(src))
	defer func() { require.NoError(t, os.Chdir(workDir)) }()

	paths := []string{src, src + "/", ".", "./", "../src", "./../src", "..//src", "sub/..", "../src-link", "../src-link/"}
	if runtime.GOOS != "windows" { // it cleans "link/.." as text
		paths = append(paths, "../other/link/..")
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			dst := t.TempDir()
			require.NoError(t, CopyDir(path, dst))
			list, err := ListFiles(dst)
			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join(dst, ".hidden"), filepath.Join(dst, "sub", "file.txt")}, list)
			content, err := os.ReadFile(filepath.Join(dst, "sub", "file.txt"))
			require.NoError(t, err)
			assert.Equal(t, "file", string(content))
		})
	}
	require.ErrorContains(t, CopyDir("", t.TempDir()), "can't list source files", "not the current directory")
}

func TestCopyDirEmptyDestination(t *testing.T) {
	workDir, err := os.Getwd()
	require.NoError(t, err)
	tmpDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(tmpDir, "src"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "src", "file.txt"), []byte("source"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "file.txt"), []byte("existing"), 0o600))
	require.NoError(t, os.Chdir(tmpDir))
	defer func() { require.NoError(t, os.Chdir(workDir)) }()

	for _, src := range []string{"src", "src/", "./src"} {
		t.Run(src, func(t *testing.T) {
			require.EqualError(t, CopyDir(src, ""), "empty destination path")
			content, err := os.ReadFile("file.txt")
			require.NoError(t, err)
			assert.Equal(t, "existing", string(content))
		})
	}
}

func TestPathThroughLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cleans the path as text itself")
	}
	const content = "content"
	setup := func(t *testing.T) (src, base, target string) {
		t.Helper()
		src = filepath.Join(t.TempDir(), "src.txt")
		require.NoError(t, os.WriteFile(src, []byte(content), 0o600))
		base, target = linkedParent(t)
		return src, base, target
	}

	t.Run("ListFiles", func(t *testing.T) {
		_, base, target := setup(t)
		require.NoError(t, os.WriteFile(filepath.Join(target, "file.txt"), []byte(content), 0o600))
		list, err := ListFiles(base + "/link/..")
		require.NoError(t, err)
		require.Len(t, list, 1)
		data, err := os.ReadFile(list[0])
		require.NoError(t, err)
		assert.Equal(t, content, string(data))
	})

	t.Run("TempFileName", func(t *testing.T) {
		_, base, target := setup(t)
		target, err := filepath.EvalSymlinks(target) // the temporary directory can have a link in its path too
		require.NoError(t, err)
		for _, dir := range []string{"", "/new", "/new/sub"} {
			name, err := TempFileName(base+"/link/.."+dir, "tmp-*")
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(target, dir), filepath.Dir(name))
		}
	})

	for name, write := range map[string]func(src, dst string) error{
		"CopyFile": CopyFile, "MoveFile": MoveFile,
		"TouchFile": func(_, dst string) error { return TouchFile(dst) },
		"CopyDir":   func(src, dst string) error { return CopyDir(filepath.Dir(src), strings.TrimSuffix(dst, "src.txt")) },
	} {
		for _, dir := range []string{"", "new/", "new/sub/"} {
			t.Run(name+" to "+dir, func(t *testing.T) {
				src, base, target := setup(t)
				require.NoError(t, write(src, base+"/link/../"+dir+"src.txt"))
				assert.FileExists(t, filepath.Join(target, dir, "src.txt"))
				list, err := os.ReadDir(base)
				require.NoError(t, err)
				assert.Len(t, list, 1, "only the link")
			})
		}
	}
}

func TestPathThroughLinkAndMissingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cleans the path as text itself")
	}
	for _, dir := range []string{"/link/../missing/../out", "/missing/../link/../out", "/link/../missing/sub/../../out",
		"/link/../missing/../sub/../out"} {
		t.Run(dir, func(t *testing.T) {
			base, target := linkedParent(t)
			src := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(src, "src.txt"), []byte("content"), 0o600))
			require.NoError(t, CopyDir(src, base+dir))
			assert.FileExists(t, filepath.Join(target, "out", "src.txt"))
			assert.NoDirExists(t, filepath.Join(base, "out"))

			name, err := TempFileName(base+dir, "tmp-*")
			require.NoError(t, err)
			resolved, err := filepath.EvalSymlinks(target) // the temporary directory can have a link in its path too
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(resolved, "out"), filepath.Dir(name))
		})
	}

	t.Run("second link", func(t *testing.T) {
		base, target := linkedParent(t)
		other := filepath.Join(filepath.Dir(base), "other")
		require.NoError(t, os.MkdirAll(filepath.Join(other, "sub"), 0o750))
		require.NoError(t, os.Symlink("../other/sub", filepath.Join(target, "link")))
		src := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(src, "src.txt"), []byte("content"), 0o600))
		require.NoError(t, CopyDir(src, base+"/link/../missing/../link/../out"))
		assert.FileExists(t, filepath.Join(other, "out", "src.txt"))
	})
}

func TestPathThroughLinkToNoDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cleans the path as text itself")
	}
	src := filepath.Join(t.TempDir(), "src.txt")
	require.NoError(t, os.WriteFile(src, []byte("content"), 0o600))
	base := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(base, "file.txt"), []byte("content"), 0o600))
	require.NoError(t, os.Symlink("no-such-dir", filepath.Join(base, "broken")))
	require.NoError(t, os.Symlink("file.txt", filepath.Join(base, "file-link")))
	require.NoError(t, os.Symlink("loop", filepath.Join(base, "loop")))
	links := []string{"/broken", "/broken/.", "/missing/../broken", "/file-link", "/loop"}
	if os.Getuid() != 0 { // root can access everything
		require.NoError(t, os.MkdirAll(filepath.Join(base, "locked", "sub"), 0o750))
		require.NoError(t, os.Symlink("locked/sub", filepath.Join(base, "locked-link")))
		require.NoError(t, os.Chmod(filepath.Join(base, "locked"), 0))
		defer func() { _ = os.Chmod(filepath.Join(base, "locked"), 0o750) }() //nolint:gosec // it's a directory
		links = append(links, "/locked-link", "/locked/sub", "/locked/sub/..")
	}
	before, err := os.ReadDir(base)
	require.NoError(t, err)

	for name, call := range map[string]func(dir string) error{
		"CopyFile":         func(dir string) error { return CopyFile(src, dir+"/out.txt") },
		"MoveFile":         func(dir string) error { return MoveFile(src, dir+"/out.txt") },
		"TouchFile":        func(dir string) error { return TouchFile(dir + "/out.txt") },
		"CopyDir to":       func(dir string) error { return CopyDir(filepath.Dir(src), dir) },
		"CopyDir from":     func(dir string) error { return CopyDir(dir, t.TempDir()) },
		"ListFiles":        func(dir string) error { _, err := ListFiles(dir); return err },
		"TempFileName":     func(dir string) error { _, err := TempFileName(dir, "tmp-*"); return err },
		"TempFileName new": func(dir string) error { _, err := TempFileName(dir+"/new", "tmp-*"); return err },
	} {
		for _, link := range links {
			t.Run(name+link, func(t *testing.T) {
				require.Error(t, call(base+link+"/.."))
				after, err := os.ReadDir(base)
				require.NoError(t, err)
				assert.Len(t, after, len(before), "nothing is written next to the link")
			})
		}
	}
	assert.FileExists(t, src)
}

func TestResolveDots(t *testing.T) {
	base, _ := linkedParent(t)
	require.NoError(t, os.WriteFile(filepath.Join(base, "file.txt"), []byte("content"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(base, "locked"), 0))
	require.NoError(t, os.Mkdir(filepath.Join(base, "dir"), 0o750))
	require.NoError(t, os.Symlink("dir", filepath.Join(base, "sibling-dir")))
	// cleaning these as text is fine or there is nothing to resolve
	for _, path := range []string{"", ".", "..", "../", "../..", "../fileutils", "a..", "..a/b", "a..b", "no-such-dir/..", "/", "/..", base,
		base + "/", base + "/link", base + "/link/", base + "/link/.", base + "/..", base + "/../base/link", base + "/missing/../new",
		base + "/link/..a", base + "/missing/sub/../../new", base + "/file.txt/../new", base + "/file.txt/sub/../../new",
		base + "/locked/../new", base + "/sibling-dir/../new", base + "/link/missing/../new"} {
		res, err := resolveDots(path)
		require.NoError(t, err)
		assert.Equal(t, path, res)
	}
}

// linkedParent makes base/link pointing to target/sub, so that base/link/.. is target and not base
func linkedParent(t *testing.T) (base, target string) {
	t.Helper()
	dir := t.TempDir()
	base, target = filepath.Join(dir, "base"), filepath.Join(dir, "target")
	require.NoError(t, os.Mkdir(base, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(target, "sub"), 0o750))
	require.NoError(t, os.Symlink("../target/sub", filepath.Join(base, "link")))
	return base, target
}

func TestTempFileName(t *testing.T) {
	r1, err := TempFileName("", "something-*.txt")
	require.NoError(t, err)
	t.Log(r1)
	assert.Contains(t, r1, "something-")
	assert.Contains(t, r1, ".txt")

	r2, err := TempFileName("", "something-*.txt")
	require.NoError(t, err)
	t.Log(r2)
	assert.NotEqual(t, r1, r2)

	r3, err := TempFileName("somedir", "something-*.txt")
	require.NoError(t, err)
	t.Log(r3)
	assert.True(t, strings.HasPrefix(r3, "somedir/"))

	r4, err := TempFileName("somedir", "something-")
	require.NoError(t, err)
	t.Log(r4)
	assert.True(t, strings.HasPrefix(r4, "somedir/something-"))
}

func TestSanitizePath(t *testing.T) {
	tbl := []struct {
		inp, out string
	}{
		{"aaaa", "aaaa"},
		{"aaaa?bb", "aaaa_bb"},
		{"aaaa/bb", "aaaa/bb"},
		{"aaaa?*bb", "aaaa_bb"},
		{"aa*aa?*bb", "aa_aa_bb"},
		{"aa>aa<bb", "aa_aa_bb"},
		{"path/to/file.txt", "path/to/file.txt"},
		{"  path/to/file.txt   ", "path/to/file.txt"},
		{"path<>to|file?.txt", "path_to_file_.txt"},
		{strings.Repeat("a", maxPathLength+10), strings.Repeat("a", maxPathLength)},
		{"path\\to/file.txt", "path/to/file.txt"},
		{"con/nul", "con/nul"},
		// paths that lead above their start
		{"../../dir/file.txt", "dir/file.txt"},
		{`..\..\dir\file.txt`, "dir/file.txt"},
		{`\..\dir\file.txt`, "/dir/file.txt"},
		{`a/..\..\b`, "b"},
		{"..", "."},
		// paths that don't
		{"/../dir/file.txt", "/dir/file.txt"},
		{"dir/../file..txt", "file..txt"},
		{"..dir/file.txt", "..dir/file.txt"},
		{"dir/", "dir"},
		{"", "."},
	}

	for i, tt := range tbl {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			assert.Equal(t, tt.out, SanitizePath(tt.inp))
		})
	}
}

func TestMoveFile(t *testing.T) {
	t.Run("same device move", func(t *testing.T) {
		// create temp source file
		srcFile := filepath.Join(os.TempDir(), "move_test_src.txt")
		err := os.WriteFile(srcFile, []byte("test content"), 0600)
		require.NoError(t, err)
		defer func() { _ = os.Remove(srcFile) }()

		// create temp destination
		dstFile := filepath.Join(os.TempDir(), "move_test_dst.txt")
		defer func() { _ = os.Remove(dstFile) }()

		// perform move
		err = MoveFile(srcFile, dstFile)
		require.NoError(t, err)

		// verify source is gone and destination exists
		_, err = os.Stat(srcFile)
		assert.True(t, os.IsNotExist(err), "source file should not exist")

		content, err := os.ReadFile(dstFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("move into a missing directory", func(t *testing.T) {
		// create source dir and file
		srcDir := t.TempDir()
		srcFile := filepath.Join(srcDir, "move_test_src2.txt")
		err := os.WriteFile(srcFile, []byte("test content"), 0600)
		require.NoError(t, err)

		// create destination dir
		dstDir := t.TempDir()
		dstFile := filepath.Join(dstDir, "subdir", "move_test_dst.txt")

		// perform move
		err = MoveFile(srcFile, dstFile)
		require.NoError(t, err)

		// verify move succeeded
		_, err = os.Stat(srcFile)
		assert.True(t, os.IsNotExist(err), "source file should not exist")

		content, err := os.ReadFile(dstFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("copy fallback when rename fails", func(t *testing.T) {
		srcFile := filepath.Join(t.TempDir(), "move_test_src3.txt")
		require.NoError(t, os.WriteFile(srcFile, []byte("test content"), 0o600))

		dstFile := filepath.Join(t.TempDir(), "subdir", "move_test_dst.txt")

		// rename always fails, so the copy+delete path has to carry the move
		renameAttempts := 0
		err := moveFile(srcFile, dstFile, func(_, _ string) error {
			renameAttempts++
			return errors.New("forced rename failure")
		})
		require.NoError(t, err)
		assert.Equal(t, 2, renameAttempts, "rename is retried once after the destination directory is created")

		_, err = os.Stat(srcFile)
		assert.True(t, os.IsNotExist(err), "source file should not exist")

		content, err := os.ReadFile(dstFile) //nolint:gosec
		require.NoError(t, err)
		assert.Equal(t, "test content", string(content))
	})

	t.Run("errors", func(t *testing.T) {
		tests := []struct {
			name    string
			src     string
			dst     string
			wantErr string
		}{
			{
				name:    "source not found",
				src:     "notfound.txt",
				dst:     "dst.txt",
				wantErr: "source file not found",
			},
			{
				name:    "empty source",
				src:     "",
				dst:     "dst.txt",
				wantErr: "empty source path",
			},
			{
				name:    "empty destination",
				src:     "src.txt",
				dst:     "",
				wantErr: "empty destination path",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := MoveFile(tt.src, tt.dst)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			})
		}
	})
}

func TestTouchFile(t *testing.T) {
	t.Run("create new", func(t *testing.T) {
		tmpDir := t.TempDir()
		newFile := filepath.Join(tmpDir, "new.txt")

		// bound the modification time from below only, an upper bound would just measure the runner
		before := time.Now().Add(-time.Second)

		err := TouchFile(newFile)
		require.NoError(t, err)

		info, err := os.Stat(newFile)
		require.NoError(t, err)
		assert.Equal(t, int64(0), info.Size())
		assert.True(t, info.ModTime().After(before), "modification time should be set on creation")
	})

	t.Run("update existing", func(t *testing.T) {
		tmpDir := t.TempDir()
		existingFile := filepath.Join(tmpDir, "existing.txt")

		err := os.WriteFile(existingFile, []byte("test"), 0600)
		require.NoError(t, err)

		// backdate the file rather than sleeping, so the timestamp has to move regardless of
		// how coarse the filesystem's timestamp resolution is
		backdated := time.Now().Add(-time.Hour)
		require.NoError(t, os.Chtimes(existingFile, backdated, backdated))

		origInfo, err := os.Stat(existingFile)
		require.NoError(t, err)

		err = TouchFile(existingFile)
		require.NoError(t, err)

		// check content preserved and time updated
		info, err := os.Stat(existingFile)
		require.NoError(t, err)
		assert.Equal(t, origInfo.Size(), info.Size())
		assert.True(t, info.ModTime().After(origInfo.ModTime()))
	})

	t.Run("file appears after the check", func(t *testing.T) {
		tmpDir := t.TempDir()
		file, other := filepath.Join(tmpDir, "file.txt"), filepath.Join(tmpDir, "other.txt")
		for i := 0; i < 1000; i++ {
			require.NoError(t, os.WriteFile(other, []byte("test"), 0o600))
			renamed := make(chan error)
			go func(delay time.Duration) {
				for start := time.Now(); time.Since(start) < delay; { // time.Sleep is not that precise
				}
				renamed <- os.Rename(other, file)
			}(time.Duration(i%100) * time.Microsecond / 2)
			require.NoError(t, TouchFile(file))
			require.NoError(t, <-renamed)

			data, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "test", string(data), "attempt %d", i)
			require.NoError(t, os.Remove(file))
		}
	})

	t.Run("errors", func(t *testing.T) {
		err := TouchFile("")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty path")

		err = TouchFile("/dev/null/invalid")
		require.Error(t, err)
	})
}
func TestChecksum(t *testing.T) {
	// create a temporary test file
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "checksum_test.txt")
	content := []byte("this is a test file for checksum calculation")
	err := os.WriteFile(testFile, content, 0600)
	require.NoError(t, err)

	// expected checksums (re-calculated)
	expectedMD5 := "656b12fec36f7df11771b03c53e177ba"
	expectedSHA1 := "be4c9cf3936f6d20ee0f38637605a405ea831168"
	expectedSHA224 := "098477fd72b5128aa051cbd0a09010d14b3dd18114d66b061f0ff382"
	expectedSHA384 := "a4de83d650a8a4d07483ad61296685d9d261e6edb940a025b8b981f90c17bdca794d45f202b2b8c3de5cd9c9bcf5e1e0"
	expectedSHA512 := "a182278014c2a2d6d00de8442ab0e358e689269965eea6dfb7761abe019d0c34d47c181e19f1021901a5c0cf65b82871a0fa36b8bb187f9f5bf97ed182798e9e"
	expectedSHA512_224 := "aab1745f6f1464c67c4a46d29c3a79132afe6d104f96a1266a69a278"
	expectedSHA512_256 := "b5bc9721b180d5c79264f5fbb61404b516b6bfcb486c95b65329a1fe71ff6728"
	expectedSHA256 := "7644ba794d6c4df31bd440ea9f7ecbcb8f2f3846cc58fcbf55d13560e168c863"

	t.Run("md5", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgMD5)
		require.NoError(t, err)
		assert.Equal(t, expectedMD5, checksum)
	})

	t.Run("sha1", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA1)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA1, checksum)
	})

	t.Run("sha256", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA256)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA256, checksum)
	})

	t.Run("sha224", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA224)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA224, checksum)
	})

	t.Run("sha384", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA384)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA384, checksum)
	})

	t.Run("sha512", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA512)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA512, checksum)
	})

	t.Run("sha512_224", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA512_224)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA512_224, checksum)
	})

	t.Run("sha512_256", func(t *testing.T) {
		checksum, err := Checksum(testFile, enum.HashAlgSHA512_256)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA512_256, checksum)
	})

	t.Run("parse from string", func(t *testing.T) {
		// test parsing from string
		alg, err := enum.ParseHashAlg("sha256")
		require.NoError(t, err)
		checksum, err := Checksum(testFile, alg)
		require.NoError(t, err)
		assert.Equal(t, expectedSHA256, checksum)
	})

	t.Run("errors", func(t *testing.T) {
		_, err := Checksum("nonexistent.txt", enum.HashAlgMD5)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "file not found")

		// test invalid algorithm parsing
		_, err = enum.ParseHashAlg("unsupported_algo")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid hashAlg")

		_, err = Checksum("", enum.HashAlgMD5)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty path")
	})
}
