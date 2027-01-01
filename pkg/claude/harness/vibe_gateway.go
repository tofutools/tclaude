package harness

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// VibeGatewayProvider is the one provider a Vibe launch with a model gateway
// knows.
const VibeGatewayProvider = "tclaude-gateway"

var vibeGatewayModelRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// vibeManagedDir holds the settings that a machine's administrator deploys.
// They outrank every setting of the user. Tests swap it.
var vibeManagedDir = func() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/MistralVibe"
	}
	return "/etc/mistral-vibe"
}

// VibeGatewayModel is the model of a gateway launch: the launch's own, or for
// a resume the one the session was saved with, as Vibe takes none then. The
// bridge serves exactly one Responses model, and its ID is its alias too.
func VibeGatewayModel(model, effort, resumeID string, args []string) (string, error) {
	if model == "" && resumeID != "" {
		model = VibeSessionModel(resumeID)
	}
	if !vibeGatewayModelRe.MatchString(model) || strings.EqualFold(model, "auto") {
		return "", errors.New("vibe model gateway requires an explicit model ID, without a provider prefix")
	}
	if effort != "" && effort != "off" {
		return "", errors.New("vibe model gateway does not support a thinking level, omit --effort or use off")
	}
	if len(args) != 0 {
		return "", errors.New("vibe model gateway does not accept pass-through arguments")
	}
	return model, nil
}

// PrepareVibeGateway runs inside the final launch environment and gives Vibe a
// home of its own for this launch. Vibe's settings come in layers, and it drops
// what it cannot read: laid over the user's home, a gateway could silently end
// at the user's own provider. So none of their settings, sign-ins, hooks or
// plugins are in it. Conversations, and nothing else, stay in the ordinary
// store, linked in; trust decisions are copied.
func PrepareVibeGateway(base, model, bearer string) (env []string, cleanup func(), err error) {
	if _, err := VibeGatewayModel(model, "", "", nil); err != nil {
		return nil, nil, err
	}
	home := vibeHome()
	if home == "" {
		return nil, nil, errors.New("cannot resolve Vibe's home directory (VIBE_HOME)")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	managed := filepath.Join(vibeManagedDir(), "managed_config.toml")
	if _, err := os.Stat(managed); !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s outranks the model gateway's settings; launch refused", managed)
	}
	home = vibeRealPath(home)
	trust, err := vibeGatewayTrust(home)
	if err != nil {
		return nil, nil, err
	}
	config, err := toml.Marshal(map[string]any{
		"active_model": model, "allowed_models": []string{model}, "enable_builtin_models": false,
		// Each would contact Mistral, or look for a key to do so.
		"enable_model_catalog": false, "enable_connectors": false, "enable_telemetry": false,
		"enable_update_checks": false, "enable_auto_update": false,
		"providers": []map[string]any{{
			"name": VibeGatewayProvider, "api_base": base, "api_key_env_var": "TCLAUDE_MODEL_PROXY_TOKEN",
			"api_style": "openai-responses", "preserve_api_base": true,
		}},
		"models": []map[string]any{{
			"name": model, "alias": model, "provider": VibeGatewayProvider, "thinking": "off",
			"supports_images": false, "max_context_length": 64000,
		}},
	})
	if err != nil {
		return nil, nil, err
	}
	sessions, err := vibeGatewaySessions(home)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "tclaude-vibe-gateway-*")
	if err != nil {
		return nil, nil, err
	}
	// Vibe compares resolved paths when it looks for a project.
	dir = vibeRealPath(dir)
	cleanup = func() { _ = os.RemoveAll(dir) }
	err = errors.Join(
		vibeGatewayProject(dir, home, cwd),
		os.Mkdir(filepath.Join(dir, "logs"), 0o700),
	)
	if err == nil {
		err = errors.Join(
			os.Symlink(sessions, filepath.Join(dir, "logs", "session")),
			os.WriteFile(filepath.Join(dir, vibeTrustFileName), trust, 0o600),
			os.WriteFile(filepath.Join(dir, "config.toml"), config, 0o600),
		)
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	// The token goes by environment alone, never into a file. The last one
	// keeps Vibe from taking a Mistral key out of the system's keyring.
	return []string{"VIBE_HOME=" + dir, "TCLAUDE_MODEL_PROXY_TOKEN=" + bearer, "VIBE_TEST_DISABLE_KEYRING=1"}, cleanup, nil
}

// vibeGatewayProject refuses a project whose settings change models or
// providers. Vibe looks upwards until the parent of the home it runs with,
// which is the temporary one, so it may look further than it would otherwise.
// It stops at the first file; the user's own home is no project, see
// vibeGatewayTrust.
func vibeGatewayProject(gatewayHome, home, cwd string) error {
	project := vibeProjectConfig(gatewayHome, cwd)
	if project == "" || vibeRealPath(filepath.Dir(project)) == home {
		return nil
	}
	settings, err := readVibeRouteSettings(project, false)
	if err != nil {
		return err
	}
	if settings.Providers != nil || settings.Models != nil || settings.AllowedModels != nil ||
		settings.ActiveModel != nil || settings.BuiltinModels != nil || settings.CompactionModel != nil {
		return fmt.Errorf("%s changes the models or providers, which would bypass the model gateway; launch refused", project)
	}
	return nil
}

// vibeGatewaySessions is the folder of the user's conversation store, made if it
// is missing. Vibe refuses a store ("unified") that is a link itself, so the
// folder around it is what gets linked.
// Nothing below their home may be a link: the launch writes there, and a link
// could lead it into their settings.
func vibeGatewaySessions(home string) (string, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	sessions := filepath.Join(home, "logs", "session")
	for _, path := range []string{filepath.Dir(sessions), sessions, filepath.Join(sessions, "unified")} {
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s is not a plain directory, which the model gateway needs for Vibe's conversations; launch refused", path)
		}
	}
	return sessions, nil
}

// vibeGatewayTrust is the user's trust store for a launch with another home,
// with their own home, which Vibe could then take for a project's, untrusted.
func vibeGatewayTrust(home string) ([]byte, error) {
	var store struct {
		Trusted   []string `toml:"trusted"`
		Untrusted []string `toml:"untrusted"`
	}
	raw, err := readRegularFile(filepath.Join(home, vibeTrustFileName), true, vibeListingLimit)
	if err == nil {
		err = toml.Unmarshal(raw, &store)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read Vibe's trust store: %w", err)
	}
	store.Trusted = slices.DeleteFunc(store.Trusted, func(path string) bool { return path == home })
	store.Untrusted = append(store.Untrusted, home)
	return toml.Marshal(store)
}

// VibeGatewayCompetingVariable reports whether a variable could bring a
// setting, a key or another home of the user's into a gateway launch.
func VibeGatewayCompetingVariable(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, "VIBE_") || strings.HasPrefix(name, "MISTRAL_")
}
