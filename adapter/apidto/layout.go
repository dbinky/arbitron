package apidto

import "time"

// LayoutView is the arrangement status of a workflow or instance revision. It
// is a field-for-field copy of domain/layout.View (and its nested types), so
// this package need not import the domain.
type LayoutView struct {
	SavedRevision     string                  `json:"savedRevision"`
	JobGeneration     int64                   `json:"jobGeneration"`
	ResultGeneration  int64                   `json:"resultGeneration"`
	State             string                  `json:"state,omitempty"`
	DisplayStatus     string                  `json:"displayStatus"`
	Stage             string                  `json:"stage,omitempty"`
	AttemptsUsed      int                     `json:"attemptsUsed"`
	AttemptLimit      int                     `json:"attemptLimit"`
	Findings          []LayoutFinding         `json:"findings"`
	FailureStage      string                  `json:"failureStage,omitempty"`
	FailureReason     string                  `json:"failureReason,omitempty"`
	Evidence          *LayoutEvidence         `json:"evidence,omitempty"`
	Contract          *LayoutRendererContract `json:"contract,omitempty"`
	Geometry          *LayoutGeometry         `json:"geometry,omitempty"`
	Groups            *LayoutGroupGraph       `json:"groups,omitempty"`
	Retained          *LayoutRetained         `json:"retained,omitempty"`
	Provenance        string                  `json:"provenance"`
	Unreviewed        bool                    `json:"unreviewed"`
	RetryEligible     bool                    `json:"retryEligible"`
	Available         bool                    `json:"available"`
	AvailabilityError string                  `json:"availabilityError,omitempty"`
}

// LayoutRetryAck acknowledges an accepted layout retry (HTTP 202).
type LayoutRetryAck struct {
	SavedRevision string `json:"savedRevision"`
	JobGeneration int64  `json:"jobGeneration"`
	State         string `json:"state"`
	DisplayStatus string `json:"displayStatus"`
}

// LayoutFinding is one readability issue of one candidate.
type LayoutFinding struct {
	Criterion    string   `json:"criterion"`
	Severity     string   `json:"severity"`
	Source       string   `json:"source"`
	NodeIDs      []string `json:"nodeIds,omitempty"`
	EdgeOrdinals []int    `json:"edgeOrdinals,omitempty"`
	Evidence     string   `json:"evidence"`
}

// LayoutEvidence binds a review to the candidate and renderer examined.
type LayoutEvidence struct {
	GeometryDigest  string                 `json:"geometryDigest"`
	RendererVersion string                 `json:"rendererVersion"`
	Contract        LayoutRendererContract `json:"contract"`
	FontsReady      bool                   `json:"fontsReady"`
	Zoom            float64                `json:"zoom"`
	Tiles           int                    `json:"tiles"`
	Artifacts       []LayoutArtifact       `json:"artifacts"`
	ReviewedAt      time.Time              `json:"reviewedAt"`
}

// LayoutArtifact identifies an overview screenshot or readable-scale tile.
type LayoutArtifact struct {
	Kind   string     `json:"kind"`
	Path   string     `json:"path"`
	SHA256 string     `json:"sha256"`
	Region LayoutRect `json:"region"`
	Scale  float64    `json:"scale"`
}

