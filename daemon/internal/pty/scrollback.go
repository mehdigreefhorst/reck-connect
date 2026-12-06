package pty

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
)

// Saved scrollback (phase 7 of docs/plans/chats-survive-daemon-restart.md,
// borrowed from T3 Code's terminals).
//
// A chat that still ends (a reboot, a daemon restart on the Mac, a holder
// crash) comes back via `claude --resume` in a new pane. Without help that
// pane starts blank. So each pane's output is also kept on disk, bounded,
// and a pane resumed in its place replays it first: the old output, a full
// terminal mode reset, a "— resumed after … —" line, then the new process.
//
// Files live in one private dir (0700; files 0600), ~/.reck/scrollback:
//
//	<pane id>.log      the pane's recent output, at most scrollbackFileMax
//	                   bytes; read back trimmed to scrollbackKeep
//	<pane id>.midturn  present while the chat is mid-turn (its agent is
//	                   working or waiting on a prompt) or a Continue offer
//	                   for it is still open
//
// It is terminal output, the same trust as the daemon's own logs: Claude
// Code prints no credential to its terminal, and the pane's hook secret
// lives only in its environment. Nothing here is sent anywhere; it only
// comes back into a pane of the same user.

const (
	// scrollbackKeep is what a resumed pane replays: as much as the
	// pane's in-memory replay ring holds (64 KiB), so a client that
	// attaches to the resumed pane sees all of it.
	scrollbackKeep = 64 << 10
	// scrollbackFileMax is when a file is rewritten down to its newest
	// scrollbackKeep bytes; appending until then keeps writes small.
	scrollbackFileMax = 2 * scrollbackKeep
	// scrollbackFlushDelay batches a pane's output into one append per
	// second at most. A crash loses at most this much.
	scrollbackFlushDelay = time.Second
	// scrollbackSweepAge: files of panes that are not running and were
	// not written for this long are removed at boot.
	scrollbackSweepAge = 14 * 24 * time.Hour
)

// resumeModeReset turns off every terminal mode a dead child may have left
// on, so the replayed output can't leave the client in alternate screen,
// mouse reporting or bracketed paste for the new process (T3 Code does the
// same before its replayed history). The cursor stays where the old output
// ended: the scroll-region reset homes the cursor, so it sits between a
// save and a restore, and origin mode is left alone (resetting it homes
// the cursor too).
const resumeModeReset = "\x18" + // cancel a sequence the old output was cut off in
	"\x1b[?1049l" + // leave the alternate screen
	"\x1b7\x1b[r\x1b8" + // full-screen scroll region, cursor kept
	"\x1b]8;;\x1b\\" + // close an open hyperlink
	"\x1b[0m" + // reset colours and attributes
	"\x1b(B\x0f" + // ASCII character set, in use (SI)
	"\x1b[4l" + // insert mode off
	"\x1b[?7h" + // auto-wrap on
	"\x1b[?5l" + // normal video
	"\x1b[0 q" + // default cursor style
	"\x1b[?1l\x1b>" + // normal cursor keys and keypad
	"\x1b[?9l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l\x1b[?1015l" + // mouse reports off
	"\x1b[?1004l" + // focus reports off
	"\x1b[?2004l" + // bracketed paste off
	"\x1b[<u" + // pop the kitty keyboard flags
	"\x1b[>4;0m" + // modifyOtherKeys off
	"\x1b[?2026l" + // synchronized output off
	"\x1b[?25h" // show the cursor

// resumeSeparator is what follows replayed scrollback: the mode reset and a
// dim line saying why and when the chat was resumed.
func resumeSeparator(reason string, at time.Time) string {
	return resumeModeReset + "\r\n\x1b[2m— resumed after " + reason + " at " + at.Format("15:04") + " —\x1b[0m\r\n"
}

// trimScrollback returns at most max bytes from the end of b. When it has
// to cut, it starts right after a line break (in the first quarter of what
// is kept), so the replay doesn't begin inside an escape sequence, or else
// at a character boundary.
func trimScrollback(b []byte, max int) []byte {
	if len(b) <= max {
		return b
	}
	cut := b[len(b)-max:]
	if i := bytes.IndexByte(cut[:len(cut)/4], '\n'); i >= 0 {
		return cut[i+1:]
	}
	for len(cut) > 0 && !utf8.RuneStart(cut[0]) {
		cut = cut[1:]
	}
	return cut
}

