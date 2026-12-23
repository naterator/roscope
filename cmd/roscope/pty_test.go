package roscopecmd_test

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTUIPTYLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix PTY lifecycle test is not applicable on Windows")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for PTY test")
	}

	binPath := filepath.Join(t.TempDir(), "roscope")
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	dir := testdataDir(t)
	pyScript := `
import fcntl, os, pty, select, struct, subprocess, sys, termios, time

bin_path, log_dir = sys.argv[1], sys.argv[2]
master, slave = pty.openpty()
# Set 80x24 window size on PTY.
fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 80, 0, 0))
env = dict(os.environ)
env["NO_COLOR"] = "1"
env["TERM"] = "xterm-256color"

proc = subprocess.Popen(
    [bin_path, "tui", "--config", "../../config/example.yaml", "--dir", log_dir, "--since", "2026-12-19"],
    stdin=slave, stdout=slave, stderr=slave, env=env, close_fds=True,
)
os.close(slave)

def read_until(needle, timeout=4.0):
    buf = bytearray()
    end = time.time() + timeout
    while time.time() < end:
        r, _, _ = select.select([master], [], [], 0.1)
        if r:
            try:
                chunk = os.read(master, 4096)
            except OSError:
                break
            if not chunk:
                break
            buf.extend(chunk)
            if needle.encode() in buf:
                return buf.decode("utf-8", "replace")
    return buf.decode("utf-8", "replace")

initial = read_until("LIVE")
if "LIVE" not in initial:
    proc.terminate()
    sys.exit(f"missing LIVE in initial PTY output: {initial!r}")

# Press Enter to inspect details
os.write(master, b"\r")
details = read_until("Event Details")
if "Event Details" not in details:
    proc.terminate()
    sys.exit(f"missing Event Details after Enter: {details!r}")

# Press Esc to return, then q to quit cleanly
os.write(master, b"\x1b")
time.sleep(0.15)
os.write(master, b"q")

# Drain remaining output after exit
deadline = time.time() + 4.0
while proc.poll() is None and time.time() < deadline:
    r, _, _ = select.select([master], [], [], 0.1)
    if r:
        try:
            os.read(master, 4096)
        except OSError:
            break

rc = proc.wait(timeout=2)
os.close(master)
if rc != 0:
    sys.exit(f"expected exit 0, got {rc}")
print("PTY_OK")
`
	cmd := exec.Command("python3", "-c", pyScript, binPath, dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("PTY TUI lifecycle test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "PTY_OK") {
		t.Fatalf("unexpected PTY test output: %s", string(out))
	}
}