// LayoutPoint is a canvas coordinate.
type LayoutPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// LayoutRect is an axis-aligned box with a top-left origin.
type LayoutRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// LayoutRendererContract pins the renderer typography and spacing policy.
type LayoutRendererContract struct {
	Version              string  `json:"version"`
	FontFamily           string  `json:"fontFamily"`
	FontPackage          string  `json:"fontPackage"`
	NodeLabelFontPx      float64 `json:"nodeLabelFontPx"`
	NodeLabelWeight      int     `json:"nodeLabelWeight"`
	NodeTypeFontPx       float64 `json:"nodeTypeFontPx"`
	NodeTypeWeight       int     `json:"nodeTypeWeight"`
	EdgeLabelFontPx      float64 `json:"edgeLabelFontPx"`
	EdgeLabelWeight      int     `json:"edgeLabelWeight"`
	LineHeight           float64 `json:"lineHeight"`
	NodePaddingX         float64 `json:"nodePaddingX"`
	NodePaddingY         float64 `json:"nodePaddingY"`
	NodeBorderPx         float64 `json:"nodeBorderPx"`
	NodeTypeBarPx        float64 `json:"nodeTypeBarPx"`
	NodeTextGapPx        float64 `json:"nodeTextGapPx"`
	NodeMinWidth         float64 `json:"nodeMinWidth"`
	NodeTextMaxWidth     float64 `json:"nodeTextMaxWidth"`
	EdgeLabelPaddingX    float64 `json:"edgeLabelPaddingX"`
	EdgeLabelPaddingY    float64 `json:"edgeLabelPaddingY"`
	EdgeLabelMaxWidth    float64 `json:"edgeLabelMaxWidth"`
	StrokePx             float64 `json:"strokePx"`
	ArrowPx              float64 `json:"arrowPx"`
	CrossingTreatment    string  `json:"crossingTreatment"`
	CrossingGapPx        float64 `json:"crossingGapPx"`
	CornerRadiusPx       float64 `json:"cornerRadiusPx"`
	ForwardColor         string  `json:"forwardColor"`
	LoopReturnColor      string  `json:"loopReturnColor"`
	LoopReturnDash       string  `json:"loopReturnDash"`
	PracticalZoom        float64 `json:"practicalZoom"`
	MinReadableTextPx    float64 `json:"minReadableTextPx"`
	MinContrastRatio     float64 `json:"minContrastRatio"`
	MinClearancePx       float64 `json:"minClearancePx"`
	GroupPaddingPx       float64 `json:"groupPaddingPx"`
	GroupTaskGapPx       float64 `json:"groupTaskGapPx"`
	GroupRowGapPx        float64 `json:"groupRowGapPx"`
	GroupMinWidth        float64 `json:"groupMinWidth"`
	GroupHeaderMinHeight float64 `json:"groupHeaderMinHeight"`
	GroupFooterMinHeight float64 `json:"groupFooterMinHeight"`
	GroupTaskMinHeight   float64 `json:"groupTaskMinHeight"`
	GroupConnectorDash   string  `json:"groupConnectorDash"`
}

// LayoutGeometry reproduces one reviewed candidate.
type LayoutGeometry struct {
	Format          string                 `json:"format"`
	Contract        LayoutRendererContract `json:"contract"`
	Options         LayoutOptions          `json:"options"`
	Nodes           []LayoutNodeBox        `json:"nodes"`
	Edges           []LayoutEdgeRoute      `json:"edges"`
	Crossings       []LayoutCrossing       `json:"crossings"`
	GroupElements   []LayoutGroupElement   `json:"groupElements,omitempty"`
	GroupLanes      []LayoutGroupLane      `json:"groupLanes,omitempty"`
	GroupConnectors []LayoutGroupConnector `json:"groupConnectors,omitempty"`
	GroupCrossings  []LayoutGroupCrossing  `json:"groupCrossings,omitempty"`
	Canvas          LayoutRect             `json:"canvas"`
}

// LayoutOptions is the arrangement policy a candidate was built with.
type LayoutOptions struct {
	RankSpacing    float64 `json:"rankSpacing"`
	NodeSpacing    float64 `json:"nodeSpacing"`
	LaneSeparation float64 `json:"laneSeparation"`
	GutterWidth    float64 `json:"gutterWidth"`
	LabelGap       float64 `json:"labelGap"`
	PortSpacing    float64 `json:"portSpacing"`
	NodeTextSlack  float64 `json:"nodeTextSlack"`
	DummyWidth     float64 `json:"dummyWidth"`
	CrossingSweeps int     `json:"crossingSweeps"`
	Margin         float64 `json:"margin"`
}

// LayoutNodeBox is one node's box and displayed text.
type LayoutNodeBox struct {
	ID          string     `json:"id"`
	Box         LayoutRect `json:"box"`
	Text        string     `json:"text"`
	TypeCaption string     `json:"typeCaption"`
	TextLines   int        `json:"textLines"`
	Rank        int        `json:"rank"`
}

// LayoutEdgeRoute is one routed edge occurrence.
type LayoutEdgeRoute struct {
	Ordinal      int              `json:"ordinal"`
	Source       string           `json:"source"`
	Target       string           `json:"target"`
	Output       string           `json:"output,omitempty"`
	Label        string           `json:"label,omitempty"`
	Kind         string           `json:"kind"`
	Side         string           `json:"side,omitempty"`
	Lane         int              `json:"lane,omitempty"`
	Points       []LayoutPoint    `json:"points"`
	SourceAttach LayoutAttachment `json:"sourceAttach"`
	TargetAttach LayoutAttachment `json:"targetAttach"`
	Text         *LayoutLabelBox  `json:"text,omitempty"`
}

// LayoutAttachment is where an edge meets a node boundary.
type LayoutAttachment struct {
	NodeID    string      `json:"nodeId"`
	ElementID string      `json:"elementId,omitempty"`
	Side      string      `json:"side"`
	Point     LayoutPoint `json:"point"`
}

