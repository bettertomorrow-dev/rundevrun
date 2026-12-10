// Tests cli auto register behavior.
package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUpDryRunPlansBeforeRegistration(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	stateDir := filepath.Join(base, "state")
	writeProject(t, project)
	t.Setenv("RDR_HOME", stateDir)
	t.Chdir(project)
	e, code := invoke(t, "up", "--dry-run", "--json")
	if code != 0 || e.Plan == nil {
		t.Fatalf("unregistered dry run: %d %+v", code, e)
	}
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run wrote state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "executed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run executed project code: %v", err)
	}
}

func TestUpWithoutSelectorListsServices(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	t.Setenv("RDR_HOME", stateDir)
	t.Chdir(base)
	if err := os.WriteFile("rundevrun.toml", []byte(`version = 1
[project]
name = "example"
[services.worker]
command = "sleep 60"
[services.api]
command = "sleep 60"
`), 0600); err != nil {
		t.Fatal(err)
	}

	e, code := invoke(t, "up", "--json")
	const want = "Which services would you like to start?\nChoose from api, worker, or pass all of these names to start them together."
	if code != 2 || len(e.Errors) != 1 || e.Errors[0].Code != "USAGE" || e.Errors[0].Message != want {
		t.Fatalf("up without a service: %d %+v", code, e)
	}
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("up without a service wrote state: %v", err)
	}
}
