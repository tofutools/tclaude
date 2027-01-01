package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const PiGatewayProvider = "tclaude-gateway"

var piGatewayID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// ValidatePiGateway rejects pi's fuzzy selectors, provider prefixes and
// thinking suffixes. The bridge offers exactly one Responses model.
func ValidatePiGateway(model, effort string, args []string) error {
	if !piGatewayID.MatchString(model) || strings.EqualFold(model, "auto") {
		return fmt.Errorf("pi model gateway requires an explicit model ID without a provider prefix or thinking suffix")
	}
	if effort != "" && effort != "off" {
		return fmt.Errorf("pi model gateway does not support reasoning effort, omit --effort or use off")
	}
	if len(args) != 0 {
		return fmt.Errorf("pi model gateway does not accept pass-through arguments")
	}
	return nil
}

// PreparePiGateway runs inside the final launch environment. A saved auth.json
// wins over models.json in pi, so never overwrite or merge the personal home.
// Keep the original session location for ordinary history and exact resume.
func PreparePiGateway(base, model, bearer string) (env []string, cleanup func(), err error) {
	if err := ValidatePiGateway(model, "", nil); err != nil {
		return nil, nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	sessions, err := piNewSessionDir(nil, cwd)
	if err != nil {
		return nil, nil, err
	}
	// Keep project trust decisions, including an explicit refusal. No auth,
	// extensions, provider definitions or personal settings are imported.
	prior, err := piAgentDir(nil)
	if err != nil {
		return nil, nil, err
	}
	trust, err := os.ReadFile(filepath.Join(prior, piTrustFileName))
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	if err == nil {
		var entries map[string]*bool
		if json.Unmarshal(trust, &entries) != nil || entries == nil {
			return nil, nil, fmt.Errorf("invalid pi trust store")
		}
		trust = marshalPiTrust(entries)
	}
	dir, err := os.MkdirTemp("", "tclaude-pi-gateway-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	if len(trust) > 0 {
		if err := os.WriteFile(filepath.Join(dir, piTrustFileName), trust, 0600); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	// Reference the per-launch token by environment name. Never put it in
	// argv, the settings file or a persisted history record.
	raw, err := json.Marshal(map[string]any{"providers": map[string]any{PiGatewayProvider: map[string]any{
		"api": "openai-responses", "baseUrl": base, "apiKey": "$TCLAUDE_MODEL_PROXY_TOKEN",
		"models": []map[string]any{{"id": model, "name": model, "input": []string{"text"}, "reasoning": false, "contextWindow": 64000, "compat": map[string]bool{"supportsMaxOutputTokens": false}}},
	}}})
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "models.json"), raw, 0600)
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return []string{PiAgentDirEnvVar + "=" + dir, PiSessionDirEnvVar + "=" + sessions, "PI_OFFLINE=1", "TCLAUDE_MODEL_PROXY_TOKEN=" + bearer}, cleanup, nil
}
