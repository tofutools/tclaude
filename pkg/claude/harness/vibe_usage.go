package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

// vibeListingLimit bounds a session's listing-summary.json, about 1 KB.
const vibeListingLimit = 1 << 20

// VibeUsage is what a Vibe session's main agent has used so far. Vibe keeps a
// running total over every resume in listing-summary.json and saves it right
// after each turn, so a hook of the turn itself still sees the total before
// it. Subagents are not in it: Vibe keeps theirs in sessions of their own and
// deletes those when they close.
type VibeUsage struct {
	InputTokens  int64 // cached tokens included
	OutputTokens int64
	CachedTokens int64
	// CostUSD is Vibe's own estimate, as its /stats: all tokens at the price
	// its settings name for the session's present model. Zero without a price.
	CostUSD float64
}

// vibePrices are the prices of a model per million tokens, as in Vibe's
// config.toml.
type vibePrices struct {
	Alias  string   `toml:"alias"`
	Name   string   `toml:"name"`
	Input  float64  `toml:"input_price"`
	Output float64  `toml:"output_price"`
	Cached *float64 `toml:"cached_input_price"`
}

// vibeDefaultModel is Vibe's one built-in model (core/config/vibe_schema.py at
// VibePinnedVersion).
var vibeDefaultModel = vibePrices{Alias: "mistral-large-4-0", Input: 0.7, Output: 2.1, Cached: new(0.07)}

// ReadVibeUsage reads a session's total. It is zero until the first turn with
// a token count is saved, and for a provider that reports none.
func ReadVibeUsage(sessionID string) (VibeUsage, error) {
	if !vibeSessionIDRe.MatchString(sessionID) {
		return VibeUsage{}, fmt.Errorf("invalid Vibe session id %q", sessionID)
	}
	home := vibeHome()
	if home == "" {
		return VibeUsage{}, errors.New("cannot resolve VIBE_HOME")
	}
	raw, err := readRegularFile(filepath.Join(home, "logs", "session", "unified", sessionID, "listing-summary.json"), false, vibeListingLimit)
	if errors.Is(err, os.ErrNotExist) {
		return VibeUsage{}, nil
	}
	if err != nil {
		return VibeUsage{}, err
	}
	var summary struct {
		Entry struct {
			SessionID string `json:"session_id"`
			Session   struct {
				Usage struct {
					Input  int64 `json:"inputTokens"`
					Output int64 `json:"outputTokens"`
					Cached int64 `json:"cachedInputTokens"`
				} `json:"tokenUsage"`
			} `json:"session"`
			Metadata struct {
				Model string `json:"active_model"`
			} `json:"metadata"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		return VibeUsage{}, fmt.Errorf("vibe session %s: listing summary: %w", sessionID, err)
	}
	if summary.Entry.SessionID != sessionID {
		return VibeUsage{}, fmt.Errorf("vibe session %s: the listing summary is another session's", sessionID)
	}
	stored := summary.Entry.Session.Usage
	usage := VibeUsage{InputTokens: max(stored.Input, 0), OutputTokens: max(stored.Output, 0)}
	// Providers need not keep the cached count within the input.
	usage.CachedTokens = min(max(stored.Cached, 0), usage.InputTokens)
	if usage.InputTokens+usage.OutputTokens > 0 {
		price := vibeModelPrices(home, summary.Entry.Metadata.Model)
		cached := price.Input
		if price.Cached != nil {
			cached = *price.Cached
		}
		usage.CostUSD = (float64(usage.InputTokens-usage.CachedTokens)*price.Input +
			float64(usage.CachedTokens)*cached + float64(usage.OutputTokens)*price.Output) / 1e6
	}
	return usage, nil
}

// vibeModelPrices finds the model with the alias in Vibe's settings, then
// among its built-in ones. Settings it cannot read give no price.
func vibeModelPrices(home, alias string) vibePrices {
	var settings struct {
		Models []vibePrices `toml:"models"`
	}
	raw, err := readRegularFile(filepath.Join(home, "config.toml"), false, vibeListingLimit)
	if err == nil {
		err = toml.Unmarshal(raw, &settings)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return vibePrices{}
	}
	for _, model := range settings.Models {
		// A model without an alias goes by its name.
		if model.Alias == alias || model.Alias == "" && model.Name == alias {
			return model
		}
	}
	if alias == vibeDefaultModel.Alias {
		return vibeDefaultModel
	}
	return vibePrices{}
}
