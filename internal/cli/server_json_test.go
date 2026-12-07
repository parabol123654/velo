package cli

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// server.json (MCP Registry format) tells registries and scanners how to run
// `velo mcp`. It must stay in step with the Dockerfile's ownership label,
// the image the release publishes, and the variables `velo mcp` reads.
func TestServerJSONMatchesTheRepo(t *testing.T) {
	raw, err := os.ReadFile("../../server.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Schema      string `json:"$schema"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Repository  struct {
			URL    string `json:"url"`
			Source string `json:"source"`
		} `json:"repository"`
		Packages []struct {
			RegistryType     string                `json:"registryType"`
			Identifier       string                `json:"identifier"`
			Transport        struct{ Type string } `json:"transport"`
			RuntimeArguments []struct {
				Type, Name, Value string
			} `json:"runtimeArguments"`
			PackageArguments []struct {
				Type, Value string
			} `json:"packageArguments"`
			EnvironmentVariables []struct {
				Name       string `json:"name"`
				IsRequired bool   `json:"isRequired"`
				IsSecret   bool   `json:"isSecret"`
			} `json:"environmentVariables"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("server.json: %v", err)
	}
	if !strings.HasPrefix(s.Schema, "https://static.modelcontextprotocol.io/schemas/") {
		t.Errorf("$schema %q", s.Schema)
	}
	if s.Name != "io.github.parabol123654/velo" {
		t.Errorf("name %q", s.Name)
	}
	if n := len(s.Description); n == 0 || n > 100 {
		t.Errorf("description is %d characters; the registry allows 1 to 100", n)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(s.Version) {
		t.Errorf("version %q is not an exact version", s.Version)
	}
	if s.Repository.URL != "https://github.com/parabol123654/velo" || s.Repository.Source != "github" {
		t.Errorf("repository %+v", s.Repository)
	}

	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), `LABEL io.modelcontextprotocol.server.name="`+s.Name+`"`) {
		t.Errorf("the Dockerfile lacks the label naming %s, which the registry checks", s.Name)
	}

	if len(s.Packages) != 1 {
		t.Fatalf("packages %+v", s.Packages)
	}
	p := s.Packages[0]
	if p.RegistryType != "oci" || p.Identifier != "ghcr.io/parabol123654/velo:v"+s.Version || p.Transport.Type != "stdio" {
		t.Errorf("package %s %s %s; want the release image ghcr.io/parabol123654/velo:v%s over stdio", p.RegistryType, p.Identifier, p.Transport.Type, s.Version)
	}
	// The image's entrypoint runs the web server, so the package must point
	// docker at the velo binary and pass the mcp subcommand.
	if len(p.RuntimeArguments) != 1 || p.RuntimeArguments[0].Name != "--entrypoint" || p.RuntimeArguments[0].Value != "velo" {
		t.Errorf("runtimeArguments %+v; want --entrypoint velo", p.RuntimeArguments)
	}
	if len(p.PackageArguments) != 1 || p.PackageArguments[0].Type != "positional" || p.PackageArguments[0].Value != "mcp" {
		t.Errorf("packageArguments %+v; want the positional mcp", p.PackageArguments)
	}
	env := map[string]bool{}
	for _, e := range p.EnvironmentVariables {
		env[e.Name] = true
		if !e.IsRequired {
			t.Errorf("%s should be required", e.Name)
		}
		if (e.Name == "VELO_TOKEN") != e.IsSecret {
			t.Errorf("%s isSecret = %v", e.Name, e.IsSecret)
		}
	}
	if len(env) != 2 || !env["VELO_URL"] || !env["VELO_TOKEN"] {
		t.Errorf("environment variables %v; want VELO_URL and VELO_TOKEN", env)
	}
}
