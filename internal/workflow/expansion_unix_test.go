//go:build unix

package workflow

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestFreezeAndRestoreExpansion(t *testing.T) {
	source := referencesDefinition()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "work.md"), []byte("{{ previous.work.outputs.report.content }}"), 0600); err != nil {
		t.Fatal(err)
	}
	source.Steps[1].Prompt, source.Steps[1].PromptFile = "", "work.md"
	if _, err := Freeze(source, dir, nil); !errors.Is(err, ErrLoopsUnavailable) {
		t.Fatalf("unexpanded: %v", err)
	}
	out := expand(t, source)
	frozen, err := Freeze(out, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Three rounds share the one prompt of their source step.
	if !slices.Equal(slices.Collect(maps.Keys(frozen.Prompts)), []string{"work"}) || frozen.Expansion == nil {
		t.Fatalf("frozen: %+v", frozen)
	}
	data, err := json.Marshal(frozen)
	if err != nil {
		t.Fatal(err)
	}
	var stored Frozen
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(source, stored)
	if err != nil || !reflect.DeepEqual(restored.Steps, out.Steps) || !slices.Equal(restored.Origins(), out.Origins()) {
		t.Fatalf("restore: %v", err)
	}

	changed := source
	changed.Steps = slices.Clone(source.Steps)
	changed.Steps[0].Args = []string{"other"}
	fewer := source
	fewer.Loops = []Loop{source.Loops[0]}
	fewer.Loops[0].MaxRounds = 2
	invalid := source
	invalid.Name = ""
	plain := source
	plain.Loops = nil
	tamper := func(change func(*Expansion)) *Expansion {
		x := *stored.Expansion
		x.Origins = slices.Clone(x.Origins)
		change(&x)
		return &x
	}
	for name, tc := range map[string]struct {
		d      Definition
		stored *Expansion
	}{
		"no expansion":        {source, nil},
		"expansion only":      {plain, stored.Expansion},
		"changed step":        {changed, stored.Expansion},
		"other round count":   {fewer, stored.Expansion},
		"invalid definition":  {invalid, stored.Expansion},
		"version":             {source, tamper(func(x *Expansion) { x.Version++ })},
		"digest":              {source, tamper(func(x *Expansion) { x.Digest[0]++ })},
		"origin step":         {source, tamper(func(x *Expansion) { x.Origins[0].ID = "absent" })},
		"origin loop":         {source, tamper(func(x *Expansion) { x.Origins[1].Loop = "absent" })},
		"origin round":        {source, tamper(func(x *Expansion) { x.Origins[1].Round = 1 << 30 })},
		"origin generated":    {source, tamper(func(x *Expansion) { x.Origins[1].Generated = -1 })},
		"missing origin":      {source, tamper(func(x *Expansion) { x.Origins = x.Origins[1:] })},
		"no origins":          {source, tamper(func(x *Expansion) { x.Origins = nil })},
		"additional origins":  {source, tamper(func(x *Expansion) { x.Origins = append(x.Origins, x.Origins...) })},
		"empty stored record": {source, &Expansion{}},
	} {
		if _, err := Restore(tc.d, Frozen{Expansion: tc.stored}); !errors.Is(err, ErrExpansionMismatch) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLimitRecord(t *testing.T) {
	d := expand(t, sequenceDefinition())
	until, verdicts, ok := d.LimitRecord("one-limit")
	if !ok || until.Output != "verdict" || !slices.Equal(verdicts, []string{"alpha", "alpha-r2", "alpha-r3"}) {
		t.Fatalf("limit: %v %v", verdicts, ok)
	}
	for _, step := range d.Steps {
		_, _, ok := d.LimitRecord(step.ID)
		if ok != step.Type.LoopLimit() {
			t.Fatalf("%s: %v", step.ID, ok)
		}
	}
	if _, _, ok := sequenceDefinition().LimitRecord("one-limit"); ok {
		t.Fatal("unexpanded definition has a limit record")
	}
}
