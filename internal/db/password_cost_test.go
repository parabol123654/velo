package db

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only tests change the bcrypt cost: outside _test.go files the hook appears
// once, in its own declaration, so real hashes keep DefaultCost, the cost of
// dummyHash.
func TestOnlyTestsChangeThePasswordCost(t *testing.T) {
	root := filepath.Join("..", "..")
	sawDecl := false
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for i, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, "SetPasswordCostForTests") || strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if filepath.ToSlash(rel) == "internal/db/auth.go" && strings.HasPrefix(line, "func SetPasswordCostForTests(") {
				sawDecl = true
				continue
			}
			t.Errorf("%s:%d uses SetPasswordCostForTests outside a test", rel, i+1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawDecl {
		t.Fatal("did not find the SetPasswordCostForTests declaration; is the walk root right?")
	}
}
