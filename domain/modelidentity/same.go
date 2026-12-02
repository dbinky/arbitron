package modelidentity

// SameFamily reports whether two models on the same route provider belong to
// the same vendor family. An unresolved family is a refusal, never a match, so
// two unresolved models do not share a family.
func SameFamily(routeProvider, a, b string) bool {
	fa, fb := ClassifyFamily(routeProvider, a), ClassifyFamily(routeProvider, b)
	if fa == FamilyUnresolved || fb == FamilyUnresolved {
		return false
	}
	return fa == fb
}
