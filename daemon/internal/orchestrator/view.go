package orchestrator

import (
	"encoding/json"
	"log/slog"
	"os"
	"sync"

	"github.com/rudie-verweij/reck-connect/proto"
)

// View is what the orchestrator has put in the Orchestrate view: the
// placed chats, kept across restarts, and the latest "show" request.
type View struct {
	// persist stores the placed chats; nil keeps them in memory only.
	persist func(placed []string) error

	mu       sync.Mutex
	placed   []string
	show     *proto.OrchShow
	showSeq  uint64
	onChange []func()
}

type viewFile struct {
	Placed []string `json:"placed"`
}

// NewView loads the view stored at path. A missing or damaged file is an
// empty view.
func NewView(path string) (*View, error) {
	v := &View{persist: func(placed []string) error {
		raw, err := json.Marshal(viewFile{Placed: placed})
		if err != nil {
			return err
		}
		return writeFileAtomic(path, raw, 0o600)
	}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return v, nil
		}
		return nil, err
	}
	var f viewFile
	if json.Unmarshal(raw, &f) == nil {
		for _, id := range f.Placed {
			if id != "" && !contains(v.placed, id) {
				v.placed = append(v.placed, id)
			}
		}
	}
	return v, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// saveLocked persists the placed set; a failed write only costs the
// placement after a restart, so it is not surfaced.
func (v *View) saveLocked() {
	if v.persist == nil {
		return
	}
	placed := append([]string(nil), v.placed...)
	if err := v.persist(placed); err != nil {
		slog.Warn("orchestrator: saving the placed chats failed", "err", err)
	}
}

func (v *View) changed(cbs []func()) {
	for _, cb := range cbs {
		cb()
	}
}

func (v *View) callbacksLocked() []func() {
	out := make([]func(), len(v.onChange))
	copy(out, v.onChange)
	return out
}

// Place adds a chat to the view. Placing it again changes nothing.
func (v *View) Place(chatID string) {
	v.mu.Lock()
	if chatID == "" || contains(v.placed, chatID) {
		v.mu.Unlock()
		return
	}
	v.placed = append(v.placed, chatID)
	v.saveLocked()
	cbs := v.callbacksLocked()
	v.mu.Unlock()
	v.changed(cbs)
}

// Remove takes a chat out of the view. Unknown ids are a no-op.
func (v *View) Remove(chatID string) {
	v.mu.Lock()
	kept := make([]string, 0, len(v.placed))
	for _, id := range v.placed {
		if id != chatID {
			kept = append(kept, id)
		}
	}
	if len(kept) == len(v.placed) {
		v.mu.Unlock()
		return
	}
	v.placed = kept
	v.saveLocked()
	cbs := v.callbacksLocked()
	v.mu.Unlock()
	v.changed(cbs)
}

// Placed returns the placed chat ids in the order they were placed.
func (v *View) Placed() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]string, len(v.placed))
	copy(out, v.placed)
	return out
}

// Show places the chat and asks every satellite to bring it in front of
// the user. Each call gets the next sequence number.
func (v *View) Show(chatID string) proto.OrchShow {
	v.mu.Lock()
	if !contains(v.placed, chatID) {
		v.placed = append(v.placed, chatID)
		v.saveLocked()
	}
	v.showSeq++
	s := proto.OrchShow{ChatID: chatID, Seq: v.showSeq}
	v.show = &s
	cbs := v.callbacksLocked()
	v.mu.Unlock()
	v.changed(cbs)
	return s
}

// LastShow is the latest Show, nil before the first.
func (v *View) LastShow() *proto.OrchShow {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.show == nil {
		return nil
	}
	s := *v.show
	return &s
}

// OnChange registers a callback run after every change.
func (v *View) OnChange(cb func()) {
	v.mu.Lock()
	v.onChange = append(v.onChange, cb)
	v.mu.Unlock()
}
