package db

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// QA for gap 33: scripts/demo.sh, driven through sh. These tests need the
// built ./velo at the repo root and a POSIX sh; they skip without them.

func demoRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "velo")); err != nil {
		t.Skip("no ./velo at the repo root; run make build first")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	return root
}

// demoFreeAddr is a free port in 18600-18699, the range QA uses.
func demoFreeAddr(t *testing.T) string {
	t.Helper()
	for p := 18600; p < 18700; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			continue
		}
		ln.Close()
		return addr
	}
	t.Skip("no free port in 18600-18699")
	return ""
}

// demoEnv is the environment with a private TMPDIR, so a leftover
// velo-demo.* directory is visible, and VELO_DEMO_ADDR set.
func demoEnv(tmp, addr string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "VELO_DEMO_ADDR=") {
			continue
		}
		env = append(env, kv)
	}
	return append(append(env, "TMPDIR="+tmp, "VELO_DEMO_ADDR="+addr), extra...)
}

func demoLeftovers(t *testing.T, tmp string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(tmp, "velo-demo.*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The script decides something answers at the address when velo login says
// the token is refused (a Velo) or the answer is not Velo's (anything else).
// If that text ever changes, make demo could write into another server.
func TestDemoScriptProbeWording(t *testing.T) {
	root := demoRepoRoot(t)
	probe := func(url string) string {
		addr := strings.TrimPrefix(url, "http://")
		cmd := exec.Command(filepath.Join(root, "velo"), "login", "--url", url, "--token", "velo_probe")
		cmd.Env = append(demoEnv(t.TempDir(), addr), "HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir())
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	velo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"has_users":false,"user":null}`)) // what Velo answers a bad token
	}))
	defer velo.Close()
	if out := probe(velo.URL); !strings.Contains(out, "does not accept this token") {
		t.Errorf("velo login to a Velo says %q; scripts/demo.sh looks for \"does not accept this token\"", out)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if out := probe(other.URL); !strings.Contains(out, "did not answer as velo serve does") {
		t.Errorf("velo login to another server says %q; scripts/demo.sh looks for \"did not answer as velo serve does\"", out)
	}
	if out := probe("http://" + demoFreeAddr(t)); strings.Contains(out, "does not accept this token") || strings.Contains(out, "did not answer as velo serve does") {
		t.Errorf("velo login to a closed port says %q, which the script would take for an answer", out)
	}
}

func TestDemoScriptRefusesWhenAddressAnswers(t *testing.T) {
	root := demoRepoRoot(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	tmp := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "scripts", "demo.sh"))
	cmd.Env = demoEnv(tmp, addr)
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		t.Errorf("exit = %v; want 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "already answers") {
		t.Errorf("output %q; want it to say something already answers", out)
	}
	if left := demoLeftovers(t, tmp); len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
}

// Without ./velo (the script run on its own, or a failed build) the script
// should say the binary is missing, not that a server answers.
func TestDemoScriptMissingBinary(t *testing.T) {
	root := demoRepoRoot(t)
	copyRoot := t.TempDir()
	for _, f := range []string{"scripts/demo.sh", "demo/demo.json"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(copyRoot, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmp := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(copyRoot, "scripts", "demo.sh"))
	cmd.Env = demoEnv(tmp, demoFreeAddr(t))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("succeeded without ./velo:\n%s", out)
	}
	if strings.Contains(string(out), "already answers") {
		t.Errorf("without ./velo the script blames the port:\n%s", out)
	}
	if left := demoLeftovers(t, tmp); len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
}

// A full run from another working directory: the banner's CLI line lists the
// demo issues, SIGTERM stops the server and deletes the temp dir, and the
// caller's own config file is untouched.
func TestDemoScriptRunsAndCleansUp(t *testing.T) {
	root := demoRepoRoot(t)
	addr := demoFreeAddr(t)
	tmp := t.TempDir()
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "velo", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"url":"http://example.invalid","token":"velo_mine"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := func() [32]byte {
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	before := sum()

	cmd := exec.Command("sh", filepath.Join(root, "scripts", "demo.sh"))
	cmd.Dir = t.TempDir()
	cmd.Env = demoEnv(tmp, addr, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"VELO_URL=http://example.invalid", "VELO_TOKEN=velo_mine")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := false
	t.Cleanup(func() {
		if !exited {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	})

	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var cliLine string
	guard := time.After(90 * time.Second) // a hang guard, not a timing assumption
wait:
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the script ended before its banner; stderr:\n%s", stderr.String())
			}
			if strings.Contains(l, "velo issue list") {
				cliLine = strings.TrimSpace(l)
			}
			if strings.Contains(l, "Ctrl-C stops it") {
				break wait
			}
		case <-guard:
			t.Fatalf("no banner; stderr:\n%s", stderr.String())
		}
	}
	go func() {
		for range lines {
		}
	}()
	if cliLine == "" {
		t.Fatal("the banner has no CLI line")
	}

	// The banner's line as a user would paste it, from the repo root.
	t.Run("BannerCLILine", func(t *testing.T) {
		cli := exec.Command("sh", "-c", cliLine)
		cli.Dir = root
		cli.Env = demoEnv(tmp, addr)
		out, err := cli.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "DEMO-1 ") {
			t.Errorf("banner CLI line %q: %v\n%s", cliLine, err, out)
		}
	})
	t.Run("BannerCLILineWithVeloEnv", func(t *testing.T) {

		// Users who work with velo often export VELO_URL and VELO_TOKEN; then the
		// banner's line must still reach the demo, not their own server.
		cli := exec.Command("sh", "-c", cliLine)
		cli.Dir = root
		cli.Env = demoEnv(tmp, addr, "VELO_URL=http://"+demoFreeAddr(t), "VELO_TOKEN=velo_mine")
		out, err := cli.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "DEMO-1 ") {
			t.Errorf("banner CLI line with VELO_URL and VELO_TOKEN exported: %v\n%s", err, out)
		}
	})

	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	werr := cmd.Wait()
	exited = true
	if ee, ok := werr.(*exec.ExitError); !ok || ee.ExitCode() != 130 {
		t.Errorf("exit after SIGTERM = %v; want 130", werr)
	}
	if left := demoLeftovers(t, tmp); len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Errorf("something still listens at %s after the script ended", addr)
	}
	if sum() != before {
		t.Error("the caller's config.json changed")
	}
}
