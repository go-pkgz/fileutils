package fileutils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	name, err := resolveDots(path)
	if err != nil {
		return err
	}
	return fw.watcher.Add(name)
}

// RemovePath removes a path from the watcher
func (fw *FileWatcher) RemovePath(path string) error {
	if path == "" {
		return errors.New("empty path")
	}

	name, err := resolveDots(path)
	if err != nil {
		return err
	}
	return fw.watcher.Remove(name)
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
	}

	root, err := walkRoot(dir)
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
			if err := watcher.Add(path); err != nil {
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
