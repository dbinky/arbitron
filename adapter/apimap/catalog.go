package apimap

import (
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/modelcatalog"
)

// formatRFC3339UTC is the single time format of new REST responses.
func formatRFC3339UTC(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// CatalogView projects the already-redacted public catalog; every collection is non-nil.
func CatalogView(v modelcatalog.PublicCatalogView) apidto.CatalogView {
	out := apidto.CatalogView{
		Entries:          make([]apidto.CatalogEntry, 0, len(v.Entries)),
		UnmatchedTargets: make([]apidto.FollowTarget, 0, len(v.UnmatchedTargets)),
		Reports:          make([]apidto.RefreshReport, 0, len(v.Reports)),
	}
	for _, e := range v.Entries {
		entry := apidto.CatalogEntry{
			CanonicalID:    e.CanonicalID,
			Provider:       e.Provider,
			NativeID:       e.NativeID,
			Tier:           e.Tier,
			PolicyRevision: e.PolicyRevision,
			SpecificModel:  e.SpecificModel,
			Usability:      e.Usability,
			Paths:          make([]apidto.CatalogPath, 0, len(e.Paths)),
		}
		for _, p := range e.Paths {
			entry.Paths = append(entry.Paths, apidto.CatalogPath{
				PathKey:        p.PathKey,
				ConfigRevision: p.ConfigRevision,
				State:          p.State,
				CheckedAt:      formatRFC3339UTC(p.CheckedAt),
			})
		}
		out.Entries = append(out.Entries, entry)
	}
	for _, ft := range v.UnmatchedTargets {
		out.UnmatchedTargets = append(out.UnmatchedTargets, apidto.FollowTarget{Provider: ft.Provider, Tier: ft.Tier})
	}
	for _, r := range v.Reports {
		out.Reports = append(out.Reports, RefreshReport(r))
	}
	return out
}

// RefreshReport projects one redacted refresh report; maps and slices are non-nil.
func RefreshReport(r modelcatalog.PublicRefreshReport) apidto.RefreshReport {
	out := apidto.RefreshReport{
		ID:                 r.ID,
		At:                 formatRFC3339UTC(r.At),
		SliceStatus:        catalogStatusMap(r.SliceStatus),
		PathStatus:         catalogStatusMap(r.PathStatus),
		Changes:            make([]apidto.Advancement, 0, len(r.Changes)),
		PublicationPending: r.PublicationPending,
		AnnouncementError:  r.AnnouncementError,
	}
	for _, c := range r.Changes {
		out.Changes = append(out.Changes, apidto.Advancement{
			ID:          c.ID,
			RefreshID:   c.RefreshID,
			Alias:       c.Alias,
			FromModel:   c.FromModel,
			ToModel:     c.ToModel,
			CanonicalID: c.CanonicalID,
			Revision:    c.Revision,
			At:          formatRFC3339UTC(c.At),
		})
	}
	return out
}

func catalogStatusMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
