package apidto

// LibraryListing is the canonical @lib listing: the caller's private library
// and the shared library. Both slices are always non-nil on the wire.
type LibraryListing struct {
	Private []string `json:"private"`
	Shared  []string `json:"shared"`
}
