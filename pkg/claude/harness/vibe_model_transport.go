package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Vibe's filtered-network model route, read from its source at
// VibePinnedVersion.
//
// Vibe sends a model's traffic to the `api_base` of the provider that the model
// names. Settings decide both, lowest first: Vibe's own (one Mistral model at
// api.mistral.ai, and a llama.cpp on this machine), config.d/*.toml in name
// order, config.toml, a trusted project's .vibe/config.toml (the nearest one
// upwards from the launch directory), VIBE_*
// variables and last an organization's settings. A provider replaces the lower
// one of its name; a model's fields are laid over the lower ones of its alias.
//
// tclaude follows the user's files and refuses a project file or a variable
// that would move the route. It doesn't read an organization's settings: a
// route they move is denied at the wall, never let through. Nor does it know
// Mistral's catalog, whose models all are the Mistral provider's.
//
// A browser sign-in refreshes its token at auth.mistral.ai, so that host is
// needed then. Connectors, telemetry, update checks, web tools and MCP servers
// have destinations of their own; Vibe runs without them.

const (
	vibeMistralProvider = "mistral"
	vibeMistralAPIBase  = "https://api.mistral.ai/v1"
	vibeMistralIssuer   = "https://auth.mistral.ai"
)

// vibeRouteVariables are the settings that decide the route. Vibe reads each
// from VIBE_<NAME>, in any case, and parts of it from VIBE_<NAME>__<FIELD>.
var vibeRouteVariables = []string{"VIBE_ACTIVE_MODEL", "VIBE_ALLOWED_MODELS", "VIBE_ENABLE_BUILTIN_MODELS", "VIBE_MODELS", "VIBE_PROVIDERS"}

type vibeProviderRoute struct {
	Name    string `toml:"name"`
	APIBase string `toml:"api_base"`
}

type vibeRouteSettings struct {
	// ActiveModel is nil when absent: an empty one clears a lower file's.
	ActiveModel     *string             `toml:"active_model"`
	AllowedModels   []string            `toml:"allowed_models"`
	BuiltinModels   *bool               `toml:"enable_builtin_models"`
	Providers       []vibeProviderRoute `toml:"providers"`
	CompactionModel any                 `toml:"compaction_model"`
	// Models is a list, or a table by alias.
	Models any `toml:"models"`
}

type vibeModelRoute struct{ name, provider string }

// layModels lays the file's models over those of the lower files, by alias. A
// model without an alias goes by its name.
func (s vibeRouteSettings) layModels(over map[string]vibeModelRoute) {
	add := func(alias string, model any) {
		fields, _ := model.(map[string]any)
		text := func(key string) string { value, _ := fields[key].(string); return value }
		if own := text("alias"); own != "" {
			alias = own
		} else if alias == "" {
			alias = text("name")
		}
		if alias == "" {
			return
		}
		merged := over[alias]
		if name := text("name"); name != "" {
			merged.name = name
		}
		if provider := text("provider"); provider != "" {
			merged.provider = provider
		}
		over[alias] = merged
	}
	switch models := s.Models.(type) {
	case []any:
		for _, model := range models {
			add("", model)
		}
	case map[string]any:
		for alias, model := range models {
			add(alias, model)
		}
	}
}

// VibeLaunchModelRoute resolves the provider a Vibe launch talks to, its
// endpoint, and the other addresses its sign-in needs. model is the launch's
// model alias, for a resumed session the saved one; with none, active_model
// decides. environment is the launch's; cwd its directory.
func VibeLaunchModelRoute(environment map[string]string, model, cwd string) (ResolvedModelTransport, error) {
	none := ResolvedModelTransport{}
	home := vibeHomeFrom(func(name string) string { return environment[name] })
	if home == "" {
		return none, errors.New("cannot resolve Vibe's home directory (VIBE_HOME)")
	}
	if name := vibeRouteVariable(environment); name != "" {
		return none, fmt.Errorf("%s moves Vibe's model route; set it in Vibe's config.toml instead, or use network open", name)
	}
	dotEnv := filepath.Join(home, ".env")
	variables, err := readGeminiDotEnv(dotEnv)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return none, fmt.Errorf("read %s: %w", dotEnv, err)
	}
	name := vibeRouteVariable(variables)
	for _, proxy := range ModelTransportProxyEnvVars() {
		if name == "" && variables[proxy] != "" {
			name = proxy
		}
	}
	if name != "" {
		return none, fmt.Errorf("%s sets %s, which moves Vibe's model route; remove it, or use network open", dotEnv, name)
	}

	files, err := filepath.Glob(filepath.Join(home, "config.d", "*.toml"))
	if err != nil {
		return none, err
	}
	files = slices.DeleteFunc(files, func(path string) bool { return strings.HasPrefix(filepath.Base(path), ".") })
	slices.Sort(files)
	active, builtin := "", true
	var allowed []string
	providers := map[string]string{vibeMistralProvider: vibeMistralAPIBase, "llamacpp": "http://127.0.0.1:8080/v1"}
	models := map[string]vibeModelRoute{vibeDefaultModel.Alias: {name: vibeDefaultModel.Alias, provider: vibeMistralProvider}}
	for _, path := range append(files, filepath.Join(home, "config.toml")) {
		settings, err := readVibeRouteSettings(path, true)
		if err != nil {
			return none, err
		}
		if settings.ActiveModel != nil {
			active = *settings.ActiveModel
		}
		if settings.BuiltinModels != nil {
			builtin = *settings.BuiltinModels
		}
		if settings.AllowedModels != nil {
			allowed = settings.AllowedModels
		}
		for _, provider := range settings.Providers {
			providers[provider.Name] = provider.APIBase
		}
		settings.layModels(models)
	}
	if project := vibeProjectConfig(home, cwd); project != "" {
		settings, err := readVibeRouteSettings(project, false)
		if err != nil {
			return none, err
		}
		if settings.Providers != nil || settings.Models != nil || settings.AllowedModels != nil ||
			(model == "" && (settings.BuiltinModels != nil || settings.ActiveModel != nil && *settings.ActiveModel != active)) {
			return none, fmt.Errorf("%s changes the models or providers, so the model route is ambiguous; "+
				"set them in Vibe's own config.toml, or use network open", project)
		}
	}

	if model = strings.TrimSpace(model); model == "" {
		model = active
	}
	if model == "" {
		if !builtin {
			return none, errors.New("vibe's built-in model is turned off and no model is chosen, so Vibe picks one itself; " +
				"choose a model for the launch or set active_model, or use network open")
		}
		model = vibeDefaultModel.Alias
	}
	chosen, ok := models[model]
	if !ok {
		chosen = vibeModelRoute{name: model}
	}
	if chosen.provider == "" {
		chosen.provider = vibeMistralProvider
	}
	provider := chosen.provider
	// The list holds names, not aliases. Vibe falls back to another model when
	// it leaves this one out; patterns are not followed.
	if len(allowed) > 0 && !slices.Contains(allowed, chosen.name) {
		return none, fmt.Errorf("vibe's allowed_models doesn't name %q, so Vibe may pick another model; "+
			"add it there, or use network open", chosen.name)
	}
	endpoint := strings.TrimSpace(providers[provider])
	if endpoint == "" {
		return none, fmt.Errorf("vibe's settings give model %q the provider %q, which has no api_base", model, provider)
	}
	route := ResolvedModelTransport{Model: model, Provider: provider, BaseURL: endpoint, ProviderResolved: true}
	if provider == vibeMistralProvider && vibeSignedInByBrowser(home) {
		route.AuxiliaryBaseURLs = []string{vibeMistralIssuer}
	}
	return route, nil
}

