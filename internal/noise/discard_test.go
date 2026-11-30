package noise

import (
	"testing"
	"time"
)

// A165: R35i's decision rule, each safeguard on its own.
func TestA165Decide(t *testing.T) {
	sent := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	on := Setting{Discard: true, Since: sent.Add(-time.Hour)}
	at := sent.Add(Hold)
	page := func() Facts {
		return Facts{SentAt: sent, Marked: true, Clients: 1, Listening: []string{"b", "c"}}
	}
	cases := []struct {
		name    string
		f       func(*Facts)
		s       Setting
		now     time.Time
		discard bool
		why     string
	}{
		{"marked, two listening, unused, after turning on: discarded at 10 minutes", nil, on, at, true, ""},
		{"(1) not at 9 minutes 59 seconds", nil, on, at.Add(-time.Second), false, KeepNotSettled},
		{"(1) no longer marked", func(f *Facts) { f.Marked = false }, on, at, false, KeepNotMarked},
		{"(1) a second receiver's copy", func(f *Facts) { f.Clients = 2 }, on, at, false, KeepNotMarked},
		{"(2) one other receiver listening", func(f *Facts) { f.Listening = []string{"b"} }, on, at, false, KeepListening},
		{"(2) none listening", func(f *Facts) { f.Listening = nil }, on, at, false, KeepListening},
		{"(2) three listening", func(f *Facts) { f.Listening = []string{"b", "c", "d"} }, on, at, true, ""},
		{"(3) an integration's delivery", func(f *Facts) { f.Delivered = true }, on, at, false, KeepUsed},
		{"(3) in a large event", func(f *Facts) { f.InEvent = true }, on, at, false, KeepUsed},
		{"(3) in an album", func(f *Facts) { f.InAlbum = true }, on, at, false, KeepUsed},
		{"(4) restored before", func(f *Facts) { f.Kept = true }, on, at, false, KeepRestored},
		{"(5) sent before turning on", nil, Setting{Discard: true, Since: sent.Add(time.Second)}, at, false, KeepBefore},
		{"(5) earlier pages asked for", nil, Setting{Discard: true, Since: sent.Add(time.Second), Earlier: true}, at, true, ""},
		{"off by default", nil, Setting{}, at, false, KeepOff},
		{"turned off", nil, Setting{Discard: false, Since: sent.Add(-time.Hour)}, at.Add(time.Hour), false, KeepOff},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := page()
			if c.f != nil {
				c.f(&f)
			}
			got, why := Decide(f, c.s, c.now)
			if got != c.discard || why != c.why {
				t.Errorf("Decide = %v, %q; want %v, %q", got, why, c.discard, c.why)
			}
		})
	}
}

func TestA165Why(t *testing.T) {
	got := Why("Client A", []Client{{ID: "b", Name: "Client B"}, {ID: "c", Name: "Client C"}})
	want := "Heard only by Client A while Client B and Client C were listening; matched no format; nothing else to its capcode was really heard"
	if got != want {
		t.Errorf("Why = %q\nwant %q", got, want)
	}
	if got := andList([]string{"X", "Y", "Z"}); got != "X, Y and Z" {
		t.Errorf("andList = %q", got)
	}
}
