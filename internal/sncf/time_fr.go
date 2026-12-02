package sncf

import (
	"fmt"
	"sync"
	"time"
	_ "time/tzdata"
)

var (
	parisLocOnce sync.Once
	parisLoc     *time.Location
)

// ParisLocation retourne le fuseau horaire officiel français (Europe/Paris).
func ParisLocation() *time.Location {
	parisLocOnce.Do(func() {
		loc, err := time.LoadLocation("Europe/Paris")
		if err != nil {
			loc = time.FixedZone("CET", 3600)
		}
		parisLoc = loc
	})
	return parisLoc
}

// NowParis retourne l'heure courante en France métropolitaine (Europe/Paris).
func NowParis() time.Time {
	return time.Now().In(ParisLocation())
}

// ParisSecondsSinceMidnight retourne le nombre de secondes écoulées depuis minuit (heure de Paris).
func ParisSecondsSinceMidnight(t time.Time) int {
	pt := t.In(ParisLocation())
	return pt.Hour()*3600 + pt.Minute()*60 + pt.Second()
}

// FormatDelayMinutes formate un retard en minutes de façon lisible (ex: "10 min", "1h05").
func FormatDelayMinutes(m int) string {
	if m <= 0 {
		return "0 min"
	}
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	h := m / 60
	rem := m % 60
	if rem == 0 {
		return fmt.Sprintf("%dh00", h)
	}
	return fmt.Sprintf("%dh%02d", h, rem)
}
