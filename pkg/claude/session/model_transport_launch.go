package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// ModelTransportLaunchContext contains only inputs that the executing harness
// will actually consume. A resolver may mint ProviderResolved only from this
// boundary; editor predictions and model names alone are not provider proof.
type ModelTransportLaunchContext struct {
	ModelProxy  string
	Model       string
	Cwd         string
	Environment []sandboxpolicy.EnvironmentEntry
	ExtraArgs   []string
	// PermissionProfile is the Codex permission profile the launch will pass as
	// `-p <name>`. tclaude sets this itself for a managed profile, so it is not
	// covered by the ExtraArgs gate; the profile layers
	// $CODEX_HOME/<name>.config.toml above the base user config and can carry
	// provider routing, so the effective-config probe has to select it too or
	// it reads a different config than the launch gets.
	PermissionProfile string
}

// ResolveTclaudeLayerModelTransport resolves the concrete provider endpoint for
// one tclaude-layer launch. It deliberately refuses provider-changing inputs it
// cannot reproduce exactly instead of guessing the harness default.
func ResolveTclaudeLayerModelTransport(
	h *harness.Harness,
	context ModelTransportLaunchContext,
) (harness.ResolvedModelTransport, error) {
	if h == nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(
			nil, "cannot resolve provider configuration without a harness")
	}
	// Command-input harnesses (such as the shell pseudo-harness) have no
	// hosted model endpoint to resolve. Their authored network rules are the
	// complete policy, enforced by the packet gateway; requiring a provider
	// transport here would reject otherwise valid shell commands.
	if h.UsesCommandInput() {
		return harness.ResolvedModelTransport{}, nil
	}
	// With no selected OpenCode model there is no provider route for tclaude to
	// inspect, including no claim that an inherited proxy is part of model
	// transport. The authored network rules are the complete policy in this
	// user-managed mode, so enter it before the generic provider-proxy gate.
	if (h.Name == harness.OpenCodeName || h.Name == harness.OpenCode2Name) && strings.TrimSpace(context.Model) == "" {
		return harness.ResolvedModelTransport{}, nil
	}
	if h.Name == harness.PiName && context.ModelProxy != "" && context.ModelProxy != "off" {
		if err := harness.ValidatePiGateway(context.Model, "", context.ExtraArgs); err != nil {
			return harness.ResolvedModelTransport{}, err
		}
		return harness.ResolvedModelTransport{Model: context.Model, Provider: harness.PiGatewayProvider, ProviderResolved: true, SessionGateway: true}, nil
	}
	if h.Name == harness.VibeName && context.ModelProxy != "" && context.ModelProxy != "off" {
		if len(context.ExtraArgs) != 0 {
			return harness.ResolvedModelTransport{}, errors.New("vibe model gateway does not accept pass-through arguments")
		}
		return harness.ResolvedModelTransport{Model: context.Model, Provider: harness.VibeGatewayProvider, ProviderResolved: true, SessionGateway: true}, nil
	}
	if h.Name == harness.CopilotName && context.ModelProxy != "" && context.ModelProxy != "off" {
		if strings.TrimSpace(context.Model) == "" || context.Model == "auto" {
			return harness.ResolvedModelTransport{}, fmt.Errorf("copilot model gateway requires an explicit model; automatic GitHub model selection is unavailable offline")
		}
		return harness.ResolvedModelTransport{Model: context.Model, Provider: "tclaude_gateway", ProviderResolved: true, SessionGateway: true}, nil
	}
	if h.Name == harness.CodexName && context.ModelProxy != "" && context.ModelProxy != "off" {
		if flag, ok := providerChangingArg(context.ExtraArgs, map[string]bool{"-c": true, "--config": true, "-p": true, "--profile": true, "--oss": false, "--local-provider": true, "--remote": false}); ok {
			return harness.ResolvedModelTransport{}, fmt.Errorf("model gateway cannot combine with Codex provider override %s", flag)
		}
		env := launchModelEnvironment(context.Environment)
		entries := []sandboxpolicy.EnvironmentEntry{}
		for name, value := range env {
			if !modelProxyCompetingEnvironment(name) {
				entries = append(entries, sandboxpolicy.EnvironmentEntry{Name: name, Value: value})
			}
		}
		const provider = "tclaude_gateway_preflight"
		const base = "http://127.0.0.1:1/model/v1"
		effective, err := codexEffectiveConfigReader(context.Cwd, entries, context.PermissionProfile, harness.CodexModelProxyOverrides(provider, base)...)
		if err != nil {
			return harness.ResolvedModelTransport{}, err
		}
		if err := verifyCodexModelProxyProvider(effective, provider, base); err != nil {
			return harness.ResolvedModelTransport{}, err
		}
		return harness.ResolvedModelTransport{Model: context.Model, Provider: provider, ProviderResolved: true, SessionGateway: true}, nil
	}
	environment := launchModelEnvironment(context.Environment)
	// OpenCode has no effective-config API from which tclaude can reliably
	// resolve every provider route. Treat an uninspectable route as unknown,
	// not as authority to refuse the launch: the authored network policy remains
	// the packet-enforced boundary and will allow or block the actual request.
	if h.Name == harness.OpenCodeName {
		resolved, err := resolveOpenCodeModelTransport(h, context, environment)
		if err != nil {
			return harness.ResolvedModelTransport{
				Model: context.Model, UnresolvedReason: err.Error(),
			}, nil
		}
		return resolved, nil
	}
	if variable := modelTransportProxyVariable(environment); variable != "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("model transport proxy variable %s puts the real destination behind a proxy this seam does not resolve, so the authored list cannot be checked against it; remove the proxy variable or use network open",
				variable))
	}
	switch h.Name {
	case harness.DefaultName:
		return resolveClaudeModelTransport(h, context, environment)
	case harness.CodexName:
		return resolveCodexModelTransport(h, context, environment)
	case harness.CopilotName:
		return resolveCopilotModelTransport(h, context, environment)
	case harness.GeminiName:
		authType, err := harness.ResolveGeminiLaunchAuthType(
			func(name string) string { return strings.TrimSpace(environment[name]) }, context.Cwd)
		if err != nil {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h, err.Error())
		}
		// The provider is the auth type: it, not the model, selects Gemini's
		// endpoint (gemini_model_transport.go).
		return harness.ResolvedModelTransport{
			Model:            context.Model,
			Provider:         authType,
			ProviderResolved: true,
		}, nil
	case harness.PiName:
		// The model's provider selects pi's endpoint; models.json may move it
		// (pi_model_transport.go).
		provider, baseURL, err := harness.PiLaunchModelRoute(
			func(name string) string { return strings.TrimSpace(environment[name]) },
			context.Model, context.Cwd)
		if err != nil {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h, err.Error())
		}
		return harness.ResolvedModelTransport{
			Model:            context.Model,
			Provider:         provider,
			BaseURL:          baseURL,
			ProviderResolved: true,
		}, nil
	case harness.VibeName:
		// Vibe's settings name the provider and its endpoint
		// (vibe_model_transport.go).
		resolved, err := harness.VibeLaunchModelRoute(environment, context.Model, context.Cwd)
		if err != nil {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h, err.Error())
		}
		return resolved, nil
	default:
		return harness.ResolvedModelTransport{
			Model: context.Model,
		}, nil
	}
}

