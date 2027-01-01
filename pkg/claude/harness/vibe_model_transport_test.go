package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const vibeRouteConfig = `
active_model = "lab"
[[providers]]
name = "lab"
api_base = "https://lab.example.com/v1"
[[models]]
name = "lab-1"
provider = "lab"
alias = "lab"
`

func TestVibeLaunchModelRoute(t *testing.T) {
	const mistral = "https://api.mistral.ai/v1"
	for name, tc := range map[string]struct {
		files       map[string]string
		environment map[string]string
		model       string
		cwd         string
		endpoint    string
		auxiliary   []string
		refused     string
	}{
		"no settings":                 {endpoint: mistral},
		"a catalog model":             {model: "some-mistral-model", endpoint: mistral},
		"a browser sign-in":           {files: map[string]string{"auth_mechanism.json": `{"mechanism":"oidc"}`}, endpoint: mistral, auxiliary: []string{"https://auth.mistral.ai"}},
		"an API key":                  {files: map[string]string{"auth_mechanism.json": `{"mechanism":"api_key"}`}, endpoint: mistral},
		"an own provider":             {files: map[string]string{"config.toml": vibeRouteConfig}, endpoint: "https://lab.example.com/v1"},
		"the launch's model wins":     {files: map[string]string{"config.toml": vibeRouteConfig}, model: "mistral-large-4-0", endpoint: mistral},
		"a model without an alias":    {files: map[string]string{"config.toml": "[[models]]\nname = \"m\"\nprovider = \"llamacpp\"\n"}, model: "m", endpoint: "http://127.0.0.1:8080/v1"},
		"models as a table":           {files: map[string]string{"config.toml": "[models.local]\nname = \"m\"\nprovider = \"llamacpp\"\n"}, model: "local", endpoint: "http://127.0.0.1:8080/v1"},
		"a moved Mistral":             {files: map[string]string{"config.toml": "[[providers]]\nname = \"mistral\"\napi_base = \"https://api.eu.mistral.ai/v1\"\n"}, endpoint: "https://api.eu.mistral.ai/v1"},
		"config.toml over config.d":   {files: map[string]string{"config.toml": "active_model = \"mistral-large-4-0\"\n", "config.d/10.toml": vibeRouteConfig}, endpoint: mistral},
		"config.d alone":              {files: map[string]string{"config.d/10.toml": vibeRouteConfig}, endpoint: "https://lab.example.com/v1"},
		"a harmless project file":     {files: map[string]string{"../work/.vibe/config.toml": "theme = \"dark\"\n"}, endpoint: mistral},
		"a harmless .env":             {files: map[string]string{".env": "MISTRAL_API_KEY=x\n"}, endpoint: mistral},
		"a project's provider":        {files: map[string]string{"../work/.vibe/config.toml": vibeRouteConfig}, model: "lab", refused: "ambiguous"},
		"a project's model":           {files: map[string]string{"../work/.vibe/config.toml": "active_model = \"other\"\n"}, refused: "ambiguous"},
		"a project's model, not used": {files: map[string]string{"../work/.vibe/config.toml": "active_model = \"other\"\n"}, model: "mistral-large-4-0", endpoint: mistral},
		"a proxy in .env":             {files: map[string]string{".env": "HTTPS_PROXY=http://proxy.example.com\n"}, refused: "HTTPS_PROXY"},
		"a model in .env":             {files: map[string]string{".env": "export VIBE_ACTIVE_MODEL=lab\n"}, refused: "VIBE_ACTIVE_MODEL"},
		"a model in the environment":  {environment: map[string]string{"VIBE_ACTIVE_MODEL": "lab"}, refused: "VIBE_ACTIVE_MODEL"},
		"a part of a setting":         {environment: map[string]string{"vibe_models__lab__provider": "x"}, refused: "vibe_models__lab__provider"},
		"another variable of Vibe's":  {environment: map[string]string{"VIBE_MODELS_SEEN": "x"}, endpoint: mistral},
		"an allowed model":            {files: map[string]string{"config.toml": "allowed_models = [\"lab-1\"]\n" + vibeRouteConfig}, endpoint: "https://lab.example.com/v1"},
		"a model left out":            {files: map[string]string{"config.toml": "allowed_models = [\"lab-1\"]\n" + vibeRouteConfig}, model: "mistral-large-4-0", refused: "allowed_models"},
		"an unknown provider":         {files: map[string]string{"config.toml": "[[models]]\nname = \"m\"\nprovider = \"gone\"\n"}, model: "m", refused: "no api_base"},
		"an alias in the list":        {files: map[string]string{"config.toml": "allowed_models = [\"lab\"]\n" + vibeRouteConfig}, refused: "allowed_models"},
		"an empty pin clears a lower": {files: map[string]string{"config.toml": "active_model = \"\"\n", "config.d/10.toml": vibeRouteConfig}, endpoint: mistral},
		"a hidden file in config.d":   {files: map[string]string{"config.d/.10.toml": vibeRouteConfig}, endpoint: mistral},
		"no built-in, unpinned":       {files: map[string]string{"config.toml": "enable_builtin_models = false\nactive_model = \"\"\n", "config.d/10.toml": vibeRouteConfig}, refused: "built-in model"},
		"no built-in, chosen":         {files: map[string]string{"config.toml": "enable_builtin_models = false\nactive_model = \"\"\n", "config.d/10.toml": vibeRouteConfig}, model: "lab", endpoint: "https://lab.example.com/v1"},
		"no built-in by variable":     {environment: map[string]string{"VIBE_ENABLE_BUILTIN_MODELS": "false"}, refused: "VIBE_ENABLE_BUILTIN_MODELS"},
		"a project clears the pin":    {files: map[string]string{"config.toml": vibeRouteConfig, "../work/.vibe/config.toml": "active_model = \"\"\n"}, refused: "ambiguous"},
		"a project above":             {files: map[string]string{"../work/.vibe/config.toml": vibeRouteConfig}, cwd: "sub/deeper", model: "lab", refused: "ambiguous"},
		"a nearer project file":       {files: map[string]string{"../work/.vibe/config.toml": vibeRouteConfig, "../work/sub/.vibe/config.toml": "theme = \"dark\"\n"}, cwd: "sub/deeper", endpoint: mistral},
		"above the home's folder":     {files: map[string]string{"../.vibe/config.toml": vibeRouteConfig}, endpoint: mistral},
		"broken settings":             {files: map[string]string{"config.toml": "active_model = "}, refused: "config.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			top := testutil.CanonicalTempDir(t)
			home, work := filepath.Join(top, "vibe"), filepath.Join(top, "work")
			for file, text := range tc.files {
				path := filepath.Join(home, file)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
			}
			require.NoError(t, os.MkdirAll(filepath.Join(work, tc.cwd), 0o700))
			environment := map[string]string{"VIBE_HOME": home}
			for name, value := range tc.environment {
				environment[name] = value
			}
			got, err := VibeLaunchModelRoute(environment, tc.model, filepath.Join(work, tc.cwd))
			if tc.refused != "" {
				require.ErrorContains(t, err, tc.refused)
				return
			}
			require.NoError(t, err)
			assert.True(t, got.ProviderResolved)
			assert.Equal(t, tc.endpoint, got.BaseURL)
			assert.Equal(t, tc.auxiliary, got.AuxiliaryBaseURLs)
		})
	}
}

