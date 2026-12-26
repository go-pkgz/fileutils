package fileutils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"

	"github.com/go-pkgz/fileutils/enum"
)

//go:generate enum -type=eventType -path=enum

// eventType represents the type of file system event
//
//nolint:unused // This type is used by the enum generator
type eventType int

// Event types
//
//nolint:unused // These constants are used by the enum generator
const (
	eventTypeCreate eventType = iota + 1
	eventTypeWrite
	eventTypeRemove
	eventTypeRename
	eventTypeChmod
)

// FileEvent represents a file system event
type FileEvent struct {
	// path to the file or directory. If the watched path has ".." after a link, it can start with the directory
	// this leads to, and be absolute even if the watched path is relative.
	Path string
	Type enum.EventType // type of event
}

// FileWatcher watches for file system events
type FileWatcher struct {
	watcher   *fsnotify.Watcher
	callback  func(FileEvent)
	done      chan struct{}
	closeOnce sync.Once

	mu    sync.Mutex
	added map[string]addedPath // added paths with "..", for RemovePath
}

// addedPath is a path given to FileWatcher
type addedPath struct {
	names []string // given to the fsnotify watcher, the last one is from the latest add
	link  bool     // ".." followed a link when the path was added, so the path can lead to another directory now
}

// NewFileWatcher creates a new file watcher for the specified path
func NewFileWatcher(path string, callback func(FileEvent)) (*FileWatcher, error) {
	if path == "" {
		return nil, errors.New("empty path")
	}

	if callback == nil {
		return nil, errors.New("callback function is required")
	}

	// check if path exists
	if !IsFile(path) && !IsDir(path) {
		return nil, fmt.Errorf("path does not exist: %s", path)
	}

	// create fsnotify watcher
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("failed to create watcher: %w", err)
	}

	fw := &FileWatcher{
		watcher:  watcher,
		callback: callback,
		done:     make(chan struct{}),
		added:    map[string]addedPath{},
	}

	// add path to watcher
	if err := fw.add(path); err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("failed to watch path %s: %w", path, err)
	}

	// start watching in a goroutine
	go fw.watch()

	return fw, nil
}

// watch processes events from the fsnotify watcher
func (fw *FileWatcher) watch() {
	for {
		select {
		case event, ok := <-fw.watcher.Events:
			if !ok {
				return
			}

			// convert fsnotify event to our event type
			var eventType enum.EventType
			switch {
			case event.Has(fsnotify.Create):
				eventType = enum.EventTypeCreate
			case event.Has(fsnotify.Write):
				eventType = enum.EventTypeWrite
			case event.Has(fsnotify.Remove):
				eventType = enum.EventTypeRemove
			case event.Has(fsnotify.Rename):
				eventType = enum.EventTypeRename
			case event.Has(fsnotify.Chmod):
				eventType = enum.EventTypeChmod
			default:
				continue // unknown event type
			}

			// call the callback with the event
			fw.callback(FileEvent{
				Path: event.Name,
				Type: eventType,
			})

		case err, ok := <-fw.watcher.Errors:
			if !ok {
				return
			}
			// print the error, because the callback gets only events
			fmt.Printf("error: %v\n", err)

		case <-fw.done:
			return
		}
	}
}

// Close stops watching and releases resources. Another call does nothing and returns nil.
func (fw *FileWatcher) Close() (err error) {
	fw.closeOnce.Do(func() {
		close(fw.done)
		err = fw.watcher.Close()
	})
	return err
}

// AddPath adds a path to the watcher
func (fw *FileWatcher) AddPath(path string) error {
	if path == "" {
		return errors.New("empty path")
	}

	// check if path exists
	if !IsFile(path) && !IsDir(path) {
		return fmt.Errorf("path does not exist: %s", path)
	}

	return fw.add(path)
}

// add resolves the path and adds it to the watcher
func (fw *FileWatcher) add(path string) error {
	name, link, err := resolveDotsLink(path)
	if err != nil {
		return err
	}
	return fw.addAs(path, name, link)
}

// addAs adds a path to the watcher under the resolved name. The name is kept, because the path can lead to another
// directory later. A path without ".." is its own name.
func (fw *FileWatcher) addAs(path, name string, link bool) error {
	name = filepath.Clean(name)
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if err := fw.watcher.Add(name); err != nil {
		return err
	}
	if !strings.Contains("/"+filepath.ToSlash(path)+"/", "/../") {
		return nil
	}
	added := addedPath{link: link}
	for _, n := range fw.added[path].names {
		added.link = added.link || fw.added[path].link
		if n != name {
			added.names = append(added.names, n)
		}
	}
	added.names = append(added.names, name)
	fw.added[path] = added
	return nil
}

// RemovePath removes a path from the watcher. Pass a path with ".." after a link the way it was added, as the link
// can lead to another directory by now.
func (fw *FileWatcher) RemovePath(path string) error {
	if path == "" {
		return errors.New("empty path")
	}

	fw.mu.Lock()
	defer fw.mu.Unlock()
	notAdded := fmt.Errorf("%w: %s", fsnotify.ErrNonExistentWatch, path)
	added, ok := fw.added[path]
	if !ok {
		name, err := resolveDots(path)
		if err != nil {
			return err
		}
		if name != path { // the directory the path leads to can have a watch of its own
			return notAdded
		}
		return fw.watcher.Remove(filepath.Clean(path))
	}

	delete(fw.added, path)
	if added.link { // the path stays known, so the next call doesn't remove the watch of another directory
		fw.added[path] = addedPath{link: true}
	}
	err, removed := notAdded, false
	for _, name := range added.names {
		err = fw.watcher.Remove(name) // only the last one counts, a directory from before a change can be gone
		removed = removed || err == nil
	}
	if removed && errors.Is(err, fsnotify.ErrNonExistentWatch) {
		return nil // the last name has no watch, for example its directory is gone, or on Linux it is one removed above
	}
	return err
}

// WatchRecursive watches a directory and the subdirectories it has at the time of the call. Call AddPath for
// a subdirectory made later to watch its files as well.
func WatchRecursive(dir string, callback func(FileEvent)) (*FileWatcher, error) {
	if dir == "" {
		return nil, errors.New("empty directory path")
	}

	if callback == nil {
		return nil, errors.New("callback function is required")
	}

	// check if directory exists
	if !IsDir(dir) {
		return nil, fmt.Errorf("directory does not exist: %s", dir)
	}

	// create fsnotify watcher
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("failed to create watcher: %w", err)
	}

	// create file watcher
	fw := &FileWatcher{
		watcher:  watcher,
		callback: callback,
		done:     make(chan struct{}),
		added:    map[string]addedPath{},
	}

	root, link, err := walkRoot(dir)
	if err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("failed to set up recursive watching: %w", err)
	}

	// add all subdirectories
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			added := dir
			if rel, err := filepath.Rel(root, path); err == nil && rel != "." {
				added = strings.TrimSuffix(dir, string(filepath.Separator)) + string(filepath.Separator) + rel
			}
			if err := fw.addAs(added, path, link); err != nil {
				return fmt.Errorf("failed to watch directory %s: %w", path, err)
			}
		}
		return nil
	})

	if err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("failed to set up recursive watching: %w", err)
	}

	// start watching in a goroutine
	go fw.watch()

	return fw, nil
}
