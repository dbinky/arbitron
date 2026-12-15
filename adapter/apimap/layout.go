package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

// LayoutView copies a domain layout view into its apidto twin. Every nil
// pointer, nil slice and nil map stays nil so omitempty and null behave
// exactly as when the domain value was encoded directly.
func LayoutView(v layout.View) *apidto.LayoutView {
	out := &apidto.LayoutView{
		SavedRevision:     v.SavedRevision,
		JobGeneration:     v.JobGeneration,
		ResultGeneration:  v.ResultGeneration,
		State:             string(v.State),
		DisplayStatus:     string(v.DisplayStatus),
		Stage:             string(v.Stage),
		AttemptsUsed:      v.AttemptsUsed,
		AttemptLimit:      v.AttemptLimit,
		Findings:          layoutFindings(v.Findings),
		FailureStage:      string(v.FailureStage),
		FailureReason:     v.FailureReason,
		Provenance:        string(v.Provenance),
		Unreviewed:        v.Unreviewed,
		RetryEligible:     v.RetryEligible,
		Available:         v.Available,
		AvailabilityError: v.AvailabilityError,
	}
	if v.Evidence != nil {
		e := layoutEvidence(*v.Evidence)
		out.Evidence = &e
	}
	if v.Contract != nil {
		c := layoutContract(*v.Contract)
		out.Contract = &c
	}
	if v.Geometry != nil {
		g := layoutGeometry(*v.Geometry)
		out.Geometry = &g
	}
	if v.Groups != nil {
		g := layoutGroupGraph(*v.Groups)
		out.Groups = &g
	}
	if v.Retained != nil {
		r := layoutRetained(*v.Retained)
		out.Retained = &r
	}
	return out
}

// LayoutRetryAck projects an accepted retry.
func LayoutRetryAck(a layout.RetryAck) apidto.LayoutRetryAck {
	return apidto.LayoutRetryAck{
		SavedRevision: a.SavedRevision,
		JobGeneration: a.JobGeneration,
		State:         string(a.State),
		DisplayStatus: string(a.DisplayStatus),
	}
}