// AnnotateDenyDrivenFilteredModelTransport explains why an otherwise-open
// profile is being held to the filtered gateway's model-transport contract.
// Under a default-allow baseline the deny rows are the only reason the launch
// entered the filtered path, so a refusal naming just the model transport reads
// as unrelated to anything the operator authored. Enforcing those denies means
// this launch cannot silently continue with them dropped, so the refusal has to
// name the deny rules, the reason, and both ways out.
func AnnotateDenyDrivenFilteredModelTransport(
	rules sandboxpolicy.NetworkRules,
	err error,
) error {
	if err == nil ||
		rules.Mode != sandboxpolicy.AccessModeOpen ||
		len(rules.Deny) == 0 {
		return err
	}
	message := fmt.Sprintf(
		"this profile's network is open apart from %d enforced deny rule(s), and enforcing a deny requires the packet-filtered gateway, whose model transport this launch does not satisfy: %s; remove the deny rules to launch with open network, or resolve the model transport named above",
		len(rules.Deny), err)
	// The stable capability kind is what the CLI and dashboard use to render
	// the specific remedy, so re-mint the typed error rather than wrapping it
	// in a plain one whose message the failure converter would discard.
	var capabilityErr *harness.SandboxCapabilityError
	if errors.As(err, &capabilityErr) {
		return &harness.SandboxCapabilityError{
			Harness: capabilityErr.Harness,
			Kind:    capabilityErr.Kind,
			Message: message,
		}
	}
	return errors.New(message)
}

const openCodeFilteredProviderNPM = "@ai-sdk/openai-compatible"

var openCodeManagedConfigPaths = func() []string {
	return []string{
		"/etc/opencode/opencode.json",
		"/etc/opencode/opencode.jsonc",
	}
}

type openCodeFilteredConfig struct {
	EnabledProviders []string                            `json:"enabled_providers"`
	Provider         map[string]openCodeFilteredProvider `json:"provider"`
}

type openCodeFilteredProvider struct {
	NPM       string                     `json:"npm"`
	Whitelist []string                   `json:"whitelist"`
	Models    map[string]json.RawMessage `json:"models"`
	Options   struct {
		BaseURL json.RawMessage `json:"baseURL"`
		APIKey  json.RawMessage `json:"apiKey"`
	} `json:"options"`
}

