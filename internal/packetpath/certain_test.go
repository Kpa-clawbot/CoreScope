package packetpath

import (
	"strings"
	"testing"
)

func TestResolveHops(t *testing.T) {
	known := map[string]string{"dd": "dd01", "ee": "ee01"}
	node := func(hop string) (string, bool) { pk, ok := known[hop]; return pk, ok }
	const txt = 0x02
	for _, c := range []struct {
		name, hops, from string
		payload          byte
		want             string
	}{
		{"known and unknown", "dd ff ee", "", txt, "dd01 - ee01"},
		{"not the originator", "dd ee", "DD01", txt, "- ee01"},
		{"a flood visits a node once", "dd ee dd", "", txt, "dd01 ee01 -"},
		{"also past an unknown hop", "dd ff dd", "", txt, "dd01 - -"},
		{"TRACE may revisit", "dd ee dd", "", PayloadTRACE, "dd01 ee01 dd01"},
		{"TRACE may return to the originator", "dd ee", "ee01", PayloadTRACE, "dd01 ee01"},
		{"TRACE never names the adjacent hop", "dd dd", "", PayloadTRACE, "dd01 -"},
	} {
		var got []string
		for _, p := range ResolveHops(strings.Fields(c.hops), c.from, c.payload, node) {
			if p == nil {
				got = append(got, "-")
			} else {
				got = append(got, *p)
			}
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s: got %q, want %q", c.name, g, c.want)
		}
	}
	if got := ResolveHops(nil, "", txt, node); got != nil {
		t.Errorf("no hops: got %v, want nil", got)
	}
}

func TestCanAppearInPath(t *testing.T) {
	for role, want := range map[string]bool{
		"repeater": true, "Repeater": true, "room_server": true, "room": true,
		"companion": false, "sensor": false, "": false,
	} {
		if got := CanAppearInPath(role); got != want {
			t.Errorf("CanAppearInPath(%q) = %v, want %v", role, got, want)
		}
	}
}
