package inbox

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// fileBackend keeps the state in state.json (rewritten whole, atomically
// and durably) and the messages in log.jsonl (appended, one per line).
type fileBackend struct {
	dir string
	log *os.File
}

func openFileBackend(dir string) (*fileBackend, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("inbox: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "log.jsonl"), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("inbox: %w", err)
	}
	return &fileBackend{dir: dir, log: f}, nil
}

func (b *fileBackend) statePath() string { return filepath.Join(b.dir, "state.json") }

func (b *fileBackend) loadState() (state, error) {
	var st state
	raw, err := os.ReadFile(b.statePath())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return st, nil
	case err != nil:
		return st, fmt.Errorf("inbox: %w", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return state{}, fmt.Errorf("inbox: parse %s: %w", b.statePath(), err)
	}
	return st, nil
}

func (b *fileBackend) saveState(st state) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := b.statePath() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, b.statePath()); err != nil {
		return err
	}
	// The rename is durable only once the directory is synced.
	d, err := os.Open(b.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// loadLog reads every message. A line that does not parse (torn by a
// crash mid-write) is skipped, and a last line without its newline is
// ended, so the next message starts a line of its own.
func (b *fileBackend) loadLog() ([]Message, error) {
	msgs, err := readLog(b.log)
	if err != nil {
		return nil, err
	}
	if st, err := b.log.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := b.log.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			_, _ = b.log.Write([]byte{'\n'})
		}
	}
	return msgs, nil
}

func readLog(f *os.File) ([]Message, error) {
	var msgs []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var m Message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // a torn last line from a crash mid-write
		}
		msgs = append(msgs, m)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("inbox: read log: %w", err)
	}
	return msgs, nil
}

func (b *fileBackend) appendLog(m Message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	st, err := b.log.Stat()
	if err != nil {
		return fmt.Errorf("inbox: write log: %w", err)
	}
	// On any failure cut the file back, so a half-written line cannot glue
	// itself to the next message and lose both on the next start.
	undo := func(err error) error {
		_ = b.log.Truncate(st.Size())
		return fmt.Errorf("inbox: write log: %w", err)
	}
	if _, err := b.log.Write(append(line, '\n')); err != nil {
		return undo(err)
	}
	if err := b.log.Sync(); err != nil {
		return undo(err)
	}
	return nil
}

func (b *fileBackend) close() error { return b.log.Close() }