// mapSlice converts a slice element-wise, preserving nil.
func mapSlice[S, D any](in []S, f func(S) D) []D {
	if in == nil {
		return nil
	}
	out := make([]D, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

func layoutFindings(in []layout.Finding) []apidto.LayoutFinding {
	return mapSlice(in, func(f layout.Finding) apidto.LayoutFinding {
		return apidto.LayoutFinding{
			Criterion: string(f.Criterion), Severity: string(f.Severity), Source: string(f.Source),
			NodeIDs: f.NodeIDs, EdgeOrdinals: f.EdgeOrdinals, Evidence: f.Evidence,
		}
	})
}

func layoutPoint(p layout.Point) apidto.LayoutPoint { return apidto.LayoutPoint{X: p.X, Y: p.Y} }

func layoutRect(r layout.Rect) apidto.LayoutRect {
	return apidto.LayoutRect{X: r.X, Y: r.Y, W: r.W, H: r.H}
}

func layoutEvidence(e layout.Evidence) apidto.LayoutEvidence {
	return apidto.LayoutEvidence{
		GeometryDigest:  e.GeometryDigest,
		RendererVersion: e.RendererVersion,
		Contract:        layoutContract(e.Contract),
		FontsReady:      e.FontsReady,
		Zoom:            e.Zoom,
		Tiles:           e.Tiles,
		Artifacts: mapSlice(e.Artifacts, func(a layout.Artifact) apidto.LayoutArtifact {
			return apidto.LayoutArtifact{Kind: a.Kind, Path: a.Path, SHA256: a.SHA256, Region: layoutRect(a.Region), Scale: a.Scale}
		}),
		ReviewedAt: e.ReviewedAt,
	}
}

func layoutContract(c layout.RendererContract) apidto.LayoutRendererContract {
	return apidto.LayoutRendererContract{
		Version: c.Version, FontFamily: c.FontFamily, FontPackage: c.FontPackage,
		NodeLabelFontPx: c.NodeLabelFontPx, NodeLabelWeight: c.NodeLabelWeight,
		NodeTypeFontPx: c.NodeTypeFontPx, NodeTypeWeight: c.NodeTypeWeight,
		EdgeLabelFontPx: c.EdgeLabelFontPx, EdgeLabelWeight: c.EdgeLabelWeight,
		LineHeight: c.LineHeight, NodePaddingX: c.NodePaddingX, NodePaddingY: c.NodePaddingY,
		NodeBorderPx: c.NodeBorderPx, NodeTypeBarPx: c.NodeTypeBarPx, NodeTextGapPx: c.NodeTextGapPx,
		NodeMinWidth: c.NodeMinWidth, NodeTextMaxWidth: c.NodeTextMaxWidth,
		EdgeLabelPaddingX: c.EdgeLabelPaddingX, EdgeLabelPaddingY: c.EdgeLabelPaddingY, EdgeLabelMaxWidth: c.EdgeLabelMaxWidth,
		StrokePx: c.StrokePx, ArrowPx: c.ArrowPx, CrossingTreatment: c.CrossingTreatment, CrossingGapPx: c.CrossingGapPx,
		CornerRadiusPx: c.CornerRadiusPx, ForwardColor: c.ForwardColor, LoopReturnColor: c.LoopReturnColor,
		LoopReturnDash: c.LoopReturnDash, PracticalZoom: c.PracticalZoom, MinReadableTextPx: c.MinReadableTextPx,
		MinContrastRatio: c.MinContrastRatio, MinClearancePx: c.MinClearancePx,
		GroupPaddingPx: c.GroupPaddingPx, GroupTaskGapPx: c.GroupTaskGapPx, GroupRowGapPx: c.GroupRowGapPx,
		GroupMinWidth: c.GroupMinWidth, GroupHeaderMinHeight: c.GroupHeaderMinHeight,
		GroupFooterMinHeight: c.GroupFooterMinHeight, GroupTaskMinHeight: c.GroupTaskMinHeight,
		GroupConnectorDash: c.GroupConnectorDash,
	}
}

func layoutAttachment(a layout.Attachment) apidto.LayoutAttachment {
	return apidto.LayoutAttachment{NodeID: a.NodeID, ElementID: a.ElementID, Side: string(a.Side), Point: layoutPoint(a.Point)}
}

func layoutGeometry(g layout.Geometry) apidto.LayoutGeometry {
	o := g.Options
	return apidto.LayoutGeometry{
		Format:   g.Format,
		Contract: layoutContract(g.Contract),
		Options: apidto.LayoutOptions{
			RankSpacing: o.RankSpacing, NodeSpacing: o.NodeSpacing, LaneSeparation: o.LaneSeparation,
			GutterWidth: o.GutterWidth, LabelGap: o.LabelGap, PortSpacing: o.PortSpacing,
			NodeTextSlack: o.NodeTextSlack, DummyWidth: o.DummyWidth, CrossingSweeps: o.CrossingSweeps, Margin: o.Margin,
		},
		Nodes: mapSlice(g.Nodes, func(n layout.NodeBox) apidto.LayoutNodeBox {
			return apidto.LayoutNodeBox{ID: n.ID, Box: layoutRect(n.Box), Text: n.Text, TypeCaption: n.TypeCaption, TextLines: n.TextLines, Rank: n.Rank}
		}),
		Edges: mapSlice(g.Edges, func(e layout.EdgeRoute) apidto.LayoutEdgeRoute {
			out := apidto.LayoutEdgeRoute{
				Ordinal: e.Ordinal, Source: e.Source, Target: e.Target, Output: e.Output, Label: e.Label,
				Kind: string(e.Kind), Side: string(e.Side), Lane: e.Lane, Points: mapSlice(e.Points, layoutPoint),
				SourceAttach: layoutAttachment(e.SourceAttach), TargetAttach: layoutAttachment(e.TargetAttach),
			}
			if e.Text != nil {
				out.Text = &apidto.LayoutLabelBox{Text: e.Text.Text, Box: layoutRect(e.Text.Box), Lines: e.Text.Lines}
			}
			return out
		}),
		Crossings: mapSlice(g.Crossings, func(c layout.Crossing) apidto.LayoutCrossing {
			return apidto.LayoutCrossing{Point: layoutPoint(c.Point), Over: c.Over, Under: c.Under}
		}),
		GroupElements: mapSlice(g.GroupElements, func(e layout.GroupElement) apidto.LayoutGroupElement {
			out := apidto.LayoutGroupElement{
				ID: e.ID, GroupNodeID: e.GroupNodeID, TaskKey: e.TaskKey, Role: e.Role, Box: layoutRect(e.Box),
				Texts: mapSlice(e.Texts, func(t layout.GroupText) apidto.LayoutGroupText {
					return apidto.LayoutGroupText{Key: t.Key, Text: t.Text, Style: string(t.Style), Box: layoutRect(t.Box), Lines: t.Lines}
				}),
			}
			if e.OverlayBox != nil {
				r := layoutRect(*e.OverlayBox)
				out.OverlayBox = &r
			}
			return out
		}),
		GroupLanes: mapSlice(g.GroupLanes, func(l layout.GroupLane) apidto.LayoutGroupLane {
			return apidto.LayoutGroupLane{GroupNodeID: l.GroupNodeID, TaskKey: l.TaskKey, Box: layoutRect(l.Box), NodeIDs: l.NodeIDs}
		}),
		GroupConnectors: mapSlice(g.GroupConnectors, func(c layout.GroupConnector) apidto.LayoutGroupConnector {
			return apidto.LayoutGroupConnector{
				ID: c.ID, GroupNodeID: c.GroupNodeID, TaskKey: c.TaskKey, Kind: c.Kind,
				SourceElementID: c.SourceElementID, TargetElementID: c.TargetElementID,
				Points: mapSlice(c.Points, layoutPoint), SourceAttach: layoutAttachment(c.SourceAttach), TargetAttach: layoutAttachment(c.TargetAttach),
			}
		}),
		GroupCrossings: mapSlice(g.GroupCrossings, func(c layout.GroupCrossing) apidto.LayoutGroupCrossing {
			return apidto.LayoutGroupCrossing{Point: layoutPoint(c.Point), Over: c.Over, Under: c.Under}
		}),
		Canvas: layoutRect(g.Canvas),
	}
}

func layoutBodyOwner(b workflow.BodyOwner) apidto.LayoutBodyOwner {
	return apidto.LayoutBodyOwner{GroupNodeID: b.GroupNodeID, TaskKey: b.TaskKey}
}

func layoutGroupGraph(g workflow.GroupGraph) apidto.LayoutGroupGraph {
	out := apidto.LayoutGroupGraph{Order: g.Order}
	if g.Groups != nil {
		out.Groups = make(map[string]*apidto.LayoutGroupScope, len(g.Groups))
		for k, s := range g.Groups {
			if s == nil {
				out.Groups[k] = nil
				continue
			}
			scope := apidto.LayoutGroupScope{
				NodeID: s.NodeID,
				Config: apidto.LayoutGroupConfig{
					Form: s.Config.Form,
					Tasks: mapSlice(s.Config.Tasks, func(t workflow.GroupTask) apidto.LayoutGroupTask {
						return apidto.LayoutGroupTask{Key: t.Key, Entry: t.Entry, Workflow: t.Workflow, Inputs: t.Inputs}
					}),
					CompletionRule: s.Config.CompletionRule, UnfinishedBehavior: s.Config.UnfinishedBehavior,
					GatherMode: s.Config.GatherMode, RepoPath: s.Config.RepoPath,
					ResolverProfile: s.Config.ResolverProfile, ResolverPromptFile: s.Config.ResolverPromptFile,
				},
				Bodies: s.Bodies, Nested: s.Nested, SuccessTarget: s.SuccessTarget, FailureTarget: s.FailureTarget,
			}
			if s.Parent != nil {
				p := layoutBodyOwner(*s.Parent)
				scope.Parent = &p
			}
			out.Groups[k] = &scope
		}
	}
	if g.Owner != nil {
		out.Owner = make(map[string]apidto.LayoutBodyOwner, len(g.Owner))
		for k, b := range g.Owner {
			out.Owner[k] = layoutBodyOwner(b)
		}
	}
	return out
}

func layoutRetained(r workflow.RetainedLayout) apidto.LayoutRetained {
	out := apidto.LayoutRetained{Source: string(r.Source), FromRevision: r.FromRevision, FromGeneration: r.FromGeneration}
	if r.Positions != nil {
		out.Positions = make(map[string]apidto.LayoutNodePosition, len(r.Positions))
		for k, p := range r.Positions {
			out.Positions[k] = apidto.LayoutNodePosition{X: p.X, Y: p.Y}
		}
	}
	return out
}
