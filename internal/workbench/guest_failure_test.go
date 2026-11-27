package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sylvinus/agent-vm/internal/diagnostics"
)

func TestGuestFailuresReachTaskDetails(t *testing.T) {
	if _, err := os.Stat(sshExecutable()); err != nil {
		t.Skip("OpenSSH unavailable")
	}
	instance := strings.Repeat("a", 24)
	for _, tc := range []struct {
		name, stage string
		run         func(*Server) error
	}{
		{"attach", "guest-connection-snapshot", (*Server).attach},
		{"safety", "guest-connection-snapshot", (*Server).runSafetyCheck},
		{"desktop-instance-start", "desktop-support", func(s *Server) error {
			return s.changeAccountDesktop(context.Background(), instance, claudeAccount{}, "start")
		}},
		{"desktop-instance-stop", "desktop-instance-stop", func(s *Server) error {
			return s.changeAccountDesktop(context.Background(), instance, claudeAccount{}, "stop")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := transferMountServer(t, true, "current")
			// Fail in the real SSH client's configuration parser, before it can dial.
			const privateDomain = "fixture-secret.example"
			config := []byte("Host *\n FixtureSSHError" + privateDomain + " yes\n")
			if err := os.WriteFile(filepath.Join(s.instanceDir(), "ssh.config"), config, 0600); err != nil {
				t.Fatal(err)
			}
			previous := diagnostics.Default()
			store := diagnostics.New(s.profile)
			diagnostics.SetDefault(store)
			t.Cleanup(func() { diagnostics.SetDefault(previous) })
			var got error
			if _, err := s.jobs.submit(&s.op, tc.name, 0, nil, nil, func() error {
				got = tc.run(s)
				return got
			}); err != nil {
				t.Fatal(err)
			}
			s.jobs.workers.Wait()
			var exit *exec.ExitError
			if !errors.As(got, &exit) || exit.ExitCode() != 255 {
				t.Fatalf("lost SSH exit status: %v", got)
			}
			job := s.jobs.snapshot()
			if job.Error == "" || strings.Contains(job.Error, "stderr=") || strings.Contains(job.Error, privateDomain) {
				t.Fatalf("unexpected UI error %q", job.Error)
			}
			events, err := store.EventsSince(time.Time{}, "task")
			if err != nil {
				t.Fatal(err)
			}
			var event string
			for _, e := range events {
				if e.Level == "error" {
					event = e.Message
				}
			}
			for _, detail := range []string{job.Log, event} {
				for _, want := range []string{"stage=" + tc.stage, "exit status 255", "Bad configuration option"} {
					if !strings.Contains(detail, want) {
						t.Errorf("missing %q in %q", want, detail)
					}
				}
				if strings.Contains(detail, privateDomain) || strings.Contains(detail, s.profile) || strings.Contains(detail, "cause=<nil>") {
					t.Errorf("unsafe or empty cause %q", detail)
				}
			}
		})
	}
}

func TestGuestCommandCauseRedactsStderrAndPreservesCancellation(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transport := errors.New("connection reset by 192.0.2.1")
	raw := "Authorization: Bearer private-credential\nFailed to reach internal.example\npassword=private-password\n-----BEGIN PRIVATE KEY-----\nprivate-key-material\n-----END PRIVATE KEY-----\n"
	// The retained stderr ends in the middle of a sensitive value.
	raw += strings.Repeat("Z", fileControlStderrLimit-len(raw))
	err := s.guestCommandCause(ctx, "guest-connection-snapshot", transport, raw)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, transport) {
		t.Fatalf("lost cancellation or SSH failure: %v", err)
	}
	for _, leak := range []string{"private-credential", "private-password", "private-key-material", "192.0.2.1", "internal.example", "ZZZ"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("diagnostics contain %q", leak)
		}
	}
	for _, want := range []string{"Failed to reach", "[stderr truncated]", "connection reset", "context canceled"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}
