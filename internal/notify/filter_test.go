package notify

import (
	"errors"
	"slices"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/profile"
)

func TestEntryFilter(t *testing.T) {
	s := &Service{Network: &profile.Network{Categories: []profile.Category{
		{Name: "Structure fire", Codes: []string{"HSF*"}}, {Name: "Grass fire", Codes: []string{"GRS*"}}, {Name: "Medical", Codes: []string{"MED*"}},
	}}}
	str := func(v string) *string { return &v }
	cat := func(t *string) *string { return Category(s.Categories(), s.category, t) }

	// A page's category, as the database is asked about it: nil for no type
	// and for a type in no category, which every filter passes (R93j).
	for _, c := range []struct {
		t    *string
		want *string
	}{{nil, nil}, {str(""), nil}, {str("XYZ1"), nil}, {str("HSF2"), str("Structure fire")}, {str("MED1"), str("Medical")}} {
		got := cat(c.t)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("category of %v: %v, want %v", c.t, got, c.want)
		}
	}
	// What's kept: the profile's categories only, each once, in its order.
	got, err := s.validOff([]string{"Medical", "Structure fire", "Medical"})
	if err != nil || !slices.Equal(got, []string{"Structure fire", "Medical"}) {
		t.Errorf("validOff: %q, %v", got, err)
	}
	if got, err := s.validOff(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("validOff(nil): %#v, %v", got, err)
	}
	var r *Refusal
	for _, bad := range [][]string{{"Other"}, {"medical"}, {""}} {
		if _, err := s.validOff(bad); !errors.As(err, &r) || r.Code != "bad_category" {
			t.Errorf("validOff(%q): %v", bad, err)
		}
	}
	// One the profile dropped counts for nothing.
	if got := s.stillOff([]string{"Rescue", "Medical"}); !slices.Equal(got, []string{"Medical"}) {
		t.Errorf("stillOff: %q", got)
	}
}
