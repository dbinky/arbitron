package main

import (
	"bytes"
	"encoding/json"
	"os"

	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
)

// Check exact committed definition bytes against the independent fixture
// document. Only a newly issued identity, revision and save timestamp come
// from the persisted producer; content and presentation provenance stay exact.
func parityDefinitionProblems(path string, expected workflow.Workflow, got *workflow.Workflow) []string {
	if got == nil || got.ID == uuid.Nil || got.Presentation == nil {
		return []string{"definition lacks a persisted identity/presentation"}
	}
	revision, err := uuid.Parse(got.Presentation.Revision)
	if err != nil || revision.Version() != 7 {
		return []string{"definition lacks a server-issued save revision"}
	}
	if got.Presentation.SavedAt.IsZero() || expected.Presentation == nil {
		return []string{"definition lacks an expected save contract/timestamp"}
	}
	if expected.ID == uuid.Nil {
		expected.ID = got.ID
	}
	presentation := *expected.Presentation
	presentation.Revision = got.Presentation.Revision
	presentation.SavedAt = got.Presentation.SavedAt
	expected.Presentation = &presentation
	want, err := json.MarshalIndent(&expected, "", "  ")
	if err != nil {
		return []string{err.Error()}
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		return []string{err.Error()}
	}
	if !bytes.Equal(actual, append(want, '\n')) {
		return []string{"committed definition bytes differ from the source-authored fixture"}
	}
	return nil
}
