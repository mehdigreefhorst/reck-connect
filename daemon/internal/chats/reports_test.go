package chats

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestOutcomeFor(t *testing.T) {
	want := map[events.Kind]string{
		events.KindStop:              "finished",
		events.KindStopFailure:       "failed",
		events.KindPermissionRequest: "needs you",
		events.KindElicitation:       "needs you",
	}
	kinds := append([]events.Kind{events.KindUserInterrupt}, events.ValidKinds...)
	for _, k := range kinds {
		got, ok := OutcomeFor(k)
		if w, has := want[k]; has != ok || got != w {
			t.Errorf("OutcomeFor(%s) = %q,%v; want %q,%v", k, got, ok, w, has)
		}
	}
}

func TestReportLog_AfterAndWrap(t *testing.T) {
	l := NewReportLog()
	if l.Epoch() == "" || l.Epoch() == NewReportLog().Epoch() {
		t.Error("each log has its own non-empty epoch")
	}
	if got := l.After(0); got == nil || len(got) != 0 {
		t.Errorf("empty log: want empty non-nil slice, got %#v", got)
	}
	var seen []uint64
	l.Subscribe(func(r proto.ChatReport) { seen = append(seen, r.Seq) })
	for i := 0; i < 300; i++ {
		if r := l.Add(proto.ChatReport{ChatID: "c"}); r.Seq != uint64(i+1) {
			t.Fatalf("Add %d assigned seq %d", i, r.Seq)
		}
	}
	all := l.After(0)
	if len(all) != ReportLogSize || all[0].Seq != 45 || all[len(all)-1].Seq != 300 {
		t.Fatalf("want the last %d (45..300), got %d: %d..%d", ReportLogSize, len(all), all[0].Seq, all[len(all)-1].Seq)
	}
	for i := 1; i < len(all); i++ {
		if all[i].Seq <= all[i-1].Seq {
			t.Fatal("seqs must strictly increase")
		}
	}
	if got := l.After(298); len(got) != 2 || got[0].Seq != 299 {
		t.Errorf("After(298): %+v", got)
	}
	if got := l.After(300); len(got) != 0 {
		t.Errorf("After(latest) must be empty: %+v", got)
	}
	if len(seen) != 300 || seen[299] != 300 {
		t.Errorf("subscriber saw %d reports", len(seen))
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("héllo wörld", 5); got != "héll…" {
		t.Errorf("got %q", got)
	}
	if got := truncateRunes("short", 300); got != "short" {
		t.Errorf("got %q", got)
	}
}
