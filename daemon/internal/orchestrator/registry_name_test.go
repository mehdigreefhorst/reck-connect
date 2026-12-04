package orchestrator

import "testing"

// A name is shown in the app, the Claude app and the reports; characters
// that reorder or hide text, or break lines, are refused.
func TestCleanName_RefusesInvisibleAndLineBreakingCharacters(t *testing.T) {
	for _, bad := range []string{
		"Re\u202Esearch", // right-to-left override
		"Re\u2066search", // left-to-right isolate
		"Re\u200Bsearch", // zero-width space
		"Re\u200Dsearch", // zero-width joiner
		"Re\uFEFFsearch", // zero-width no-break space
		"Re\u2028search", // line separator
		"Re\u2029search", // paragraph separator
		"Re\x1bsearch",   // control
	} {
		if _, err := cleanName(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, ok := range []string{"Research", "Équipe 2", "研究", "Ops – nightly"} {
		if _, err := cleanName(ok); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
	}
}
