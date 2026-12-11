package packetpath

import "math"

// A link longer than FarLinkKm needs better evidence than a unique prefix: a
// relay that never advertised here can share a 1- or 2-byte prefix with a
// known one far away. It counts when a packet with FarLinkHashBytes prefixes
// took it.
const (
	FarLinkKm        = 100.0
	FarLinkHashBytes = 3
)

// EarthRadiusKm is the sphere HaversineKm measures on.
const EarthRadiusKm = 6371.0

// HaversineKm is the great-circle distance between two positions in degrees.
func HaversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	return EarthRadiusKm * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}