func TestVibeModelTransport(t *testing.T) {
	got, err := vibeModelTransport{}.ResolveModelTransport(ResolvedModelTransport{
		Provider: "mistral", BaseURL: "https://api.mistral.ai/v1",
		AuxiliaryBaseURLs: []string{"https://auth.mistral.ai"}, ProviderResolved: true,
	})
	require.NoError(t, err)
	assert.Equal(t, []sandboxpolicy.NetworkAllowEntry{
		{Domain: "api.mistral.ai", Ports: []int{443}}, {Domain: "auth.mistral.ai", Ports: []int{443}},
	}, got.Destinations)
	_, err = vibeModelTransport{}.ResolveModelTransport(ResolvedModelTransport{Provider: "mistral"})
	require.Error(t, err, "an unresolved provider is no proof")
}

func TestVibeSessionModel(t *testing.T) {
	home := vibeHomeForTest(t)
	const id = "42222222-3333-4444-8555-777777777777"
	assert.Empty(t, VibeSessionModel(id))
	dir := filepath.Join(home, "logs", "session", "unified", id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"),
		[]byte(`{"entry":{"metadata":{"active_model":"lab"}}}`), 0o600))
	assert.Equal(t, "lab", VibeSessionModel(id))
	assert.Empty(t, VibeSessionModel("../"+id))
}

func TestVibeLaunchModelRouteFollowsALinkedConfig(t *testing.T) {
	top := testutil.CanonicalTempDir(t)
	home := filepath.Join(top, "vibe")
	require.NoError(t, os.MkdirAll(home, 0o700))
	dotfile := filepath.Join(top, "dotfile.toml")
	require.NoError(t, os.WriteFile(dotfile, []byte(vibeRouteConfig), 0o600))
	require.NoError(t, os.Symlink(dotfile, filepath.Join(home, "config.toml")))
	got, err := VibeLaunchModelRoute(map[string]string{"VIBE_HOME": home}, "", top)
	require.NoError(t, err)
	assert.Equal(t, "https://lab.example.com/v1", got.BaseURL)
}
