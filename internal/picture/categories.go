// Package picture is what is on the map right now. Step 1 holds only the names rules are written against.
package picture

// Domains returns the kinds of blip: ships and aircraft.
func Domains() []string {
	return []string{"ship", "plane"}
}

// ShipCategories returns what a ship can be, in the order the page lists them.
func ShipCategories() []string {
	return []string{"cargo", "tanker", "passenger", "fast ferry", "tug", "pilot", "rescue", "police",
		"work boat", "fishing", "sailing", "pleasure", "other"}
}

// PlaneCategories returns what an aircraft can be.
func PlaneCategories() []string {
	return []string{"airliner", "light aircraft", "helicopter", "fast jet", "glider", "balloon", "drone", "aircraft"}
}

// Categories returns every category: ships, aircraft, then "military" (hidden unless the admin switch is on, D11).
func Categories() []string {
	all := append(ShipCategories(), PlaneCategories()...)
	return append(all, "military")
}
