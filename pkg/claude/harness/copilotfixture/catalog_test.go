package copilotfixture_test

import (
	"os"
	"slices"
	"testing"

	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/harness/copilotfixture"
)

// TestCopilotEffortCatalogMatchesPinnedHelpFixture keeps the production
// catalog tied to the sanitized evidence. The fixture smoke test below then
// compares that evidence with a live 1.0.77 binary when the optional CLI job
// is enabled.
func TestCopilotEffortCatalogMatchesPinnedHelpFixture(t *testing.T) {
	help, err := os.ReadFile(copilotfixture.PinnedEffortHelpFixture)
	if err != nil {
		t.Fatal(err)
	}
	advertised, err := copilotfixture.EffortLevelsFromHelp(help)
	if err != nil {
		t.Fatal(err)
	}
	h := harness.MustGet(harness.CopilotName)
	if got := h.Models.EffortLevels(); !slices.Equal(got, advertised) {
		t.Fatalf("Copilot EffortLevels() = %v, want pinned help choices %v", got, advertised)
	}
}

// TestCopilotModelCatalogMatchesPinnedHelpFixture keeps the production model
// suggestions tied to the sanitized evidence. `auto` is tclaude's stable
// convenience choice and therefore intentionally precedes the concrete ids
// documented by Copilot. Models prepared ahead of release may lead their vendor's released
// choices before the pinned CLI fixture advertises them; name those exceptions
// explicitly so the rest of the catalog remains exact.
func TestCopilotModelCatalogMatchesPinnedHelpFixture(t *testing.T) {
	help, err := os.ReadFile(copilotfixture.PinnedModelHelpFixture)
	if err != nil {
		t.Fatal(err)
	}
	advertised, err := copilotfixture.ModelsFromHelp(help)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"auto"}, advertised...)
	gptStart := slices.Index(want, "gpt-5.6-sol")
	if gptStart < 0 {
		t.Fatal("pinned Copilot model fixture is missing the first released GPT suggestion")
	}
	want = slices.Insert(want, gptStart, "gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-terra", "gpt-6-luna")
	fableStart := slices.Index(want, "claude-fable-5")
	if fableStart < 0 {
		t.Fatal("pinned Copilot model fixture is missing the newest released Fable suggestion")
	}
	want = slices.Insert(want, fableStart, "claude-fable-5.2")
	opusStart := slices.Index(want, "claude-opus-5")
	if opusStart < 0 {
		t.Fatal("pinned Copilot model fixture is missing the newest released Opus suggestion")
	}
	want = slices.Insert(want, opusStart, "claude-opus-5.6", "claude-opus-5.5")
	sonnetStart := slices.Index(want, "claude-sonnet-5")
	if sonnetStart < 0 {
		t.Fatal("pinned Copilot model fixture is missing the newest released Sonnet suggestion")
	}
	want = slices.Insert(want, sonnetStart, "claude-sonnet-5.6", "claude-sonnet-5.5")
	haikuStart := slices.Index(want, "claude-haiku-4.5")
	if haikuStart < 0 {
		t.Fatal("pinned Copilot model fixture is missing the released Haiku suggestion")
	}
	want = slices.Insert(want, haikuStart, "claude-haiku-5.5")
	h := harness.MustGet(harness.CopilotName)
	got := h.Models.Models()
	if !slices.Equal(got, want) {
		t.Fatalf("Copilot Models() = %v, want pinned help choices plus models prepared ahead of release %v", got, want)
	}
}
