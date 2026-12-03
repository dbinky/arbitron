---
slice: SMOKE-family-display
title: A model family has a display name
root_test: domain/modelidentity:TestFamilyDisplayName_Root
entry_point: modelidentity.ClassifyFamily
scope_paths: [domain/modelidentity/, docs/slices/SMOKE-family-display.md]
produces: [DisplayName]
consumes: [modelidentity.ClassifyFamily, modelidentity.Family, modelidentity.FamilyUnresolved]
depends_on: []
---

# SMOKE-family-display

ARB-slice smoke test on a scratch branch; never merged.

A `modelidentity.Family` gets a display name for people to read: `Family.DisplayName()` returns `Anthropic` for `anthropic`, `OpenAI` for `openai`, `DeepSeek` for `deepseek`, `Zhipu AI` for `zhipuai`, `Moonshot AI` for `moonshotai`, and `Unresolved` for `FamilyUnresolved`. Any other family returns its own string unchanged.

## Task 1: DisplayName for each known family

- [ ] Add a table test `TestFamily_DisplayName` in `domain/modelidentity/family_test.go` covering every family named above, `FamilyUnresolved`, and one unknown family (returned unchanged); see it fail to compile.
- [ ] Add `func (f Family) DisplayName() string` in `domain/modelidentity/family.go` and make the test pass.
- [ ] Run `go test ./domain/modelidentity/` and `gofmt -l domain/modelidentity`.

## Task 2: Through ClassifyFamily

- [ ] Add the root test `domain/modelidentity:TestFamilyDisplayName_Root` in `domain/modelidentity/family_test.go`: for `ClassifyFamily("openai", "gpt-6.1-sol")`, `ClassifyFamily("anthropic", "claude-opus-5-5")` and an unknown id, assert the classified family's `DisplayName()` is `OpenAI`, `Anthropic` and `Unresolved`.
- [ ] Run `go test ./domain/modelidentity/` and `gofmt -l domain/modelidentity`.
