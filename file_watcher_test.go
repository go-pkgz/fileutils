package fileutils

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eventTimeout bounds how long a test waits for an event it expects to arrive.
const eventTimeout = 5 * time.Second

// newTestWatcher starts a watcher on path and returns the channel its callback feeds.
// The channel is buffered generously so no expected event is dropped while the test is busy.
func newTestWatcher(t *testing.T, path string) (*FileWatcher, <-chan FileEvent) {
	t.Helper()
	eventCh := make(chan FileEvent, 100)
	watcher, err := NewFileWatcher(path, func(event FileEvent) {
		select {
		case eventCh <- event:
		default: // buffer full, the test is not interested in this many events
		}
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = watcher.Close() })
	return watcher, eventCh
}

// waitForEvent consumes events until one for path arrives and returns everything seen before it,
// so a test can also assert on what did not show up. Fails the test if nothing arrives in time.
func waitForEvent(t *testing.T, eventCh <-chan FileEvent, path string) []FileEvent {
	t.Helper()
	var skipped []FileEvent
	deadline := time.After(eventTimeout)
	for {
		select {
		case event := <-eventCh:
			if event.Path == path {
				return skipped
			}
			skipped = append(skipped, event)
		case <-deadline:
			t.Fatalf("timeout waiting for an event on %s, saw %v", path, skipped)
			return skipped
		}
	}
}

func TestFileWatcher(t *testing.T) {
	testFile := filepath.Join(t.TempDir(), "test.txt")
	require.NoError(t, os.WriteFile(testFile, []byte("initial content"), 0o600))

	// the path is registered with the kernel before NewFileWatcher returns, so events
	// raised from here on are queued even if the consuming goroutine is not scheduled yet
	_, eventCh := newTestWatcher(t, testFile)

	require.NoError(t, os.WriteFile(testFile, []byte("modified content"), 0o600))

	// the event type varies by platform, seeing the event at all is what matters
	waitForEvent(t, eventCh, testFile)
}

func TestWatchRecursive(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "subdir")
	require.NoError(t, os.Mkdir(subDir, 0o750))

	eventCh := make(chan FileEvent, 100)
	watcher, err := WatchRecursive(tmpDir, func(event FileEvent) {
		select {
		case eventCh <- event:
		default:
		}
	})
	require.NoError(t, err)
	defer func() { _ = watcher.Close() }()

	testFile := filepath.Join(subDir, "test.txt")
	require.NoError(t, os.WriteFile(testFile, []byte("test content"), 0o600))

	// events for tmpDir itself may arrive first, waitForEvent skips past them
	waitForEvent(t, eventCh, testFile)
}

func TestWatchRecursiveLink(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "dir", "subdir")
	require.NoError(t, os.MkdirAll(subDir, 0o750))
	link := filepath.Join(tmpDir, "link")
	require.NoError(t, os.Symlink(filepath.Join(tmpDir, "dir"), link))

	eventCh := make(chan FileEvent, 100)
	watcher, err := WatchRecursive(link, func(event FileEvent) { eventCh <- event })
	require.NoError(t, err)
	defer func() { _ = watcher.Close() }()

	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "dir", "test1.txt"), []byte("test content"), 0o600))
	waitForEvent(t, eventCh, filepath.Join(link, "test1.txt"))
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "test2.txt"), []byte("test content"), 0o600))
	waitForEvent(t, eventCh, filepath.Join(link, "subdir", "test2.txt"))
}

func TestWatchPathThroughLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cleans the path as text itself")
	}
	setup := func(t *testing.T) (dir, file string) {
		t.Helper()
		base, target := linkedParent(t)
		resolved, err := filepath.EvalSymlinks(target) // the temporary directory can have a link in its path too
		require.NoError(t, err)
		return base + "/link/..", filepath.Join(resolved, "file.txt")
	}

	t.Run("NewFileWatcher", func(t *testing.T) {
		dir, file := setup(t)
		_, eventCh := newTestWatcher(t, dir)
		require.NoError(t, os.WriteFile(file, []byte("content"), 0o600))
		waitForEvent(t, eventCh, file)
	})

	t.Run("AddPath and RemovePath", func(t *testing.T) {
		dir, file := setup(t)
		watcher, eventCh := newTestWatcher(t, t.TempDir())
		require.NoError(t, watcher.AddPath(dir))
		require.NoError(t, os.WriteFile(file, []byte("content"), 0o600))
		waitForEvent(t, eventCh, file)
		require.NoError(t, watcher.RemovePath(dir))
	})

	t.Run("WatchRecursive", func(t *testing.T) {
		dir, file := setup(t)
		eventCh := make(chan FileEvent, 100)
		watcher, err := WatchRecursive(dir, func(event FileEvent) { eventCh <- event })
		require.NoError(t, err)
		defer func() { _ = watcher.Close() }()
		require.NoError(t, os.WriteFile(file, []byte("content"), 0o600))
		waitForEvent(t, eventCh, file)
	})
}

func TestRemovePathAfterLinkChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cleans the path as text itself")
	}
	recursive := func(t *testing.T, dir string) *FileWatcher {
		t.Helper()
		watcher, err := WatchRecursive(dir, func(FileEvent) {})
		require.NoError(t, err)
		t.Cleanup(func() { _ = watcher.Close() })
		return watcher
	}
	single := func(t *testing.T, dir string) *FileWatcher {
		t.Helper()
		watcher, _ := newTestWatcher(t, dir)
		return watcher
	}
	added := func(t *testing.T, dir string) *FileWatcher {
		t.Helper()
		watcher, _ := newTestWatcher(t, dir+"/sub")
		require.NoError(t, watcher.RemovePath(dir+"/sub"))
		require.NoError(t, watcher.AddPath(dir))
		return watcher
	}

	tests := []struct {
		name    string
		watch   func(t *testing.T, dir string) *FileWatcher
		start   string // where base/link leads to when the watch starts
		removed []string
	}{
		{name: "NewFileWatcher", watch: single, start: "../target/sub", removed: []string{""}},
		{name: "AddPath", watch: added, start: "../target/sub", removed: []string{""}},
		{name: "WatchRecursive", watch: recursive, start: "../target/sub", removed: []string{"", "/sub"}},
		{name: "WatchRecursive with a separator", watch: func(t *testing.T, dir string) *FileWatcher { return recursive(t, dir+"/") },
			start: "../target/sub", removed: []string{"/", "/sub"}},
		{name: "NewFileWatcher, cleaned path is right at first", watch: single, start: "sub", removed: []string{""}},
	}
	for _, tt := range tests {
		for _, state := range []string{"other", "deleted"} {
			t.Run(tt.name+" "+state, func(t *testing.T) {
				base, _ := linkedParent(t)
				base, err := filepath.EvalSymlinks(base) // the temporary directory can have a link in its path too
				require.NoError(t, err)
				link := filepath.Join(base, "link")
				other := filepath.Join(filepath.Dir(base), "other")
				require.NoError(t, os.MkdirAll(filepath.Join(other, "sub"), 0o750))
				require.NoError(t, os.Mkdir(filepath.Join(base, "sub"), 0o750))
				require.NoError(t, os.Remove(link))
				require.NoError(t, os.Symlink(tt.start, link))

				watcher := tt.watch(t, base+"/link/..")
				require.NoError(t, watcher.AddPath(other))
				require.NoError(t, os.Remove(link))
				if state == "other" {
					require.NoError(t, os.Symlink("../other/sub", link))
				}
				for _, path := range tt.removed {
					require.NoError(t, watcher.RemovePath(base+"/link/.."+path))
				}
				require.Equal(t, []string{other}, watcher.watcher.WatchList())

				// the directory of the link and the one inside it, watched by their own names
				require.NoError(t, watcher.AddPath(base))
				require.NoError(t, watcher.AddPath(filepath.Join(base, "sub")))
				for _, path := range append(tt.removed, tt.removed...) {
					require.ErrorIs(t, watcher.RemovePath(base+"/link/.."+path), fsnotify.ErrNonExistentWatch, "removed already")
				}
				assert.ElementsMatch(t, []string{other, base, filepath.Join(base, "sub")}, watcher.watcher.WatchList())
			})
		}
	}

	t.Run("added before and after the change", func(t *testing.T) {
		base, target := linkedParent(t)
		require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(base), "other", "sub"), 0o750))
		watcher, _ := newTestWatcher(t, base+"/link/..")
		require.NoError(t, watcher.AddPath(base+"/link/.."))
		require.NoError(t, os.Remove(filepath.Join(base, "link")))
		require.NoError(t, os.Symlink("../other/sub", filepath.Join(base, "link")))
		require.NoError(t, watcher.AddPath(base+"/link/.."))
		require.Len(t, watcher.watcher.WatchList(), 2)
		require.DirExists(t, target)
		require.NoError(t, watcher.RemovePath(base+"/link/.."))
		assert.Empty(t, watcher.watcher.WatchList())
		require.Error(t, watcher.RemovePath(base+"/link/.."), "removed already")

		require.NoError(t, watcher.AddPath(base+"/link/.."))
		require.Len(t, watcher.watcher.WatchList(), 1)
		require.NoError(t, watcher.RemovePath(base+"/link/.."))
		assert.Empty(t, watcher.watcher.WatchList())
	})

	t.Run("relative link changed to an absolute one", func(t *testing.T) {
		base, target := linkedParent(t)
		work, err := os.Getwd()
		require.NoError(t, err)
		work, err = filepath.EvalSymlinks(work) // ".." in a relative path starts at the resolved directory
		require.NoError(t, err)
		base, err = filepath.EvalSymlinks(base)
		require.NoError(t, err)
		relative, err := filepath.Rel(work, base)
		require.NoError(t, err)
		watcher, _ := newTestWatcher(t, relative+"/link/..")
		require.NoError(t, os.Remove(filepath.Join(base, "link")))
		require.NoError(t, os.Symlink(filepath.Join(target, "sub"), filepath.Join(base, "link")))
		require.NoError(t, watcher.AddPath(relative+"/link/.."))
		require.NoError(t, watcher.RemovePath(relative+"/link/.."), "on Linux both names have one watch")
		assert.Empty(t, watcher.watcher.WatchList())
	})

	t.Run("changed and changed back", func(t *testing.T) {
		base, _ := linkedParent(t)
		link, other := filepath.Join(base, "link"), filepath.Join(filepath.Dir(base), "other")
		require.NoError(t, os.MkdirAll(filepath.Join(other, "sub"), 0o750))
		watcher, _ := newTestWatcher(t, base+"/link/..")
		for _, target := range []string{"../other/sub", "../target/sub"} {
			require.NoError(t, os.Remove(link))
			require.NoError(t, os.Symlink(target, link))
			require.NoError(t, watcher.AddPath(base+"/link/.."))
		}
		require.NoError(t, os.RemoveAll(other))
		require.Eventually(t, func() bool { return len(watcher.watcher.WatchList()) == 1 }, 5*time.Second, time.Millisecond)
		names := watcher.added[base+"/link/.."].names
		require.Len(t, names, 2)
		assert.Equal(t, "target", filepath.Base(names[1]), "the last name is where the path leads now")
		require.NoError(t, watcher.RemovePath(base+"/link/.."))
		assert.Empty(t, watcher.watcher.WatchList())
	})

	t.Run("link replaced by a directory", func(t *testing.T) {
		for _, removedFirst := range []bool{true, false} {
			base, _ := linkedParent(t)
			path := base + "/link/.."
			watcher, _ := newTestWatcher(t, path)
			if removedFirst {
				require.NoError(t, watcher.RemovePath(path))
			}
			require.NoError(t, os.Remove(filepath.Join(base, "link")))
			require.NoError(t, os.Mkdir(filepath.Join(base, "link"), 0o750))
			require.NoError(t, watcher.AddPath(path))
			require.NoError(t, watcher.RemovePath(path))
			assert.Empty(t, watcher.watcher.WatchList())

			require.NoError(t, watcher.AddPath(base))
			if removedFirst {
				require.NoError(t, watcher.RemovePath(path), "added without a link the last time")
				continue
			}
			require.ErrorIs(t, watcher.RemovePath(path), fsnotify.ErrNonExistentWatch, "removed already")
		}
	})

	t.Run("two dots in a name", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a..b")
		require.NoError(t, os.Mkdir(dir, 0o750))
		watcher, _ := newTestWatcher(t, dir)
		require.NoError(t, watcher.RemovePath(dir))
		require.NoError(t, watcher.AddPath(dir+"/"))
		require.NoError(t, watcher.RemovePath(dir), "the path has no .. element, so every way to write it works")
		assert.Empty(t, watcher.watcher.WatchList())
	})

	t.Run("directory watched by its own name later", func(t *testing.T) {
		base, target := linkedParent(t)
		watcher, _ := newTestWatcher(t, base+"/link/..")
		require.NoError(t, watcher.AddPath(base+"/link/.."))
		require.NoError(t, watcher.RemovePath(base+"/link/.."))
		target, err := filepath.EvalSymlinks(target) // the temporary directory can have a link in its path too
		require.NoError(t, err)
		require.NoError(t, watcher.AddPath(target))
		require.NoError(t, watcher.AddPath(base))
		require.Error(t, watcher.RemovePath(base+"/link/.."), "removed already")
		require.Error(t, watcher.RemovePath(base+"/link/../"), "never added")
		assert.ElementsMatch(t, []string{target, base}, watcher.watcher.WatchList())
	})
}

