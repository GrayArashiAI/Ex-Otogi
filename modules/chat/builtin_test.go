package chat

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/TundraWork/Ex-Otogi/pkg/llm"
	"github.com/TundraWork/Ex-Otogi/pkg/otogi"
)

// runsOnly runs the built-in tools it is given and no others.
type runsOnly struct {
	*provider
	names []string
}

func (r runsOnly) RunsBuiltin(name string) bool { return slices.Contains(r.names, name) }

// A built-in tool must be run by the agent's provider, or answered by search.
func TestBuiltinsMustBeRun(t *testing.T) {
	t.Parallel()
	none, all := &provider{runsNone: true}, &provider{}
	webOnly := runsOnly{&provider{}, []string{llm.BuiltinWebSearch}}
	cases := []struct {
		name     string
		provider llm.Provider
		step     llm.Provider
		tools    []string
		search   bool
		path     string // the refusal's path; empty for none
		reason   string
	}{
		{name: "provider runs none", provider: none, tools: []string{"web_search"}, path: "profiles[0].tools", reason: "does not run it; list it in the provider's server_tools if the service runs it, or set search to have other models answer it"},
		{name: "provider runs it", provider: all, tools: []string{"web_search"}},
		{name: "search answers it", provider: none, step: all, tools: []string{"web_search"}, search: true},
		{name: "step runs none", provider: none, step: none, tools: []string{"web_search"}, search: true, path: "profiles[0].search.steps[0].provider", reason: "does not run web_search"},
		{name: "step runs the wrong one", provider: none, step: webOnly, tools: []string{"url_context"}, search: true, path: "profiles[0].search.steps[0].provider", reason: "does not run url_context"},
		{name: "step runs the right one", provider: none, step: webOnly, tools: []string{"web_search"}, search: true},
		{name: "code execution not run", provider: none, step: all, tools: []string{"web_search", "code_execution"}, search: true, path: "profiles[0].tools", reason: "code_execution: provider"},
		{name: "code execution run", provider: all, step: all, tools: []string{"web_search", "code_execution"}, search: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pc := ProfileConfig{Name: "luna", Keywords: []string{"luna"}, Provider: "main", Model: "m", Tools: c.tools}
			if c.search {
				pc.Search = &SearchConfig{Steps: []SearchStep{{Provider: "step", Model: "m"}}}
			}
			_, err := New(Config{Profiles: []ProfileConfig{pc}}, func(name string) (llm.Provider, error) {
				if name == "step" {
					return c.step, nil
				}
				return c.provider, nil
			}, nil)
			if c.path == "" {
				if err != nil {
					t.Fatalf("err %v, want none", err)
				}
				return
			}
			var se *otogi.SettingError
			if !errors.As(err, &se) || se.Path != c.path || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("err %v, want a refusal at %s with %q", err, c.path, c.reason)
			}
		})
	}
}
