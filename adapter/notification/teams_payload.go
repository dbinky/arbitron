package notification

import (
	"encoding/json"
	"time"

	"github.com/arbitron/arbitron/domain/notification"
)

// teamsMessage is the top-level Teams Workflows webhook envelope.
type teamsMessage struct {
	Type        string            `json:"type"`
	Attachments []teamsAttachment `json:"attachments"`
}

type teamsAttachment struct {
	ContentType string       `json:"contentType"`
	Content     adaptiveCard `json:"content"`
}

type adaptiveCard struct {
	Schema  string        `json:"$schema"`
	Type    string        `json:"type"`
	Version string        `json:"version"`
	Body    []cardElement `json:"body"`
	Actions []cardAction  `json:"actions,omitempty"`
}

type cardElement struct {
	Type   string     `json:"type"`
	Text   string     `json:"text,omitempty"`
	Size   string     `json:"size,omitempty"`
	Weight string     `json:"weight,omitempty"`
	Wrap   bool       `json:"wrap,omitempty"`
	Facts  []cardFact `json:"facts,omitempty"`
}

type cardFact struct {
	Title string `json:"title"`
	Value string `json:"value"`
}

type cardAction struct {
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// buildTeamsPayload renders a notification as a Teams Workflows Adaptive Card
// envelope. Pure: no I/O, no clock, no network. When baseURL is empty the
// Action.OpenUrl deep link is omitted and the card remains valid.
func buildTeamsPayload(n *notification.Notification, baseURL string) ([]byte, error) {
	title := "Workflow " + n.WorkflowName + ": " + string(n.Type)
	switch n.Type {
	case notification.TypeProfileRefusesTriggers:
		// WorkflowName carries "profile <alias>"; the reason is in the boot log.
		title = n.WorkflowName + " will refuse triggers: set a fixed model version (reason in the server log)"
	case notification.TypeWorkspacesExpiring:
		title = "Workspace cleanup"
	}
	// A workspace expiry warning covers many runs, so it names and links none.
	hasInstance := n.Type != notification.TypeWorkspacesExpiring

	body := []cardElement{{Type: "TextBlock", Size: "Medium", Weight: "Bolder", Text: title}}
	if n.Type == notification.TypeWorkspacesExpiring && n.Message != "" {
		// A TextBlock renders markdown, and the message holds a workflow name.
		body = append(body, cardElement{Type: "TextBlock", Text: modelCardEscapes.Replace(n.Message), Wrap: true})
	}
	facts := []cardFact{
		{Title: "Event", Value: string(n.Type)},
		{Title: "Workflow", Value: n.WorkflowName},
	}
	if hasInstance {
		facts = append(facts, cardFact{Title: "Instance", Value: n.InstanceID.String()})
	}
	facts = append(facts, cardFact{Title: "Time", Value: n.CreatedAt.Format(time.RFC3339)})

	card := adaptiveCard{
		Schema:  "http://adaptivecards.io/schemas/adaptive-card.json",
		Type:    "AdaptiveCard",
		Version: "1.4",
		Body:    append(body, cardElement{Type: "FactSet", Facts: facts}),
	}

	if hasInstance && baseURL != "" {
		card.Actions = []cardAction{{
			Type:  "Action.OpenUrl",
			Title: "Open in Arbitron",
			URL:   baseURL + "/instances/" + n.InstanceID.String(),
		}}
	}

	msg := teamsMessage{
		Type: "message",
		Attachments: []teamsAttachment{{
			ContentType: "application/vnd.microsoft.card.adaptive",
			Content:     card,
		}},
	}

	return json.Marshal(msg)
}