// resolveOpenCodeModelTransport inspects the pinned OpenCode loader's
// explicit-provider shape when the launch selects a model. A launch without a
// model leaves inference access entirely to the authored network rules; there
// is no provider choice for tclaude to resolve or validate in that case.
//
// This resolution is advisory preflight evidence, not the executing server's
// provider authority. The server retains OpenCode's required config and auth
// inputs; the packet filter governs whichever endpoint OpenCode actually uses.
func resolveOpenCodeModelTransport(
	h *harness.Harness,
	context ModelTransportLaunchContext,
	environment map[string]string,
) (harness.ResolvedModelTransport, error) {
	model := strings.TrimSpace(context.Model)
	provider, modelID, ok := strings.Cut(model, "/")
	if !ok || strings.TrimSpace(provider) == "" || strings.TrimSpace(modelID) == "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"OpenCode filtered networking with a selected model requires an explicit provider/model launch model and inline explicit-provider config so tclaude can check inference access; omit the launch model to manage inference access through the authored network rules, choose an inspectable provider/model, or use network open")
	}
	provider = strings.TrimSpace(provider)
	modelID = strings.TrimSpace(modelID)

	for _, path := range openCodeManagedConfigPaths() {
		if _, err := os.Stat(path); err == nil {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				fmt.Sprintf("OpenCode managed config %s loads after inline config and can change provider routing; remove the managed provider config or use network open", path))
		} else if !errors.Is(err, os.ErrNotExist) {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				fmt.Sprintf("cannot inspect OpenCode managed config %s: %v; fix its visibility or use network open", path, err))
		}
	}

	content := ""
	for _, entry := range context.Environment {
		if entry.Name == "OPENCODE_CONFIG_CONTENT" {
			content = entry.Value
		}
	}
	if strings.TrimSpace(content) == "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"OpenCode filtered networking supports explicit-provider configs only: set frozen profile environment OPENCODE_CONFIG_CONTENT with the launch provider/model and concrete options.baseURL, or use network open")
	}
	var config openCodeFilteredConfig
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"cannot inspect OPENCODE_CONFIG_CONTENT as the strict filtered-provider shape: "+err.Error()+"; fix the inline config or use network open")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"OPENCODE_CONFIG_CONTENT contains trailing data; fix the inline config or use network open")
	}
	if len(config.EnabledProviders) != 1 ||
		strings.TrimSpace(config.EnabledProviders[0]) != provider {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered config must set enabled_providers to exactly [%q] so the executing server cannot switch provider routes; fix OPENCODE_CONFIG_CONTENT or use network open", provider))
	}
	if len(config.Provider) != 1 {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"OpenCode filtered config must define exactly one explicit provider; fix OPENCODE_CONFIG_CONTENT or use network open")
	}
	configured, found := config.Provider[provider]
	if !found {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered config does not define launch provider %q; fix OPENCODE_CONFIG_CONTENT or use network open", provider))
	}
	if strings.TrimSpace(configured.NPM) != openCodeFilteredProviderNPM {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q must use the inspected %s adapter; other provider loaders remain opaque, so choose that adapter or use network open",
				provider, openCodeFilteredProviderNPM))
	}
	if len(configured.Whitelist) != 1 ||
		strings.TrimSpace(configured.Whitelist[0]) != modelID {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q must whitelist exactly launch model %q; fix OPENCODE_CONFIG_CONTENT or use network open",
				provider, modelID))
	}
	if len(configured.Models) != 1 {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q must define exactly one model; fix OPENCODE_CONFIG_CONTENT or use network open", provider))
	}
	if _, found := configured.Models[modelID]; !found {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q does not define launch model %q; fix OPENCODE_CONFIG_CONTENT or use network open",
				provider, modelID))
	}
	var selectedModel map[string]json.RawMessage
	if err := json.Unmarshal(configured.Models[modelID], &selectedModel); err != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q model %q is not inspectable JSON; fix OPENCODE_CONFIG_CONTENT or use network open",
				provider, modelID))
	}
	if _, found := selectedModel["provider"]; found {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q model %q may not override model.provider: it can replace the inspected adapter or endpoint; remove the override or use network open",
				provider, modelID))
	}
	var baseURL string
	if len(configured.Options.BaseURL) == 0 ||
		json.Unmarshal(configured.Options.BaseURL, &baseURL) != nil ||
		strings.TrimSpace(baseURL) == "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q requires a concrete string options.baseURL; fix OPENCODE_CONFIG_CONTENT or use network open", provider))
	}
	baseURL = strings.TrimSpace(baseURL)
	if strings.Contains(baseURL, "{env:") || strings.Contains(baseURL, "{file:") ||
		strings.Contains(baseURL, "${") {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("OpenCode filtered provider %q options.baseURL may not use environment, file, or runtime substitution; put the concrete endpoint inline or use network open", provider))
	}
	_ = environment // proxy inspection is shared above; content must be frozen.
	return harness.ResolvedModelTransport{
		Model:            context.Model,
		Provider:         provider,
		BaseURL:          baseURL,
		ProviderResolved: true,
	}, nil
}

