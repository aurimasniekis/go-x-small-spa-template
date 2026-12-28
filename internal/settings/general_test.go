package settings

import (
	"testing"
	// As cmd/starter has it: zone names work whatever the machine's zoneinfo
	// has, so also in an image without one.
	_ "time/tzdata"

	"github.com/aurimasniekis/go-x/apperr"
)

// The interface lists zones under their current names. Names stored before a
// rename stay valid.
func TestGeneralTimezone(t *testing.T) {
	for zone, ok := range map[string]bool{
		"": true, "UTC": true, "Europe/Vilnius": true,
		"Asia/Kolkata": true, "Asia/Kathmandu": true, "Europe/Kyiv": true, "America/Nuuk": true, "Pacific/Kanton": true,
		"Asia/Calcutta": true, "Asia/Katmandu": true, "Europe/Kiev": true, "America/Godthab": true,
		"Local": false, "Mars/Olympus": false,
	} {
		s := GeneralValues{InstanceName: "x", Timezone: zone}
		var v apperr.Validation
		General.validate(&s, &v)
		if got := v.Err() == nil; got != ok {
			t.Errorf("%q: accepted %v, want %v (%v)", zone, got, ok, v.Err())
		}
	}
}
