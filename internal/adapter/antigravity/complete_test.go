package antigravity

import (
	"context"
	"slices"
	"testing"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestCompletePromptSlashListsBuiltins(t *testing.T) {
	items, err := agAdapter{}.CompletePrompt(context.Background(), session.Session{}, "/")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, it := range items {
		names = append(names, it.Name)
		if it.Description == "" {
			t.Errorf("item %+v: want a description", it)
		}
	}
	for _, want := range []string{"clear", "new", "compact", "exit", "model", "resume", "rewind"} {
		if !slices.Contains(names, want) {
			t.Errorf("names = %v; missing %q", names, want)
		}
	}
	slices.Sort(names)
	if dup := slices.Compact(slices.Clone(names)); len(dup) != len(names) {
		t.Errorf("names has duplicates: %v", names)
	}
}

func TestCompletePromptOtherTriggerIsEmpty(t *testing.T) {
	items, err := agAdapter{}.CompletePrompt(context.Background(), session.Session{}, "@")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v; want none", items, err)
	}
}