// resolveCopilotModelTransport admits exactly one Copilot route: the default
// first-party GitHub Copilot service. It resolves no endpoint of its own —
// the destination set is the harness descriptor's, read from the pinned CLI's
// shipped runtime (see harness/copilot_model_transport.go) — so everything
// this function does is REFUSE the launches whose route it cannot vouch for.
//
// Two refusal sources, because Copilot has two ways to move its endpoint:
//
//   - The launch environment. COPILOT_API_URL, GH_HOST / COPILOT_GH_HOST and
//     the COPILOT_PROVIDER_* BYOK family each select a different service. Their
//     values are deliberately never inspected: following one would resolve a
//     user-controlled endpoint, which is exactly what BYOK is refused for.
//   - The settings file, whose `copilotUrl` key does the same thing from disk.
//     It is read from the SAME COPILOT_HOME the sandbox baseline and the
//     assert-off gate resolve, so all three agree on which file governs a
//     launch.
//
// Proxy variables are NOT inspected here. ResolveTclaudeLayerModelTransport
// already refuses a launch carrying an inherited proxy value before it reaches
// any harness resolver, and tclaude's own proxy-engine injection happens after
// that gate — so a managed launch is never refused for the proxy variables
// tclaude itself sets.
func resolveCopilotModelTransport(
	h *harness.Harness,
	context ModelTransportLaunchContext,
	environment map[string]string,
) (harness.ResolvedModelTransport, error) {
	for _, variable := range harness.CopilotRouteMovingEnvVars() {
		if strings.TrimSpace(environment[variable]) == "" {
			continue
		}
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("Copilot launch variable %s selects a model route other than the default "+
				"first-party GitHub Copilot service, and tclaude has no reviewed filtered-network "+
				"resolver for it; remove the variable to use the first-party route, or use network open",
				variable))
	}
	if variable, path, err := copilotSettingsRouteVariable(environment); err != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h, err.Error())
	} else if variable != "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("Copilot settings key %s in %s moves the model route away from the default "+
				"first-party GitHub Copilot service; remove it to use the first-party route, or use network open",
				variable, path))
	}
	return harness.ResolvedModelTransport{
		Model: context.Model,
		// The provider name is the harness's own: Copilot's first-party service
		// is not one of the model vendors behind it, and naming a vendor here
		// would suggest a route to that vendor's API that this launch never takes.
		Provider:         harness.CopilotName,
		ProviderResolved: true,
	}, nil
}

// copilotSettingsRouteVariable reports the settings key that moves Copilot's
// endpoint, or "" when the launch leaves the default route in place.
//
// It goes through the SHARED two-file reader rather than opening settings.json
// itself, and that is the whole point of the function now. An earlier version
// read settings.json alone, so a route key in the legacy config.json — which
// wins, because the CLI migrates it over settings.json at startup — was
// admitted as "default route".
//
// What that actually costs depends on the launch, and the honest version is
// narrower than "a bypass":
//
//   - A filtered launch that DOES run tclaude's managed proxy engine is not
//     exploitable through this: the launcher injects the proxy environment, and
//     environment precedence beats the on-disk `proxyUrl`, so the disk value
//     never takes effect.
//   - A filtered launch WITHOUT the managed proxy engine is the residual. There
//     the on-disk `proxyUrl` is live, and it can tunnel model traffic through
//     loopback or through any host the allow list already permits — inside the
//     wall, past the destination review the wall exists to enforce.
//
// Either way the pre-fix behavior was wrong in the direction that hides the
// problem: the launch was admitted and then merely broke against the wall,
// instead of being refused with a reason an operator can act on.
//
// The returned path is the file that actually set the key, so the remedy names
// the file an operator must edit rather than the one being overwritten.
func copilotSettingsRouteVariable(environment map[string]string) (variable, path string, err error) {
	home := strings.TrimSpace(environment["HOME"])
	getenv := func(name string) string { return strings.TrimSpace(environment[name]) }
	if home == "" && getenv(harness.CopilotHomeEnvVar) == "" {
		return "", "", fmt.Errorf(
			"cannot locate the Copilot home because HOME and %s are unset, so the launch "+
				"model route cannot be resolved; set %s or use network open",
			harness.CopilotHomeEnvVar, harness.CopilotHomeEnvVar)
	}
	// A launch whose HOME is unset but whose COPILOT_HOME is absolute is still
	// resolvable; the shared resolver needs a home only to build the default.
	if home == "" {
		home = filepath.Dir(getenv(harness.CopilotHomeEnvVar))
	}
	merged, mergedErr := harness.ResolveCopilotMergedSettings(getenv, home)
	if mergedErr != nil {
		return "", "", fmt.Errorf(
			"%v; fix the file or use network open", mergedErr)
	}
	variable, path = harness.CopilotRouteMovingSettingsKey(merged)
	return variable, path, nil
}

