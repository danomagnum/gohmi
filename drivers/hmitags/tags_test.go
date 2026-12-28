package hmitags

import "testing"

func TestTagStore(t *testing.T) {
	old := NewTagStore(TagConfig{DriverName: "a", Tags: map[string]any{"start": 5.0}})
	if val, err := old.Read("start"); err != nil || val != 5.0 {
		t.Errorf("configured tag: got %v, %v", val, err)
	}
	if err := old.Write("start", "6"); err != nil {
		t.Error(err)
	}
	old.Write("other", "7")
	config := old.Config().(*TagConfig)
	if len(config.Tags) != 1 || config.Tags["start"] != 5.0 {
		t.Errorf("values written later should not get into the config: %v", config.Tags)
	}
	renamed := NewTagStore(TagConfig{DriverName: "b", Tags: config.Tags})
	renamed.TakeOver(old)
	for tag, want := range map[string]any{"start": "6", "other": "7"} {
		if val, _ := renamed.Read(tag); val != want {
			t.Errorf("%s: got %v, expected %v", tag, val, want)
		}
	}
}
