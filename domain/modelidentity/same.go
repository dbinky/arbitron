package modelidentity

// SameFamily reports whether two models on the same route provider belong to
// the same vendor family.
func SameFamily(routeProvider, a, b string) bool {
	return ClassifyFamily(routeProvider, a) == ClassifyFamily(routeProvider, b)
}
