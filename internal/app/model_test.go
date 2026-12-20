package app

import (
	"strings"
	"testing"

	"github.com/Gryt-chat/cli/internal/config"
	gruntime "github.com/Gryt-chat/cli/internal/runtime"
)

func TestEmptyDashboardExplainsNextAction(t *testing.T) {
	model := New(config.NewStore(t.TempDir()), &gruntime.Fake{}, "v0.1.0")
	view := model.viewDashboard()
	// Asserts the intent rather than the wording: an empty dashboard has to name the state
	// and the next keypress. Pinning the sentence failed on a copy change that improved it.
	if !containsAll(view, "No servers", "Press n") {
		t.Fatalf("empty dashboard lacks next action:\n%s", view)
	}
}

func TestWizardProducesValidatedProfile(t *testing.T) {
	w := newWizard(nil)
	w.fields[0].input.SetValue("My Server")
	profile, err := w.profile()
	if err != nil {
		t.Fatal(err)
	}
	// Not a fixed port: the wizard offers the first one nothing holds, which
	// on a machine running macOS AirPlay is not 5000.
	if profile.ID != "my-server" || profile.Security != config.SecurityBalanced {
		t.Fatalf("unexpected profile: %#v", profile)
	}
	if profile.Port < config.DefaultPort {
		t.Fatalf("port %d is below the starting point", profile.Port)
	}
}

func containsAll(value string, wants ...string) bool {
	for _, want := range wants {
		if !strings.Contains(value, want) {
			return false
		}
	}
	return true
}

// Server output can carry cursor moves, clears and title or clipboard escapes.
func TestLogsDropTerminalControls(t *testing.T) {
	raw := "a\x1b[31mred\x1b[m\x1b]0;title\x07b\x1b]52;c;eA==\x1b\\c\r\x1bé\u009b2Jd\te\nf\x08"
	if got := stripControls(raw); got != "aredbcéd\te\nf" {
		t.Fatalf("stripControls left controls in: %q", got)
	}
	m := New(config.NewStore(t.TempDir()), &gruntime.Fake{}, "v0.3.0")
	m.logs = "x\x1b[2Jy\x1b]52;c;eA==\x07z"
	if view := m.viewLogs(); strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b]52") {
		t.Fatalf("the logs view passed server escapes through: %q", view)
	}
}
