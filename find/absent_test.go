package find

import "testing"

// This file sorts first on purpose: without their refusal these calls crash, and
// so would later tests, before any assertion said what the refusal is for.
func TestACriterionKnowsNothingAboutAFileThatCouldNotBeRead(t *testing.T) {
	c := imageCriterion(t, "frame count")
	// A crash is turned into a failure, each call on its own.
	survive := func(name string, call func()) {
		defer func() {
			if p := recover(); p != nil {
				t.Errorf("%s: panic: %v", name, p)
			}
		}()
		call()
	}
	survive("read(nil)", func() {
		if v, ok := c.read(nil); v != 0 || ok {
			t.Errorf("read(nil) = %v, %v, want 0, false", v, ok)
		}
	})
	survive("shownBy(nil)", func() {
		if c.shownBy(nil) {
			t.Error("shownBy(nil) = true")
		}
	})
}