func TestRemovePathDotsWithoutLink(t *testing.T) {
	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, "sub"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "logs", "old"), 0o750))
	path := base + "/sub/../logs"

	t.Run("AddPath", func(t *testing.T) {
		watcher, _ := newTestWatcher(t, path)
		require.NoError(t, watcher.RemovePath(path))
		require.NoError(t, watcher.AddPath(path+"/"))
		require.NoError(t, watcher.RemovePath(path), "without a link every way to write the path works")
		assert.Empty(t, watcher.watcher.WatchList())
		require.ErrorIs(t, watcher.RemovePath(path), fsnotify.ErrNonExistentWatch)
	})

	t.Run("failed removal", func(t *testing.T) {
		watcher, _ := newTestWatcher(t, path)
		logs := filepath.Join(base, "logs")
		require.NoError(t, watcher.RemovePath(logs))
		require.ErrorIs(t, watcher.RemovePath(path), fsnotify.ErrNonExistentWatch)
		assert.NotContains(t, watcher.added, path)
		require.NoError(t, watcher.AddPath(logs))
		require.NoError(t, watcher.RemovePath(path), "another attempt reaches fsnotify")
		assert.Empty(t, watcher.watcher.WatchList())
	})

	t.Run("WatchRecursive", func(t *testing.T) {
		watcher, err := WatchRecursive(path, func(FileEvent) {})
		require.NoError(t, err)
		defer func() { _ = watcher.Close() }()
		old := path + string(filepath.Separator) + "old"
		require.NoError(t, watcher.RemovePath(old))
		require.NoError(t, watcher.AddPath(filepath.Join(base, "logs", "old")))
		require.NoError(t, watcher.RemovePath(old))
		assert.Equal(t, []string{filepath.Join(base, "logs")}, watcher.watcher.WatchList())
	})
}

