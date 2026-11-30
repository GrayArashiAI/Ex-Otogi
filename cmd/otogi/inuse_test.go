package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/TundraWork/Ex-Otogi/internal/adapter/management"
	"github.com/TundraWork/Ex-Otogi/internal/adapter/modulestore"
	"github.com/TundraWork/Ex-Otogi/internal/kernel"
	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// Turning off a module others use is refused, saying who uses it, and
// changes nothing.
func TestTurningOffAModuleOthersUseIsRefused(t *testing.T) {
	ctx := context.Background()
	s, _, _ := notStartedHarness(t,
		modulestore.SettingsRevision{Module: "failing", Revision: 1, Enabled: true, Settings: json.RawMessage(`{"fail": false}`)},
		modulestore.SettingsRevision{Module: "dependent", Revision: 1, Enabled: true, Settings: json.RawMessage(`{}`)},
	)
	off := false
	_, err := s.save(ctx, "failing", 1, &off, nil, "Tundra")
	if !errors.Is(err, management.ErrInUse) || !strings.Contains(err.Error(), "dependent uses its service failing.service") {
		t.Fatalf("turning off a module dependent uses: %v", err)
	}
	if r, err := s.current(ctx, "failing"); err != nil || r.Revision != 1 || !r.Enabled {
		t.Fatalf("failing's settings after the refusal: %+v, %v", r, err)
	}
	if got := running(s); !slices.Equal(got, []otogi.ModuleID{"dependent", "failing"}) {
		t.Fatalf("running after the refusal %v", got)
	}
}

// The refusal says what to change: a module's tools are taken out of the
// tools of the module giving them to agents.
func TestInUseNamesTheTools(t *testing.T) {
	tools := kernel.Hold{Holder: "chat", Service: llm.ToolsService("bilibili"), Provider: "bilibili"}
	err := inUse("bilibili", &kernel.HeldError{Holds: []kernel.Hold{tools}})
	if want := "turn bilibili off: chat gives its agents its tools, so take bilibili out of chat's tools first"; !errors.Is(err, management.ErrInUse) || err.Error() != want+": in use" {
		t.Fatalf("got %v, want %q", err, want)
	}
	other := kernel.Hold{Holder: "summary", Service: "bilibili.videos", Provider: "bilibili"}
	err = inUse("bilibili", &kernel.HeldError{Holds: []kernel.Hold{tools, other}})
	want := "turn bilibili off: chat gives its agents its tools, so take bilibili out of chat's tools first; " +
		"summary uses its service bilibili.videos, so change summary's settings to no longer need it first: in use"
	if err.Error() != want {
		t.Fatalf("two holders:\n got %v\nwant %s", err, want)
	}
}