// noFollow refuses a symlink planted in place of a file.
const noFollow = syscall.O_NOFOLLOW

// scrollbackIDRe keeps file names inside the dir. Pane ids are p_<hex>; ids
// read from the session index are input from disk and checked again.
var scrollbackIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// scrollbackStore is the dir. Safe for concurrent use.
type scrollbackStore struct {
	dir string

	mu      sync.Mutex
	ready   bool
	warnedW bool
}

func newScrollbackStore(dir string) *scrollbackStore { return &scrollbackStore{dir: dir} }

func (s *scrollbackStore) valid(id string) bool { return scrollbackIDRe.MatchString(id) }

func (s *scrollbackStore) logPath(id string) string  { return filepath.Join(s.dir, id+".log") }
func (s *scrollbackStore) turnPath(id string) string { return filepath.Join(s.dir, id+".midturn") }

// ensure creates the dir private to the user (0700, ours, no symlink).
func (s *scrollbackStore) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready {
		return nil
	}
	if err := holder.EnsureDir(s.dir); err != nil {
		return err
	}
	s.ready = true
	return nil
}

// warn logs the first write failure only: a full disk must not flood the
// log once a second per pane.
func (s *scrollbackStore) warn(what string, err error) {
	s.mu.Lock()
	first := !s.warnedW
	s.warnedW = true
	s.mu.Unlock()
	if first {
		slog.Warn("scrollback: "+what+" failed; resumed chats may start without their old output", "dir", s.dir, "err", err)
	}
}

// read returns a pane's saved output, trimmed to scrollbackKeep, and when
// it was last written. ok is false when there is none.
func (s *scrollbackStore) read(id string) ([]byte, time.Time, bool) {
	if !s.valid(id) {
		return nil, time.Time{}, false
	}
	f, err := os.OpenFile(s.logPath(id), os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, time.Time{}, false
	}
	// Read only the tail: a file is at most scrollbackFileMax, but one
	// written by someone else could be anything.
	off := fi.Size() - scrollbackFileMax
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	n, err := f.ReadAt(buf, off)
	if err != nil && n < len(buf) {
		return nil, time.Time{}, false
	}
	if n == 0 {
		return nil, fi.ModTime(), false
	}
	return trimScrollback(buf[:n], scrollbackKeep), fi.ModTime(), true
}

// midTurn reports whether a pane's chat was mid-turn when it was last seen.
func (s *scrollbackStore) midTurn(id string) bool {
	if !s.valid(id) {
		return false
	}
	fi, err := os.Lstat(s.turnPath(id))
	return err == nil && fi.Mode().IsRegular()
}

// setMidTurn records or clears a pane's mid-turn marker.
func (s *scrollbackStore) setMidTurn(id string, on bool) {
	if !s.valid(id) {
		return
	}
	if !on {
		if err := os.Remove(s.turnPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.warn("clearing a mid-turn marker", err)
		}
		return
	}
	if err := s.ensure(); err != nil {
		s.warn("creating the dir", err)
		return
	}
	f, err := os.OpenFile(s.turnPath(id), os.O_WRONLY|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		s.warn("writing a mid-turn marker", err)
		return
	}
	_ = f.Close()
}

// remove deletes a pane's files.
func (s *scrollbackStore) remove(id string) {
	if !s.valid(id) {
		return
	}
	for _, p := range []string{s.logPath(id), s.turnPath(id)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("scrollback: remove failed", "path", p, "err", err)
		}
	}
}

// sweep removes the files of panes not in live that were last written
// before now minus scrollbackSweepAge. It returns how many panes it
// removed files for.
func (s *scrollbackStore) sweep(live map[string]bool, now time.Time) int {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return 0
	}
	newest := make(map[string]time.Time)
	n := 0
	for _, e := range ents {
		name := e.Name()
		// A rename that never happened (a crash mid-write) leaves its
		// temp file; nothing writes one for longer than a moment.
		if strings.HasPrefix(name, scrollbackTempPrefix) && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > time.Hour {
				if os.Remove(filepath.Join(s.dir, name)) == nil {
					n++
				}
			}
			continue
		}
		id := strings.TrimSuffix(strings.TrimSuffix(name, ".log"), ".midturn")
		if id == name || !s.valid(id) || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if t, ok := newest[id]; !ok || fi.ModTime().After(t) {
			newest[id] = fi.ModTime()
		}
	}
	for id, t := range newest {
		if live[id] || now.Sub(t) < scrollbackSweepAge {
			continue
		}
		s.remove(id)
		n++
	}
	return n
}