func TestFileWatcherCloseTwice(t *testing.T) {
	watcher, _ := newTestWatcher(t, t.TempDir())
	require.NoError(t, watcher.Close())
	require.NoError(t, watcher.Close())
}

func TestFileWatcherAddPath(t *testing.T) {
	tmpDir := t.TempDir()
	testFile1 := filepath.Join(tmpDir, "test1.txt")
	testFile2 := filepath.Join(tmpDir, "test2.txt")

	require.NoError(t, os.WriteFile(testFile1, []byte("file 1"), 0o600))
	require.NoError(t, os.WriteFile(testFile2, []byte("file 2"), 0o600))

	watcher, eventCh := newTestWatcher(t, testFile1)

	require.NoError(t, os.WriteFile(testFile1, []byte("modified file 1"), 0o600))
	waitForEvent(t, eventCh, testFile1)

	require.NoError(t, watcher.AddPath(testFile2))

	require.NoError(t, os.WriteFile(testFile2, []byte("modified file 2"), 0o600))
	waitForEvent(t, eventCh, testFile2)
}

func TestFileWatcherRemovePath(t *testing.T) {
	tmpDir := t.TempDir()
	testFile1 := filepath.Join(tmpDir, "test1.txt")
	testFile2 := filepath.Join(tmpDir, "test2.txt")

	require.NoError(t, os.WriteFile(testFile1, []byte("file 1"), 0o600))
	require.NoError(t, os.WriteFile(testFile2, []byte("file 2"), 0o600))

	watcher, eventCh := newTestWatcher(t, testFile1)

	require.NoError(t, watcher.AddPath(testFile2))
	require.NoError(t, watcher.RemovePath(testFile2))

	// the write to the unwatched file goes first, so any event it wrongly produced
	// is already queued ahead of the one the test waits for
	require.NoError(t, os.WriteFile(testFile2, []byte("modified file 2"), 0o600))
	require.NoError(t, os.WriteFile(testFile1, []byte("modified file 1"), 0o600))

	skipped := waitForEvent(t, eventCh, testFile1)
	for _, event := range skipped {
		assert.NotEqual(t, testFile2, event.Path, "removed path still reports events")
	}
}
