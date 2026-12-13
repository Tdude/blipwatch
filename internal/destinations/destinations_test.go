package destinations

import (
	"fmt"
	"testing"

	"github.com/Tdude/blipwatch/internal/picture"
)

func TestReadingADestination(t *testing.T) {
	cases := []struct{ text, country, kind string }{
		{"DEHAM", "DE", Place}, {"RU LED", "RU", Place}, {"ru.led", "RU", Place}, {"HAMBURG", "DE", Place},
		{"FI HEL>DE TRV", "DE", Place}, {"NO MON>FI PRV", "FI", Place}, {"FIHEL<>FIMHQ<>SESTO", "SE", Place},
		{"FI SKV > LT KLJ", "LT", Place}, {"UST-LUGA", "RU", Place}, {"ST PETERSBURG", "RU", Place},
		{"RU LED FOR ORDER", "RU", Place}, {"TALLINN OPL", "EE", Place}, {"KANTASATAMA - FIKTK", "FI", Place},
		{"PL SWI", "PL", Place}, {"FITKU-FILAN-SESTO", "SE", Place}, {"EG ALY", "EG", Place}, {"GDANSK", "PL", Place},
		{"KOKKOLA PILOT CH67", "FI", Place},
		// five-letter names that only look like port codes
		{"INKOO", "FI", Place}, {"VALKO", "FI", Place}, {"MUUGA", "EE", Place}, {"TOFTO", "", Unclear},
		{"FOR ORDERS", "", Working}, {"FISHFARMS CH16", "", Working}, {"CH 16 FOR INFO", "", Working},
		{"AALESUND", "NO", Place}, {"HARBOUR ASSISTANCE", "", Working}, {"FAIRWAY WORKS", "", Working},
		{"ML R  O", "", Unclear}, {"ORRENGRUND", "", Unclear}, {"", "", None}, {"  ..  ", "", None},
	}
	for _, c := range cases {
		if got := Read(c.text); got != (Reading{c.country, c.kind}) {
			t.Errorf("%q: %+v, want %s %s", c.text, got, c.country, c.kind)
		}
	}
	if BoundFor("FOR ORDERS") != nil || *BoundFor("DE TRV") != "DE" {
		t.Error("BoundFor")
	}
}

func TestManyDifferentTextsAreStillReadRight(t *testing.T) {
	for n := range cacheSize + 10 {
		Read(fmt.Sprintf("NOWHERE %d", n))
	}
	if got := Read("HAMBURG"); got.Country != "DE" {
		t.Errorf("after the memory was emptied: %+v", got)
	}
}

func ship(i int, destination, domain string) picture.Blip {
	return picture.Blip{ID: fmt.Sprintf("%s:%d", domain, i), Domain: domain, Category: "cargo", Destination: destination}
}

func TestSummaryCountsByCountry(t *testing.T) {
	s := Summarise([]picture.Blip{ship(1, "DEHAM", "ship"), ship(2, "KIEL", "ship"), ship(3, "GDYNIA", "ship"),
		ship(4, "FOR ORDERS", "ship"), ship(5, "", "ship"), ship(6, "XYZZY", "ship"), ship(7, "DEHAM", "plane")})
	if len(s.Countries) != 2 || s.Countries[0] != (Row{"DE", "Germany", 2, 11.2, 54.2}) || s.Countries[1].Name != "Poland" {
		t.Errorf("countries: %+v", s.Countries)
	}
	if s.Ships != 6 || s.Working != 1 || s.None != 1 || s.Unclear != 1 {
		t.Errorf("counts: %+v", s)
	}
	if Summarise(nil).Countries == nil {
		t.Error("no ships must give an empty list, not null")
	}
}
