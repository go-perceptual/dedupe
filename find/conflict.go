// When the best-ranked member must not be proposed.

package find

import (
	"fmt"
	"path/filepath"
)

// Undecided says that no member can be proposed for keeping: one member holds
// something (transparency, animation, frames, colour, sound, channels, a whole
// file) that the best-ranked one lacks or is not known to hold, or the
// best-ranked one holds what a member lacks and that member is clearly better
// on another measured criterion. Which is wanted cannot be told, so Files[0] is
// then only the first of a list, and Reason.Text says both sides.
func (g Group) Undecided() bool { return g.Reason.Code == ReasonUndecided }

// read is c.value, unknown for a file that could not be measured.
func (c criterion) read(p *Properties) (float64, bool) {
	if p == nil {
		return 0, false
	}
	return c.value(p)
}

// shownBy says whether p is KNOWN to have what c is about.
func (c criterion) shownBy(p *Properties) bool {
	if p == nil {
		return false
	}
	if c.has != nil {
		return c.has(p)
	}
	v, ok := c.value(p)
	return ok && v > 0
}

// knownForAll says whether c can rank this group.
func knownForAll(files []File, c criterion) bool {
	for _, f := range files {
		if _, ok := c.read(f.Properties); !ok {
			return false
		}
	}
	return true
}

// conflict returns both reasons why the first member, the best-ranked one, must
// not be proposed, or "" when it may be.
//
// ⛔ It reads every criterion, those that could not rank the group too: one
// unreadable member must not hide what is known about two others.
//
//   - what the first one has on a criterion is unknown, and a member is known to
//     have something there;
//   - a member holds what the first one lacks;
//   - a member is clearly better on a criterion that could not rank the group;
//   - the first one holds what a member lacks, and that member is CLEARLY better
//     on another criterion (see criterion.clear).
func conflict(files []File, criteria []criterion) string {
	kept := files[0].Properties
	if kept == nil {
		for i, m := range files[1:] {
			if m.Properties != nil {
				return fmt.Sprintf("%s could not be read, so that it holds what %s does cannot be told",
					nameOf(files, 0), nameOf(files, i+1))
			}
		}
		return ""
	}
	for _, f := range criteria {
		ranks := knownForAll(files, f)
		mine, known := f.read(kept)
		for i, m := range files[1:] {
			other := m.Properties
			theirs, measured := f.read(other)
			switch {
			case !known:
				// Of a plain quantity (a bitrate, a bit depth) there is nothing
				// to hold or lose: only a feature, or what can be clearly
				// better, counts here.
				if (f.feature || f.clear != nil) && f.shownBy(other) {
					return unreadFor(files, i+1, f, criteria)
				}
			// A partial value is a lower bound: it can show more, never less.
			case (measured || f.partial) && theirs > mine:
				if f.feature || !ranks && f.clear != nil && f.clear(other, kept) {
					return better(files, i+1, f, criteria)
				}
			case f.feature && measured:
				for _, c := range readForBoth(criteria, kept, m.Properties) {
					switch {
					case theirs < mine && c.clear != nil && c.clear(m.Properties, kept):
						return bothSides(files, 0, i+1, f, c)
					}
				}
			}
		}
	}
	return ""
}

// readForBoth is the criteria known for both a and b.
func readForBoth(criteria []criterion, a, b *Properties) []criterion {
	var out []criterion
	for _, c := range criteria {
		_, aRead := c.read(a)
		_, bRead := c.read(b)
		if aRead && bRead {
			out = append(out, c)
		}
	}
	return out
}

// rankable is the criteria that can rank this group.
func rankable(files []File, criteria []criterion) []criterion {
	var out []criterion
	for _, c := range criteria {
		if knownForAll(files, c) {
			out = append(out, c)
		}
	}
	return out
}

// nameOf is the base name of files[i], or its path when another shares it.
func nameOf(files []File, i int) string {
	base := filepath.Base(files[i].Path)
	for k, f := range files {
		if k != i && filepath.Base(f.Path) == base {
			return files[i].Path
		}
	}
	return base
}

// bothSides says that files[holder] has the better feature and files[other] is
// better on against.
func bothSides(files []File, holder, other int, feature, against criterion) string {
	h, o := files[holder].Properties, files[other].Properties
	return fmt.Sprintf("%s has the better %s (%s), %s is better on %s (%s)",
		nameOf(files, holder), feature.name, feature.text(h, o),
		nameOf(files, other), against.name, against.text(o, h))
}

// better says that files[i] does better than the first on c, and on what the
// first came first, if on anything.
func better(files []File, i int, c criterion, criteria []criterion) string {
	for _, d := range rankable(files, criteria) {
		a, _ := d.read(files[0].Properties)
		b, _ := d.read(files[i].Properties)
		if a > b {
			return bothSides(files, i, 0, c, d)
		}
	}
	return fmt.Sprintf("%s has the better %s (%s), and %s came first only because %s could not be compared for every file",
		nameOf(files, i), c.name, c.text(files[i].Properties, files[0].Properties), nameOf(files, 0), c.name)
}

// unreadFor says that c is unknown for the first member and known for files[i],
// and on what the first member came first, if on anything.
func unreadFor(files []File, i int, c criterion, criteria []criterion) string {
	text := fmt.Sprintf("%s is known to have %s, which could not be established for %s",
		nameOf(files, i), c.name, nameOf(files, 0))
	for _, d := range rankable(files, criteria) {
		a, _ := d.read(files[0].Properties)
		b, _ := d.read(files[i].Properties)
		if a > b {
			return text + fmt.Sprintf("; %s is better on %s (%s)",
				nameOf(files, 0), d.name, d.text(files[0].Properties, files[i].Properties))
		}
	}
	return text
}

// clearlyOver is a criterion.clear for one where any difference of value is
// clear: lossless against lossy, full length against not.
func clearlyOver(value func(*Properties) (float64, bool)) func(a, b *Properties) bool {
	return func(a, b *Properties) bool {
		va, _ := value(a)
		vb, _ := value(b)
		return va > vb
	}
}

// twice is a criterion.clear for a quantity: at least double, so that the other
// copy has at most half of it.
func twice(quantity func(*Properties) float64) func(a, b *Properties) bool {
	return func(a, b *Properties) bool { return quantity(a) >= 2*quantity(b) }
}
