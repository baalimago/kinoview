package series

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/testboil"
)

// chattyStderr writes 200 KB to stderr and then leaves with exitCode, which a
// child that nobody drains cannot do: the write blocks on the full pipe.
func chattyStderr(exitCode int) string {
	return fmt.Sprintf(`head -c 204800 /dev/zero | tr '\0' x >&2; exit %d`, exitCode)
}

const stderrRunes = 204800

func TestDefaultRunner_DrainsStderr(t *testing.T) {
	t.Parallel()
	t.Run("commandrunner.pipe.1 a child writing 200 KB of stderr never blocks the pipe", func(t *testing.T) {
		stdout, wait, err := defaultRunner{}.Pipe(context.Background(), "sh", "-c", `head -c 204800 /dev/zero | tr '\0' x >&2; printf ok`)
		if err != nil {
			t.Fatalf("Pipe: %v", err)
		}
		out, readErr := io.ReadAll(stdout)
		if readErr != nil {
			t.Fatalf("reading stdout: %v", readErr)
		}
		if err := wait(); err != nil {
			t.Fatalf("wait: %v", err)
		}
		if string(out) != "ok" {
			t.Fatalf("expected stdout 'ok', got %q", out)
		}
	})

	t.Run("commandrunner.pipe.1 the wait error carries the drained stderr", func(t *testing.T) {
		stdout, wait, err := defaultRunner{}.Pipe(context.Background(), "sh", "-c", chattyStderr(3))
		if err != nil {
			t.Fatalf("Pipe: %v", err)
		}
		if _, err := io.ReadAll(stdout); err != nil {
			t.Fatalf("reading stdout: %v", err)
		}
		err = wait()
		if err == nil {
			t.Fatal("expected an error from the non-zero exit")
		}
		if !strings.Contains(err.Error(), strings.Repeat("x", stderrRunes)) {
			t.Fatalf("expected the error to carry all %d stderr bytes, got %d bytes", stderrRunes, len(err.Error()))
		}
	})

	t.Run("commandrunner.output.1 a non-zero exit returns an error carrying the drained stderr", func(t *testing.T) {
		out, err := defaultRunner{}.Output(context.Background(), "sh", "-c", chattyStderr(4))
		if err == nil {
			t.Fatal("expected an error from the non-zero exit")
		}
		if len(out) != 0 {
			t.Fatalf("expected no stdout, got %d bytes", len(out))
		}
		if !strings.Contains(err.Error(), strings.Repeat("x", stderrRunes)) {
			t.Fatalf("expected the error to carry all %d stderr bytes, got %d bytes", stderrRunes, len(err.Error()))
		}
	})

	t.Run("commandrunner.output.1 Output returns stdout after draining 200 KB of stderr", func(t *testing.T) {
		out, err := defaultRunner{}.Output(context.Background(), "sh", "-c", `head -c 204800 /dev/zero | tr '\0' x >&2; printf done`)
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		if string(out) != "done" {
			t.Fatalf("expected stdout 'done', got %q", out)
		}
	})

	t.Run("commandrunner.pipe.1 a command that cannot start returns an error and no stream", func(t *testing.T) {
		stdout, wait, err := defaultRunner{}.Pipe(context.Background(), "kinoview-no-such-decoder-binary")
		if err == nil {
			t.Fatal("expected an error from the missing decoder")
		}
		if stdout != nil || wait != nil {
			t.Fatalf("expected no stream and no wait func, got %v and %v", stdout, wait != nil)
		}
	})
}

func TestDefaultRunner_Cancel(t *testing.T) {
	t.Parallel()
	t.Run("commandrunner.pipe.1 cancelling the context kills the child and wait returns promptly", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		stdout, wait, err := defaultRunner{}.Pipe(ctx, "sh", "-c", fmt.Sprintf("echo $$ > %q; exec sleep 30", pidFile))
		if err != nil {
			t.Fatalf("Pipe: %v", err)
		}
		defer stdout.Close()
		pid := readPID(t, pidFile)

		cancel()
		done := make(chan error, 1)
		start := time.Now()
		go func() { done <- wait() }()

		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected the killed child to report a failed exit")
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Fatalf("wait took %v after the cancel, want the child killed at once", elapsed)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("wait did not return after the context was cancelled")
		}

		testboil.CheckTrueWithinTimeout(t, func(t *testing.T) bool {
			return syscall.Kill(pid, 0) == syscall.ESRCH
		}, 5*time.Second, 10*time.Millisecond)
	})
}

// readPID waits for the child to publish its process id, so the test cancels a
// child it knows about instead of racing it.
func readPID(t *testing.T, pidFile string) int {
	t.Helper()
	var pid int
	testboil.CheckTrueWithinTimeout(t, func(t *testing.T) bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil && pid > 0
	}, 10*time.Second, 10*time.Millisecond)
	return pid
}

func TestNewExtractor_Defaults(t *testing.T) {
	t.Parallel()
	t.Run("newextractor.1 NewExtractor with no option uses the real command runner", func(t *testing.T) {
		ext := NewExtractor(DefaultParams())
		if ext == nil {
			t.Fatal("expected a non-nil Extractor")
		}
		impl, ok := ext.(*extractor)
		if !ok {
			t.Fatalf("expected *extractor, got %T", ext)
		}
		if _, ok := impl.runner.(defaultRunner); !ok {
			t.Fatalf("expected the real command runner, got %T", impl.runner)
		}
	})

	t.Run("newextractor.1 a nil option is ignored and a nil runner falls back to the real runner", func(t *testing.T) {
		impl, ok := NewExtractor(DefaultParams(), nil, WithRunner(nil)).(*extractor)
		if !ok {
			t.Fatal("expected *extractor")
		}
		if _, ok := impl.runner.(defaultRunner); !ok {
			t.Fatalf("expected the real command runner, got %T", impl.runner)
		}
	})
}

func TestNewExtractor_WithRunner(t *testing.T) {
	t.Parallel()
	t.Run("withrunner.1 every decode goes through the given runner and no child is spawned", func(t *testing.T) {
		runner := newFakeRunner(4)
		spans, err := NewExtractor(DefaultParams(), WithRunner(runner)).Extract(context.Background(), "/no/such/episode.mkv", Window{})
		if err != nil {
			t.Fatalf("Extract through the fake runner: %v", err)
		}
		if len(spans) != 1 {
			t.Fatalf("expected one span, got %d: %+v", len(spans), spans)
		}
		assertPCM(t, "the fake runner span", spans[0].PCM, 0, 4*8000)
		if got := len(runner.decodes()); got != 1 {
			t.Fatalf("expected one decode through the fake runner, got %d", got)
		}
	})
}
