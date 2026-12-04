package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
)

// A CLI test that forgets --url or --token must not reach the developer's
// saved server and token, nor a dev server on the default address: TestMain
// points the config directory at a temporary one and VELO_URL at a closed port.
func TestCLITestsDoNotUseSavedConfig(t *testing.T) {
	if p := client.ConfigPath(); !strings.HasPrefix(p, os.TempDir()) {
		t.Errorf("config path %s is outside the temp dir", p)
	}
	cfg := client.LoadConfig("", "")
	if cfg.URL != unreachableURL || cfg.Token != "" {
		t.Errorf("config without flags = %+v, want URL %s and no token", cfg, unreachableURL)
	}
}

// unreachableURL is a closed port, so a request fails at once.
const unreachableURL = "http://127.0.0.1:1"
