package config

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestJoinPathEntries(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		want    string
	}{
		{"unset first entry is dropped", []string{"", "/bin:/usr/bin"}, "/bin:/usr/bin"},
		{"set first entry is kept first", []string{"/opt/az/bin", "/bin:/usr/bin"}, "/opt/az/bin:/bin:/usr/bin"},
		{"empty entries inside a list are dropped", []string{"/a::/b:", "/bin"}, "/a:/b:/bin"},
		{"nothing set", []string{"", ""}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := joinPathEntries(":", tc.entries...); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func cmdEnv(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true // the last one wins, as in the child
		}
	}
	return val, found
}

func TestNewAzureCLICommand_PathAndDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("covers the unix command")
	}
	for _, azureCLIPath := range []string{"", "/opt/az/bin"} {
		t.Run("AzureCLIPath="+azureCLIPath, func(t *testing.T) {
			t.Setenv("AzureCLIPath", azureCLIPath)

			cmd, err := newAzureCLICommand(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			path, ok := cmdEnv(cmd.Env, "PATH")
			if !ok {
				t.Fatal("the command has no PATH")
			}
			for _, entry := range strings.Split(path, ":") {
				if entry == "" || !filepath.IsAbs(entry) {
					t.Fatalf("PATH %q has an empty or relative entry %q", path, entry)
				}
			}
			if cmd.Dir != "/bin" {
				t.Fatalf("Dir = %q, want /bin", cmd.Dir)
			}
		})
	}
}

// With an executable named bash in the working directory, the az entry script's
// "#!/usr/bin/env bash" must still run the system bash, not ./bash.
func TestGetSubscriptionIDFromCLINew_IgnoresProgramsInWorkingDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("covers the unix az entry script")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("no /usr/bin/env")
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("no /bin/bash")
	}

	evil := t.TempDir()
	marker := filepath.Join(evil, "ran")
	if err := os.WriteFile(filepath.Join(evil, "bash"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// a stand-in az, found through the plugin's own PATH, that needs bash by name like the real one
	bin := t.TempDir()
	az := "#!/usr/bin/env bash\necho '{\"id\": \"11111111-2222-3333-4444-555555555555\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "az"), []byte(az), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", bin)
	t.Setenv("AzureCLIPath", "")
	t.Chdir(evil)

	got, err := getSubscriptionIDFromCLINew()
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the program in the working directory ran")
	}
	if err != nil {
		t.Fatal(err)
	}
	if got != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("subscription id = %q", got)
	}
}

// az runs python as a child; a hung child must not outlive the timeout.
func TestGetSubscriptionIDFromCLINew_TimesOutWithHungChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("covers the unix az entry script")
	}
	if _, err := os.Stat("/bin/sleep"); err != nil {
		t.Skip("no /bin/sleep")
	}

	bin := t.TempDir()
	// the child is not exec'd, so it outlives the killed script and keeps the output pipe open
	az := "#!/bin/sh\n/bin/sleep 15\necho '{\"id\": \"x\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "az"), []byte(az), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("AzureCLIPath", "")

	oldTimeout, oldDelay := azureCLITimeout, azureCLIWaitDelay
	azureCLITimeout, azureCLIWaitDelay = 500*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { azureCLITimeout, azureCLIWaitDelay = oldTimeout, oldDelay })

	start := time.Now()
	_, err := getSubscriptionIDFromCLINew()
	if err == nil {
		t.Fatal("expected an error from the timed-out Azure CLI")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("returned after %s, long after the %s timeout", elapsed, azureCLITimeout)
	}
}