// vibeProjectConfig is the project settings file Vibe finds: the first one from
// the launch directory upwards, up to the folder that holds Vibe's home. Vibe
// reads it if its .vibe folder is trusted, which isn't asked here.
func vibeProjectConfig(home, cwd string) string {
	stop := filepath.Dir(vibeRealPath(home))
	for dir := vibeRealPath(cwd); filepath.IsAbs(dir) && dir != stop; dir = filepath.Dir(dir) {
		path := filepath.Join(dir, ".vibe", "config.toml")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return ""
}

func vibeRealPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// vibeRouteVariable is the first set variable that moves the route.
func vibeRouteVariable(variables map[string]string) string {
	found := ""
	for name, value := range variables {
		setting, _, _ := strings.Cut(strings.ToUpper(name), "__")
		if strings.TrimSpace(value) != "" && slices.Contains(vibeRouteVariables, setting) && (found == "" || name < found) {
			found = name
		}
	}
	return found
}

// readVibeRouteSettings reads what the route depends on. A missing file is no
// settings; one that cannot be read is an error, never a guess. follow is for the
// user's own files, which may be links into a dotfiles folder.
func readVibeRouteSettings(path string, follow bool) (vibeRouteSettings, error) {
	var settings vibeRouteSettings
	raw, err := readRegularFile(path, follow, vibeListingLimit)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err == nil {
		err = toml.Unmarshal(raw, &settings)
	}
	if err != nil {
		return settings, fmt.Errorf("read Vibe's settings %s: %w", path, err)
	}
	return settings, nil
}

// vibeSignedInByBrowser is whether Vibe's last sign-in was in the browser
// rather than with an API key.
func vibeSignedInByBrowser(home string) bool {
	raw, err := readRegularFile(filepath.Join(home, "auth_mechanism.json"), false, vibeListingLimit)
	if err != nil {
		return false
	}
	var record struct {
		Mechanism string `json:"mechanism"`
	}
	return json.Unmarshal(raw, &record) == nil && record.Mechanism == "oidc"
}

// vibeModelTransport is Vibe's ModelTransportResolver.
type vibeModelTransport struct{}

func (vibeModelTransport) ResolveModelTransport(resolved ResolvedModelTransport) (ModelTransportRequirement, error) {
	if !resolved.ProviderResolved || strings.TrimSpace(resolved.BaseURL) == "" {
		return ModelTransportRequirement{}, errors.New("vibe's model provider was not resolved")
	}
	requirement, err := customModelTransportRequirement(resolved.BaseURL,
		fmt.Sprintf("Vibe's settings for provider %q", resolved.Provider))
	if err != nil {
		return ModelTransportRequirement{}, err
	}
	return withAuxiliaryModelTransport(requirement, resolved.AuxiliaryBaseURLs)
}

// VibeSessionModel is the model alias a resumed session continues with, "" when
// it cannot be told: Vibe takes no --model on a resume.
func VibeSessionModel(sessionID string) string {
	home := vibeHome()
	if home == "" || !vibeSessionIDRe.MatchString(sessionID) {
		return ""
	}
	raw, err := readRegularFile(filepath.Join(home, "logs", "session", "unified", sessionID, "listing-summary.json"), false, vibeListingLimit)
	if err != nil {
		return ""
	}
	var summary struct {
		Entry struct {
			Metadata struct {
				Model string `json:"active_model"`
			} `json:"metadata"`
		} `json:"entry"`
	}
	if json.Unmarshal(raw, &summary) != nil {
		return ""
	}
	return summary.Entry.Metadata.Model
}