func resolveClaudeModelTransport(
	h *harness.Harness,
	context ModelTransportLaunchContext,
	environment map[string]string,
) (harness.ResolvedModelTransport, error) {
	if flag, ok := providerChangingArg(context.ExtraArgs, map[string]bool{
		"--settings":        true,
		"--setting-sources": true,
	}); ok {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("Claude pass-through argument %q can change provider routing; remove it or use network open", flag))
	}
	if source, variable, err := claudeSettingsProviderVariable(
		context.Cwd, environment); err != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"cannot inspect Claude provider settings: "+err.Error()+"; fix the settings file or use network open")
	} else if variable != "" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("Claude provider routing is mutable through %s (%s); remove that provider variable from settings, put a concrete endpoint in the launch environment, or use network open",
				source, variable))
	}

	for _, variable := range []string{
		"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST",
		"CLAUDE_CODE_USE_ANTHROPIC_AWS",
		"CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_FOUNDRY",
		"CLAUDE_CODE_USE_MANTLE",
		"CLAUDE_CODE_USE_VERTEX",
		"ANTHROPIC_BEDROCK_BASE_URL",
		"ANTHROPIC_BEDROCK_MANTLE_BASE_URL",
		"ANTHROPIC_FOUNDRY_BASE_URL",
		"ANTHROPIC_VERTEX_BASE_URL",
	} {
		if strings.TrimSpace(environment[variable]) != "" {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				fmt.Sprintf("Claude provider variable %s has no reviewed filtered-network endpoint resolver; choose the direct Anthropic provider with a concrete ANTHROPIC_BASE_URL, remove the variable, or use network open",
					variable))
		}
	}
	baseURL := strings.TrimSpace(environment["ANTHROPIC_BASE_URL"])
	return harness.ResolvedModelTransport{
		Model:            context.Model,
		Provider:         "anthropic",
		BaseURL:          baseURL,
		ProviderResolved: true,
		ClaudeLogin:      claudeLaunchLogin(baseURL, environment, claudeLaunchConfigDir(), runtime.GOOS),
	}, nil
}

// claudeLaunchLogin classifies what a first-party Claude Code launch signs in
// with, for the sign-in refresh warning (harness.ClaudeLoginRefreshNotice).
// configDir is the directory the launch's Claude Code reads its credentials
// from. Only whether the stored login has a refresh token is kept; the token
// itself is never returned, logged or stored.
// A launch through a moved ANTHROPIC_BASE_URL is a gateway, not a subscription
// route, and is not classified.
func claudeLaunchLogin(
	baseURL string,
	environment map[string]string,
	configDir, goos string,
) harness.ClaudeLogin {
	if baseURL != "" && !claudeFirstPartyBaseURL(baseURL) {
		return harness.ClaudeLoginNone
	}
	for _, variable := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
	} {
		if strings.TrimSpace(environment[variable]) != "" {
			return harness.ClaudeLoginNone
		}
	}
	login := harness.ClaudeLoginNone
	switch hasRefresh, found := claudeStoredSubscriptionLogin(configDir); {
	case hasRefresh:
		login = harness.ClaudeLoginSubscription
	case !found && goos == "darwin":
		// Claude Code keeps a macOS login in the keychain, which tclaude does
		// not read.
		login = harness.ClaudeLoginUnknown
	}
	if login != harness.ClaudeLoginNone &&
		strings.TrimSpace(environment[harness.ClaudeCustomOAuthURLEnvVar]) != "" {
		return harness.ClaudeLoginCustomOAuth
	}
	return login
}

func claudeFirstPartyBaseURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	port := parsed.Port()
	return parsed.Scheme == "https" && (port == "" || port == "443") &&
		strings.EqualFold(parsed.Hostname(), "api.anthropic.com")
}

// claudeLaunchConfigDir is the credentials directory of a tclaude Claude
// launch: every launch pins CLAUDE_CONFIG_DIR to the harness state root
// (ApplyClaudeConfigDirEnv), whatever the ambient value is.
func claudeLaunchConfigDir() string {
	dir, err := TclaudeLayerHarnessStateRoot(harness.DefaultName)
	if err != nil {
		return ""
	}
	return dir
}

