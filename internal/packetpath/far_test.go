package packetpath

import (
	"math"
	"testing"
)

func TestHaversineKm(t *testing.T) {
	// One degree of latitude on the sphere.
	if got, want := HaversineKm(50, 4, 51, 4), EarthRadiusKm*math.Pi/180; math.Abs(got-want) > 1e-6 {
		t.Errorf("one degree north = %f km, want %f", got, want)
	}
	if got := HaversineKm(50, 4, 50, 4); got != 0 {
		t.Errorf("same point = %f km", got)
	}
}
