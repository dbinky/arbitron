package apidto

// FileContent is the canonical JSON counterpart of a raw file read. Scope is
// present only when the caller selected one (workflowScope or @lib scope).
type FileContent struct {
	Workflow string `json:"workflow"`
	Path     string `json:"path"`
	Scope    string `json:"scope,omitempty"`
	Content  string `json:"content"`
}

// FileMutationResult is the canonical JSON counterpart of a file write/delete.
type FileMutationResult struct {
	Status string `json:"status"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Scope  string `json:"scope,omitempty"`
}

// IDStatusResult is the canonical JSON counterpart of a no-content delete or
// revoke addressed by id.
type IDStatusResult struct {
	Status string `json:"status"`
	ID     string `json:"id"`
}