// claudeStoredSubscriptionLogin reports whether the Claude Code credentials
// file in configDir holds a subscription login with a refresh token, and
// whether the file exists at all. An unreadable or malformed file counts as
// no login: the warning is advisory, and Claude Code itself would not use it.
func claudeStoredSubscriptionLogin(configDir string) (hasRefresh, found bool) {
	if configDir == "" {
		return false, false
	}
	data, err := os.ReadFile(filepath.Join(configDir, ".credentials.json"))
	if err != nil {
		return false, !errors.Is(err, os.ErrNotExist)
	}
	var credentials struct {
		ClaudeAIOAuth *struct {
			RefreshToken string `json:"refreshToken"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(data, &credentials) != nil || credentials.ClaudeAIOAuth == nil {
		return false, true
	}
	return strings.TrimSpace(credentials.ClaudeAIOAuth.RefreshToken) != "", true
}

var claudeProviderSettingVariables = map[string]struct{}{
	"ANTHROPIC_BASE_URL":                   {},
	"ANTHROPIC_BEDROCK_BASE_URL":           {},
	"ANTHROPIC_BEDROCK_MANTLE_BASE_URL":    {},
	"ANTHROPIC_FOUNDRY_BASE_URL":           {},
	"ANTHROPIC_VERTEX_BASE_URL":            {},
	"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST": {},
	"CLAUDE_CODE_USE_ANTHROPIC_AWS":        {},
	"CLAUDE_CODE_USE_BEDROCK":              {},
	"CLAUDE_CODE_USE_FOUNDRY":              {},
	"CLAUDE_CODE_USE_MANTLE":               {},
	"CLAUDE_CODE_USE_VERTEX":               {},
	"HTTPS_PROXY":                          {},
	"https_proxy":                          {},
	"HTTP_PROXY":                           {},
	"http_proxy":                           {},
	"ALL_PROXY":                            {},
	"all_proxy":                            {},
}

// claudeSettingsProviderVariable refuses provider routing in live-reloaded
// settings. Claude reapplies settings env values while a session is running;
// a one-time preflight therefore cannot truthfully freeze or follow them.
func claudeSettingsProviderVariable(
	cwd string,
	environment map[string]string,
) (source, variable string, err error) {
	for _, path := range claudeProviderSettingsPaths(cwd, environment) {
		data, readErr := os.ReadFile(path)
		if errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return "", "", fmt.Errorf("read %s: %w", path, readErr)
		}
		var settings struct {
			Environment map[string]json.RawMessage `json:"env"`
		}
		if jsonErr := json.Unmarshal(data, &settings); jsonErr != nil {
			return "", "", fmt.Errorf("parse %s", path)
		}
		for name, raw := range settings.Environment {
			if _, relevant := claudeProviderSettingVariables[name]; !relevant {
				continue
			}
			var value string
			if valueErr := json.Unmarshal(raw, &value); valueErr != nil {
				return "", "", fmt.Errorf("parse %s env.%s", path, name)
			}
			if strings.TrimSpace(value) != "" {
				return path, name, nil
			}
		}
	}
	return "", "", nil
}

func claudeProviderSettingsPaths(
	cwd string,
	environment map[string]string,
) []string {
	paths := claudeManagedProviderSettingsPaths()
	configDir := strings.TrimSpace(environment["CLAUDE_CONFIG_DIR"])
	if configDir == "" {
		if home := strings.TrimSpace(environment["HOME"]); home != "" {
			configDir = filepath.Join(home, ".claude")
		}
	}
	// Claude Code 2.1.220 caches its remotely delivered managed settings here
	// and merges them as a policy-tier source. A verified payload is exempt
	// from the env filter that strips provider routing from an unverified one,
	// so this file can carry ANTHROPIC_BASE_URL or a provider selector just as
	// managed-settings.json can. The live fetch still happens after this
	// preflight; inspecting the cache catches the consented, persisted case
	// rather than pretending the channel does not exist.
	// Both are appended rather than either/or: a stale or wrong
	// CLAUDE_CODE_REMOTE_SETTINGS_PATH export must not make the default cache
	// invisible. A path that does not exist is skipped during inspection, so
	// naming both costs nothing and cannot under-inspect.
	if remote := strings.TrimSpace(
		environment["CLAUDE_CODE_REMOTE_SETTINGS_PATH"]); remote != "" {
		paths = append(paths, remote)
	}
	if configDir != "" {
		paths = append(paths, filepath.Join(configDir, "remote-settings.json"))
	}
	if configDir != "" {
		paths = append(paths, filepath.Join(configDir, "settings.json"))
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	for _, dir := range ancestorDirsForModelTransport(cwd) {
		paths = append(paths,
			filepath.Join(dir, ".claude", "settings.local.json"),
			filepath.Join(dir, ".claude", "settings.json"))
	}
	return uniqueCleanPaths(paths)
}

func claudeManagedProviderSettingsPaths() []string {
	root := claudeManagedProviderSettingsRoot()
	paths := []string{filepath.Join(root, "managed-settings.json")}
	entries, err := os.ReadDir(filepath.Join(root, "managed-settings.d"))
	if err != nil {
		return paths
	}
	var dropIns []string
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") ||
			!strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		dropIns = append(dropIns,
			filepath.Join(root, "managed-settings.d", entry.Name()))
	}
	sort.Strings(dropIns)
	return append(paths, dropIns...)
}

var claudeManagedProviderSettingsRoot = func() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/ClaudeCode"
	}
	return "/etc/claude-code"
}

func resolveCodexModelTransport(
	h *harness.Harness,
	context ModelTransportLaunchContext,
	environment map[string]string,
) (harness.ResolvedModelTransport, error) {
	if flag, ok := providerChangingArg(context.ExtraArgs, map[string]bool{
		"-c":               true,
		"--config":         true,
		"-p":               true,
		"--profile":        true,
		"--oss":            false,
		"--local-provider": true,
		"--remote":         false,
	}); ok {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			fmt.Sprintf("Codex pass-through argument %q can change provider routing; remove it or use network open", flag))
	}
	configDir := strings.TrimSpace(environment["CODEX_HOME"])
	if configDir == "" {
		home := strings.TrimSpace(environment["HOME"])
		if home == "" {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				"cannot locate the Codex home because HOME and CODEX_HOME are unset; set CODEX_HOME or use network open")
		}
		configDir = filepath.Join(home, ".codex")
	}
	config, err := codexEffectiveConfigReader(
		context.Cwd, context.Environment, context.PermissionProfile)
	if err != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			err.Error()+"; fix the Codex installation or configuration, or use network open")
	}
	provider := config.ModelProvider
	if provider == "" {
		provider = "openai"
	}
	// A profile needs no separate gate here: `--profile` is refused above with
	// the other provider-changing pass-through arguments, and Codex 0.145.0's
	// own loader hard-errors on a legacy `profile` key, which surfaces as the
	// effective-config read failing rather than as a silent provider switch.

	authMode, authErr := codexFilteredAuthMode(configDir, config.AuthStore, environment)
	if authErr != nil {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			authErr.Error())
	}

	resolved := harness.ResolvedModelTransport{
		Model:            context.Model,
		Provider:         provider,
		Provenance:       codexRemoteProvenance(config.RemoteOrigins),
		ProviderResolved: true,
	}
	// ChatGPT sign-in substitutes chatgpt_base_url only for the built-in openai
	// provider. A custom provider keeps posting to its own base_url and merely
	// uses the ChatGPT token as its bearer, so the model endpoint is chosen by
	// the provider and only the refresh endpoint follows the credential.
	if provider == "openai" {
		if authMode == codexAuthChatGPT {
			baseURL := config.ChatGPTBaseURL
			if baseURL == "" {
				baseURL = codexDefaultChatGPTBaseURL
			}
			resolved.BaseURL = baseURL
		} else {
			resolved.BaseURL = config.OpenAIBaseURL
		}
	} else {
		configured, ok := config.ModelProviders[provider]
		if !ok || configured.BaseURL == "" {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				fmt.Sprintf("the effective Codex config selects provider %q with no concrete model_providers.%s.base_url; configure one or use network open",
					provider, provider))
		}
		resolved.BaseURL = configured.BaseURL
	}
	if authMode == codexAuthChatGPT {
		// The refresh endpoint is a compile-time constant in the harness
		// (codex-rs/login/src/auth/manager.rs REFRESH_TOKEN_URL), so no config
		// layer can move it and every ChatGPT-authenticated launch needs it,
		// whichever provider serves the model traffic.
		resolved.AuxiliaryBaseURLs = []string{codexChatGPTTokenRefreshURL}
	}
	if authMode == codexAuthNone && provider != "openai" {
		if configured, ok := config.ModelProviders[provider]; ok &&
			configured.RequiresOpenAIAuth {
			return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
				fmt.Sprintf("the effective Codex config selects provider %q, which requires OpenAI authentication, but no inspectable credential is present; sign in or use network open",
					provider))
		}
	}
	if authMode == codexAuthNone && provider == "openai" {
		return harness.ResolvedModelTransport{}, modelTransportLaunchError(h,
			"no Codex authentication is present, so the launch provider route cannot be resolved; sign in with an API key or ChatGPT, or use network open")
	}
	return resolved, nil
}

const (
	// codexDefaultChatGPTBaseURL matches the harness default applied when no
	// layer sets chatgpt_base_url (codex-rs/core/src/config/mod.rs).
	codexDefaultChatGPTBaseURL = "https://chatgpt.com/backend-api/"
	// codexChatGPTTokenRefreshURL is REFRESH_TOKEN_URL in
	// codex-rs/login/src/auth/manager.rs — a constant, not a config key.
	codexChatGPTTokenRefreshURL = "https://auth.openai.com/oauth/token"
)

type codexAuthMode int

const (
	codexAuthNone codexAuthMode = iota
	codexAuthAPIKey
	codexAuthChatGPT
)

// codexFilteredAuthMode reports which credential route the launch will take.
// The route decides the destination set — ChatGPT sign-in talks to
// chatgpt_base_url and the token-refresh endpoint, an API key talks to the
// model endpoint — so an uninspectable credential store is still refused: not
// because the credential is secret, but because the destination it selects is
// then unknown.
func codexFilteredAuthMode(
	configDir string,
	store string,
	environment map[string]string,
) (codexAuthMode, error) {
	if strings.TrimSpace(environment["CODEX_ACCESS_TOKEN"]) != "" {
		return codexAuthNone, codexFilteredAuthError(
			"CODEX_ACCESS_TOKEN supplies authentication from outside the inspected launch inputs")
	}
	switch normalized := strings.ToLower(strings.TrimSpace(store)); normalized {
	case "", "file":
	case "auto", "keyring", "ephemeral":
		return codexAuthNone, codexFilteredAuthError(fmt.Sprintf(
			"cli_auth_credentials_store=%q is not inspectable at the launch seam",
			normalized))
	default:
		return codexAuthNone, codexFilteredAuthError(fmt.Sprintf(
			"cli_auth_credentials_store=%q is unsupported", normalized))
	}

	path := filepath.Join(configDir, "auth.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return codexAuthNone, nil
	}
	if err != nil {
		return codexAuthNone, codexFilteredAuthError(fmt.Sprintf(
			"cannot inspect Codex authentication at %s: %v", path, err))
	}
	var auth struct {
		Mode         *string `json:"auth_mode"`
		OpenAIAPIKey *string `json:"OPENAI_API_KEY"`
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return codexAuthNone, codexFilteredAuthError(fmt.Sprintf(
			"cannot parse Codex authentication at %s", path))
	}
	mode := ""
	if auth.Mode != nil {
		mode = strings.TrimSpace(*auth.Mode)
	} else if auth.OpenAIAPIKey != nil {
		mode = "apikey"
	} else {
		mode = "chatgpt"
	}
	switch mode {
	case "apikey":
		if auth.OpenAIAPIKey == nil || strings.TrimSpace(*auth.OpenAIAPIKey) == "" {
			return codexAuthNone, codexFilteredAuthError(
				"persisted Codex API-key authentication is missing its key")
		}
		return codexAuthAPIKey, nil
	case "chatgpt":
		return codexAuthChatGPT, nil
	default:
		return codexAuthNone, codexFilteredAuthError(fmt.Sprintf(
			"persisted Codex auth mode %q selects an unknown model destination",
			mode))
	}
}

func codexFilteredAuthError(reason string) error {
	return fmt.Errorf(
		"%s, so filtered networking cannot tell which model destination this launch will use; sign in with a Codex API key or ChatGPT sign-in whose credentials are stored in the inspected auth file, or use network open",
		reason)
}

func launchModelEnvironment(
	overrides []sandboxpolicy.EnvironmentEntry,
) map[string]string {
	environment := make(map[string]string)
	for _, pair := range os.Environ() {
		name, value, ok := strings.Cut(pair, "=")
		if ok {
			environment[name] = value
		}
	}
	for _, entry := range overrides {
		environment[entry.Name] = entry.Value
	}
	return environment
}

// ModelTransportProxyVariables names the routing variables whose presence in
// the inspected launch environment refuses a filtered launch. It is exported
// because the inspected environment includes the HOST environment, which makes
// it an input a test binary inherits rather than authors: a fixture that wants
// a launch judged on its authored policy has to neutralize exactly this set,
// and a fixture carrying its own copy of the list would silently stop covering
// a variable added here.
//
// NO_PROXY/no_proxy are deliberately absent: they are exempted and overridden
// rather than refused over (docs/sandboxing.md, "the proxy environment is
// tclaude's").
func ModelTransportProxyVariables() []string {
	// One list, owned by the harness package, which also needs it to inspect
	// the `.env` file Gemini loads into its own environment.
	return harness.ModelTransportProxyEnvVars()
}

func modelTransportProxyVariable(environment map[string]string) string {
	for _, variable := range ModelTransportProxyVariables() {
		if strings.TrimSpace(environment[variable]) != "" {
			return variable
		}
	}
	return ""
}

func providerChangingArg(
	args []string,
	flags map[string]bool,
) (string, bool) {
	for _, argument := range args {
		name := argument
		if before, _, ok := strings.Cut(argument, "="); ok {
			name = before
		}
		if _, found := flags[name]; found {
			return name, true
		}
		for flag, takesValue := range flags {
			if !takesValue || !strings.HasPrefix(flag, "-") ||
				strings.HasPrefix(flag, "--") {
				continue
			}
			if strings.HasPrefix(argument, flag) && len(argument) > len(flag) {
				return flag, true
			}
		}
	}
	return "", false
}

func modelTransportLaunchError(
	h *harness.Harness,
	message string,
) error {
	name := ""
	if h != nil {
		name = h.Name
	}
	return &harness.SandboxCapabilityError{
		Harness: name,
		Kind:    harness.SandboxCapabilityModelTransport,
		Message: message,
	}
}

func ancestorDirsForModelTransport(path string) []string {
	path = filepath.Clean(path)
	var dirs []string
	for path != "." && path != string(filepath.Separator) {
		dirs = append(dirs, path)
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	return dirs
}

func uniqueCleanPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		clean := filepath.Clean(path)
		if clean == "." {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}
