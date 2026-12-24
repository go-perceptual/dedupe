// When the best-ranked member must not be proposed.

package find

// Undecided says that no member can be proposed for keeping: one member holds
// something (transparency, animation, colour, sound, channels) that another one
// lacks, and the one that lacks it is better on another measured criterion.
// Which is wanted cannot be told, so Files[0] is then only the first of a list,
// and Reason.Text says both sides.
func (g Group) Undecided() bool { return g.Reason.Code == ReasonUndecided }

// conflict returns both reasons why the first member, the best-ranked one, must
// not be proposed, or "" when it may be. Holding a feature proves a copy better
// only when nothing points the other way:
//
//   - a member holds what the first one lacks: the first one ranked above it on
//     an earlier criterion, and the two cannot be weighed;
//   - the first one holds what a member lacks, and that member is CLEARLY better
//     on another criterion (see criterion.clear).
//
// ⛔ Only usable criteria are read, as for the ranking. Members tied on all of
// them have equal values, so the answer does not depend on their order.
func conflict(files []File, usable []criterion) string {
	kept := files[0].Properties
	say := func(feature, against criterion, holder, other *Properties) string {
		return "undecided: one file has the better " + feature.name + " (" + feature.text(holder, other) +
			"), another is better on " + against.name + " (" + against.text(other, holder) + ")"
	}
	for _, f := range usable {
		if !f.feature {
			continue
		}
		mine, _ := f.value(kept)
		for _, m := range files[1:] {
			theirs, _ := f.value(m.Properties)
			for _, c := range usable {
				switch {
				case theirs > mine:
					a, _ := c.value(kept)
					b, _ := c.value(m.Properties)
					if a > b {
						return say(f, c, m.Properties, kept)
					}
				case theirs < mine && c.clear != nil && c.clear(m.Properties, kept):
					return say(f, c, kept, m.Properties)
				}
			}
		}
	}
	return ""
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
