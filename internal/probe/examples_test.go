package probe

import (
	"strings"
	"testing"

	"github.com/b2pacific/rulebreaker/examples"
)

// Each example has a planted loophole, and the rest of it is sound.
func TestExamples(t *testing.T) {
	o := options(t)
	for name, want := range map[string][]string{
		"login":    {"problem promise patient_guessing: This promise can be broken with"},
		"sensors":  {"problem promise cooked: This promise can be broken with"},
		"payments": {"problem promise unseen: This promise can be broken with 2 events", "info most daily_exposure: The most is 100000. Nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src, err := examples.Files.ReadFile(name + ".rules")
			if err != nil {
				t.Fatal(err)
			}
			rs, err := Check(t.Context(), load(t, string(src)), o)
			if err != nil {
				t.Fatal(err)
			}
			text := show(rs)
			t.Log("\n" + text)
			for _, w := range want {
				if !strings.Contains(text, w) {
					t.Errorf("missing: %s", w)
				}
			}
			if strings.Contains(text, "warning rule") || strings.Contains(text, "skipped") {
				t.Error("an example has a useless rule")
			}
		})
	}
}
