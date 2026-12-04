package apidto

// CatalogPath is one execution path's usability evidence for a catalog entry.
type CatalogPath struct {
	PathKey        string `json:"pathKey"`
	ConfigRevision string `json:"configRevision"`
	State          string `json:"state"`
	CheckedAt      string `json:"checkedAt"`
}

// CatalogEntry is one stored catalog model.
type CatalogEntry struct {
	CanonicalID    string        `json:"canonicalId"`
	Provider       string        `json:"provider"`
	NativeID       string        `json:"nativeId"`
	Tier           string        `json:"tier"`
	PolicyRevision int64         `json:"policyRevision"`
	SpecificModel  string        `json:"specificModel"`
	Usability      string        `json:"usability"`
	Paths          []CatalogPath `json:"paths"`
}

// Advancement is one following-profile model change made by a refresh.
type Advancement struct {
	ID          string `json:"id"`
	RefreshID   string `json:"refreshId"`
	Alias       string `json:"alias"`
	FromModel   string `json:"fromModel"`
	ToModel     string `json:"toModel"`
	CanonicalID string `json:"canonicalId"`
	Revision    int64  `json:"revision"`
	At          string `json:"at"`
}

// RefreshReport is the redacted report of one catalog refresh cycle.
type RefreshReport struct {
	ID                 string            `json:"id"`
	At                 string            `json:"at"`
	SliceStatus        map[string]string `json:"sliceStatus"`
	PathStatus         map[string]string `json:"pathStatus"`
	Changes            []Advancement     `json:"changes"`
	PublicationPending bool              `json:"publicationPending"`
	AnnouncementError  string            `json:"announcementError,omitempty"`
}

// CatalogView is the admin catalog listing.
type CatalogView struct {
	Entries          []CatalogEntry  `json:"entries"`
	UnmatchedTargets []FollowTarget  `json:"unmatchedTargets"`
	Reports          []RefreshReport `json:"reports"`
}

// PatternRule maps matching catalog model ids on any of Providers to Tier.
type PatternRule struct {
	Providers     []string `json:"providers"`
	Tier          string   `json:"tier"`
	Pattern       string   `json:"pattern"`
	VersionGroups []int    `json:"versionGroups"`
}

// IdentityPolicy is one revision of the model identity rule table.
type IdentityPolicy struct {
	Revision int64         `json:"revision"`
	Rules    []PatternRule `json:"rules"`
}
