---
worth: later
where: file_watcher.go:Close
added: 2026-12-25
---
# FileWatcher.Close leaves file handles open on macOS

On macOS a closed watcher keeps the handles of everything it watched, so a program that keeps opening and
closing watchers ends with "too many open files". Measured with `WatchRecursive` and `Close` on a folder
with one file and one subfolder: 5 open handles before, 155 after 50 rounds. Surfaced reviewing
https://github.com/go-pkgz/fileutils/pull/17, which did not cause it.

The cause is in fsnotify v1.9.0. Its kqueue `Close` marks the watcher closed first, and the removal of each
watch then returns early without closing the handle. fsnotify v1.10.0 fixes it
(https://github.com/fsnotify/fsnotify/pull/740) but needs go 1.23, and this module is at go 1.19. So the
full fix waits for a decision to raise the go version.

Without the upgrade, `Close` can call `Remove` for each name in `WatchList()` before closing. In a test this
stopped the leak for ordinary folders. For a watched symbolic link `Remove` returned "can't remove
non-existent watch", and the handles still leaked.
