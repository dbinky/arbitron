package engine

// ResolveNodeBinding exposes resolveNodeBinding to the external engine_test
// package, so seam tests can compare the displayed binding with what the real
// executors select.
var ResolveNodeBinding = resolveNodeBinding

// RetryGenerationEntries reports how many instances hold a retry generation,
// so an external test can pin that Retry's eligibility snapshot is a pure read:
// only a successful transition advances (and so creates) an entry.
func RetryGenerationEntries(e *Engine) int {
	n := 0
	e.retryGenerations.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}
