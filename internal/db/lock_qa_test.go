package db

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// QA for Known gap 29: one velo serve per data directory.

// TestQALockHelperProcess is not a test: run as a child process with
// VELO_QA_LOCK_DIR set, it takes the lock, prints "locked" and holds it
// until its stdin closes or it is killed.
func TestQALockHelperProcess(t *testing.T) {
	dir := os.Getenv("VELO_QA_LOCK_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	l, err := LockDataDir(dir)
	if err != nil {
		os.Stdout.WriteString("error: " + err.Error() + "\n")
		os.Exit(3)
	}
	os.Stdout.WriteString("locked\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	_ = l.Close()
	os.Exit(0)
}

// qaLockInChild starts a child process holding the lock on dir.
func qaLockInChild(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestQALockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "VELO_QA_LOCK_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		t.Fatalf("child did not lock: %q %v", line, err)
	}
	return cmd
}

// A lock held by another process refuses this one; when that process is
// killed (a crash), the operating system lets go and the lock is granted.
func TestQALockAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	child := qaLockInChild(t, dir)
	if l, err := LockDataDir(dir); err == nil {
		_ = l.Close()
		t.Fatal("a second process got the lock")
	} else if !strings.Contains(err.Error(), "another velo serve") {
		t.Fatalf("error %q does not name another velo serve", err)
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("lock after the holder crashed: %v", err)
	}
	_ = l.Close()
}

// The other way round: this process holds it and a child is refused.
func TestQALockChildRefused(t *testing.T) {
	dir := t.TempDir()
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestQALockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "VELO_QA_LOCK_DIR="+dir)
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), "another velo serve") {
		t.Fatalf("child: %v %q", err, out)
	}
}

// The same directory reached through a symlink or a relative path is the
// same data directory.
func TestQALockSamePathSpelledDifferently(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, other := range []string{link, dir + "/", filepath.Join(dir, ".", "..", "data")} {
		if o, err := LockDataDir(other); err == nil {
			_ = o.Close()
			t.Errorf("%s locked while %s is held", other, dir)
		}
	}
}

// A velo.lock left behind by an earlier run does not block: an empty one or
// one left by a lock. (One holding junk is refused with a message naming the
// file: see TestLockDataDirJunkFile.)
func TestQALockStaleFile(t *testing.T) {
	for name, content := range map[string][]byte{
		"empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "velo.lock"), content, 0o644); err != nil {
				t.Fatal(err)
			}
			l, err := LockDataDir(dir)
			if err != nil {
				t.Fatalf("stale velo.lock blocks: %v", err)
			}
			_ = l.Close()
		})
	}
	// Left by a previous lock.
	dir := t.TempDir()
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	if _, err := os.Stat(filepath.Join(dir, "velo.lock")); err != nil {
		t.Fatalf("no velo.lock left: %v", err)
	}
	l, err = LockDataDir(dir)
	if err != nil {
		t.Fatalf("lock again: %v", err)
	}
	_ = l.Close()
}

// Close twice does not panic, and lock/close cycles do not leak the lock.
func TestQALockCycles(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 20; i++ {
		l, err := LockDataDir(dir)
		if err != nil {
			t.Fatalf("cycle %d: %v", i, err)
		}
		if err := l.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
	l, _ := LockDataDir(dir)
	_ = l.Close()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("second Close panicked: %v", r)
			}
		}()
		_ = l.Close()
	}()
}

// The lock does not get in the way of the database in the same directory:
// the server opens it, backup copies it.
func TestQALockLeavesTheDatabaseAlone(t *testing.T) {
	dir := t.TempDir()
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, err := Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatalf("open under the lock: %v", err)
	}
	defer s.Close()
	if err := Backup(filepath.Join(dir, "velo.db"), filepath.Join(t.TempDir(), "b.db")); err != nil {
		t.Fatalf("backup under the lock: %v", err)
	}
}

// A velo.lock this user cannot write (left by a run as root, say) is reported
// as a permission problem, not as another server.
func TestQALockReadOnlyLockFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "velo.lock")
	if err := os.WriteFile(p, nil, 0o444); err != nil {
		t.Fatal(err)
	}
	l, err := LockDataDir(dir)
	if err == nil {
		_ = l.Close()
		t.Fatal("locked through a read-only velo.lock")
	}
	if strings.Contains(err.Error(), "another velo serve") {
		t.Errorf("a read-only velo.lock is blamed on another server: %v", err)
	}
	t.Logf("error: %v", err)
}

// A data directory that is a file, or a velo.lock that is a directory, gives
// an error, not a panic or a lock.
func TestQALockOddPaths(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if l, err := LockDataDir(f); err == nil {
		_ = l.Close()
		t.Error("locked a data directory that is a file")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "velo.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := LockDataDir(dir)
	if err == nil {
		_ = l.Close()
		t.Error("locked with velo.lock a directory")
	} else if strings.Contains(err.Error(), "another velo serve") {
		t.Errorf("velo.lock a directory is blamed on another server: %v", err)
	}
	// Names that are URI syntax for SQLite.
	odd := filepath.Join(t.TempDir(), "d?a#t%a")
	l, err = LockDataDir(odd)
	if err != nil {
		t.Fatalf("lock %s: %v", odd, err)
	}
	defer l.Close()
	if _, err := os.Stat(filepath.Join(odd, "velo.lock")); err != nil {
		t.Errorf("velo.lock not made inside %s: %v", odd, err)
	}
	if o, err := LockDataDir(odd); err == nil {
		_ = o.Close()
		t.Error("second lock on an oddly named directory granted")
	}
}

// With a velo.lock this user can only read, a second server must still be
// refused: the lock may not silently become a no-op.
func TestQALockReadOnlyLockFileStillExcludes(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "velo.lock"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	first, err := LockDataDir(dir)
	if err != nil {
		t.Skipf("refused at once, which is fine: %v", err)
	}
	defer first.Close()
	if second, err := LockDataDir(dir); err == nil {
		_ = second.Close()
		t.Error("two locks granted in one process on a read-only velo.lock")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestQALockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "VELO_QA_LOCK_DIR="+dir)
	cmd.Stdin = strings.NewReader("\n")
	out, _ := cmd.Output()
	if strings.Contains(string(out), "locked") {
		t.Errorf("a second process got the lock on a read-only velo.lock: %q", out)
	}
}