// recorder returns a writer that keeps a pane's output in its file.
func (s *scrollbackStore) recorder(id string) *scrollbackRecorder {
	return &scrollbackRecorder{store: s, id: id}
}

// scrollbackTempPrefix names writeFileAtomic's temp files.
const scrollbackTempPrefix = ".scrollback-"

// writeFileAtomic replaces path with data (0600) through a rename.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), scrollbackTempPrefix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, werr)
	}
	return nil
}

// scrollbackRecorder batches a pane's output into its file. write is called
// with the pane's lock held, so it only appends to memory; the file is
// written at most once a second, off that lock.
type scrollbackRecorder struct {
	store *scrollbackStore
	id    string

	mu        sync.Mutex
	pending   []byte
	replace   bool // the next flush replaces the file with pending
	armed     bool // a flush is scheduled
	closed    bool // no more writes are taken
	discarded bool // the files are gone for good

	ioMu sync.Mutex // orders file writes, and a discard after them
}

// write takes a chunk of the pane's output.
func (r *scrollbackRecorder) write(b []byte) {
	if len(b) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.pending = append(r.pending, b...)
	if len(r.pending) > scrollbackFileMax {
		// More than is ever kept: everything on disk is older than what
		// is kept of this, so the file is replaced.
		r.pending = append([]byte(nil), r.pending[len(r.pending)-scrollbackKeep:]...)
		r.replace = true
	}
	r.armLocked()
}

// reset makes content the whole file at the next flush. An empty content
// with nothing written after it leaves the file as it is.
func (r *scrollbackRecorder) reset(content []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.pending = append([]byte(nil), content...)
	r.replace = true
	if len(r.pending) > 0 {
		r.armLocked()
	}
}

func (r *scrollbackRecorder) armLocked() {
	if r.armed {
		return
	}
	r.armed = true
	time.AfterFunc(scrollbackFlushDelay, r.flush)
}

// flush writes what is pending.
func (r *scrollbackRecorder) flush() {
	r.ioMu.Lock()
	defer r.ioMu.Unlock()
	r.mu.Lock()
	data, replace, gone := r.pending, r.replace, r.discarded
	if len(data) == 0 && replace {
		// Nothing yet to replace the file with; keep the request.
		r.armed = false
		r.mu.Unlock()
		return
	}
	r.pending, r.replace, r.armed = nil, false, false
	r.mu.Unlock()
	if gone || len(data) == 0 {
		return
	}
	if err := r.store.ensure(); err != nil {
		r.store.warn("creating the dir", err)
		return
	}
	path := r.store.logPath(r.id)
	if replace {
		if err := writeFileAtomic(path, trimScrollback(data, scrollbackKeep)); err != nil {
			r.store.warn("writing", err)
		}
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		r.store.warn("opening", err)
		return
	}
	_, werr := f.Write(data)
	fi, serr := f.Stat()
	_ = f.Close()
	if werr != nil {
		r.store.warn("appending", werr)
		return
	}
	if serr == nil && fi.Size() > scrollbackFileMax {
		r.compact(path)
	}
}

// compact rewrites the file down to its newest scrollbackKeep bytes.
func (r *scrollbackRecorder) compact(path string) {
	all, err := readNoFollow(path)
	if err != nil {
		r.store.warn("reading for trim", err)
		return
	}
	if err := writeFileAtomic(path, trimScrollback(all, scrollbackKeep)); err != nil {
		r.store.warn("trimming", err)
	}
}

// close writes what is pending and takes no more output; the files stay
// for a pane that resumes this one.
func (r *scrollbackRecorder) close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.flush()
}

// discard drops what is pending, takes no more output and removes the
// pane's files: the chat was closed for good.
func (r *scrollbackRecorder) discard() {
	r.mu.Lock()
	r.closed, r.discarded = true, true
	r.pending, r.replace = nil, false
	r.mu.Unlock()
	r.ioMu.Lock()
	defer r.ioMu.Unlock()
	r.store.remove(r.id)
}

// readNoFollow reads path, refusing a symlink in its place.
func readNoFollow(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