// LayoutLabelBox is a branch label's text and box.
type LayoutLabelBox struct {
	Text  string     `json:"text"`
	Box   LayoutRect `json:"box"`
	Lines int        `json:"lines"`
}

// LayoutCrossing is a proper intersection between two edges.
type LayoutCrossing struct {
	Point LayoutPoint `json:"point"`
	Over  int         `json:"over"`
	Under int         `json:"under"`
}

// LayoutGroupText is one measured text block in a group element.
type LayoutGroupText struct {
	Key   string     `json:"key"`
	Text  string     `json:"text"`
	Style string     `json:"style"`
	Box   LayoutRect `json:"box"`
	Lines int        `json:"lines"`
}

// LayoutGroupElement decorates a group header or adds presentation content.
type LayoutGroupElement struct {
	ID          string            `json:"id"`
	GroupNodeID string            `json:"groupNodeId"`
	TaskKey     string            `json:"taskKey,omitempty"`
	Role        string            `json:"role"`
	Box         LayoutRect        `json:"box"`
	Texts       []LayoutGroupText `json:"texts"`
	OverlayBox  *LayoutRect       `json:"overlayBox,omitempty"`
}

// LayoutGroupLane records a task lane's immediate ownership.
type LayoutGroupLane struct {
	GroupNodeID string     `json:"groupNodeId"`
	TaskKey     string     `json:"taskKey"`
	Box         LayoutRect `json:"box"`
	NodeIDs     []string   `json:"nodeIds"`
}

// LayoutGroupConnector is a routed presentation link.
type LayoutGroupConnector struct {
	ID              string           `json:"id"`
	GroupNodeID     string           `json:"groupNodeId"`
	TaskKey         string           `json:"taskKey"`
	Kind            string           `json:"kind"`
	SourceElementID string           `json:"sourceElementId"`
	TargetElementID string           `json:"targetElementId"`
	Points          []LayoutPoint    `json:"points"`
	SourceAttach    LayoutAttachment `json:"sourceAttach"`
	TargetAttach    LayoutAttachment `json:"targetAttach"`
}

// LayoutGroupCrossing is an intersection involving a connector.
type LayoutGroupCrossing struct {
	Point LayoutPoint `json:"point"`
	Over  string      `json:"over"`
	Under string      `json:"under"`
}

// LayoutGroupGraph is the parallel-group ownership analysis shown with a view.
type LayoutGroupGraph struct {
	Groups map[string]*LayoutGroupScope `json:"groups"`
	Owner  map[string]LayoutBodyOwner   `json:"owner"`
	Order  []string                     `json:"order"`
}

// LayoutBodyOwner identifies one task body.
type LayoutBodyOwner struct {
	GroupNodeID string `json:"groupNodeId"`
	TaskKey     string `json:"taskKey"`
}

// LayoutGroupScope is the analysed structure of one parallel_group node.
type LayoutGroupScope struct {
	NodeID        string              `json:"nodeId"`
	Config        LayoutGroupConfig   `json:"config"`
	Parent        *LayoutBodyOwner    `json:"parent,omitempty"`
	Bodies        map[string][]string `json:"bodies"`
	Nested        []string            `json:"nested"`
	SuccessTarget string              `json:"successTarget"`
	FailureTarget string              `json:"failureTarget"`
}

// LayoutGroupConfig is a parallel_group node's configuration.
type LayoutGroupConfig struct {
	Form               string            `json:"form"`
	Tasks              []LayoutGroupTask `json:"tasks"`
	CompletionRule     string            `json:"completionRule"`
	UnfinishedBehavior string            `json:"unfinishedBehavior"`
	GatherMode         string            `json:"gatherMode"`
	RepoPath           string            `json:"repoPath,omitempty"`
	ResolverProfile    string            `json:"resolverProfile,omitempty"`
	ResolverPromptFile string            `json:"resolverPromptFile,omitempty"`
}

// LayoutGroupTask is one fixed task of a group.
type LayoutGroupTask struct {
	Key      string         `json:"key"`
	Entry    string         `json:"entry,omitempty"`
	Workflow string         `json:"workflow,omitempty"`
	Inputs   map[string]any `json:"inputs,omitempty"`
}

// LayoutRetained holds surviving node positions.
type LayoutRetained struct {
	Source         string                        `json:"source"`
	FromRevision   string                        `json:"fromRevision,omitempty"`
	FromGeneration int64                         `json:"fromGeneration,omitempty"`
	Positions      map[string]LayoutNodePosition `json:"positions,omitempty"`
}

// LayoutNodePosition is a node's top-left canvas coordinate.
type LayoutNodePosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
