package recovery

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestPromptStatesClassActionsTargetsAndSchema(t *testing.T) {
	p := Effective(Settings{Mode: Auto, Classes: map[Class]Stated{Merge: {Actions: Allowlist{Set: true, Actions: []Action{Wait, Probe}}}}})
	b := bundle(Merge, p)
	got := Prompt(b)
	for _, want := range []string{
		"class merge (cause: quiet)",
		"Choose exactly one action from: wait, probe, escalate.",
		"copied exactly: item:t7, host:devbox.",
		`in "probe": pr-checks, host-status;`,
		"at most 30,",
		`"untrusted"`,
		Schema(b),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "wake") || strings.Contains(got, "%!") {
		t.Errorf("prompt offers a removed action or misformats:\n%s", got)
	}
	b.Probes, b.Targets = nil, nil
	if got := Prompt(b); !strings.Contains(got, "copied exactly: (none).") || !strings.Contains(got, `"probe": (none);`) {
		t.Errorf("empty lists:\n%s", got)
	}
}

func TestSchemaRequiresEveryFieldAndListsOnlyTheBundlesChoices(t *testing.T) {
	var schema struct {
		Type       string   `json:"type"`
		Additional bool     `json:"additionalProperties"`
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(Schema(bundle(Server, auto()))), &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Type != "object" || schema.Additional || !slices.Equal(schema.Required, answerFields) || len(schema.Properties) != len(answerFields) {
		t.Fatalf("schema %+v", schema)
	}
	props := schema.Properties
	if !slices.Equal(props["action"].Enum, []string{"wait", "probe", "start-service", "escalate"}) ||
		!slices.Equal(props["target"].Enum, []string{"item:t7", "host:devbox"}) ||
		!slices.Equal(props["probe"].Enum, []string{"", "service-status"}) || props["next_check_minutes"].Type != "integer" {
		t.Fatalf("properties %+v", props)
	}
	if PromptVersion == "" {
		t.Fatal("no prompt version")
	}
}

func TestProbesAndTargetKinds(t *testing.T) {
	for _, c := range Classes {
		probes := Probes(c)
		if len(probes) == 0 {
			t.Errorf("%s lists no probe", c)
		}
		for _, p := range probes {
			if ProbeKind(p) == "" {
				t.Errorf("%s: probe %s reads no kind", c, p)
			}
		}
	}
	if ProbeKind("gh api") != "" || !ActsOn(Wait, HostTarget) || !ActsOn(Wake, ItemTarget) || ActsOn(Wake, HostTarget) || ActsOn(Evacuate, ItemTarget) {
		t.Error("kinds")
	}
	// A resume acts on an item, or on a host for every item its incident holds there.
	if !ActsOn(Resume, ItemTarget) || !ActsOn(Resume, HostTarget) || ActsOn(Hold, HostTarget) {
		t.Error("a resume's kinds")
	}
	if got := bundle(Merge, auto()).Refs(); !got["incident:i1"] || !got["session:t7"] || got[""] {
		t.Errorf("refs %v", got)
	}
}
