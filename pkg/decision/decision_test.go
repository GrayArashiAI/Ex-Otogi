package decision

import (
	"math"
	"testing"
)

// A score's answer is how likely the state is past the first level,
// whatever the levels above it; probabilities that do not add up to 1 are
// taken in proportion. Anything but a probability for each level and no
// other leaves the question unanswered.
func TestScore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		p      map[string]float64
		levels int
		want   float64
		ok     bool
	}{
		{map[string]float64{"0": 0.25, "1": 0.25, "2": 0.5}, 3, 0.75, true},
		{map[string]float64{"0": 0.05, "1": 0.9, "2": 0.05}, 3, 0.95, true},
		{map[string]float64{"0": 0.05, "1": 0.05, "2": 0.9}, 3, 0.95, true},
		{map[string]float64{"0": 1, "1": 0}, 2, 0, true},
		{map[string]float64{"0": 0, "1": 1}, 2, 1, true},
		{map[string]float64{"0": 0.2, "1": 0.2, "2": 0.4}, 3, 0.75, true},
		{map[string]float64{"0": 0.5, "1": 0.5}, 3, 0, false},             // a level missing
		{map[string]float64{"0": 0.5, "2": 0.5}, 2, 0, false},             // a level not asked
		{map[string]float64{"0": 0.5, "1": 0.25, "2": 0.25}, 2, 0, false}, // one too many
		{map[string]float64{"0": 0.5, "1": 0.25, "x": 0.25}, 2, 0, false}, // not a level
		{map[string]float64{"0": 0.5, "01": 0.5}, 2, 0, false},            // not as numbered
		{map[string]float64{"0": 1.5, "1": 0.5}, 2, 0, false},             // above 1
		{map[string]float64{"0": 0.5, "1": -0.5}, 2, 0, false},            // below 0
		{map[string]float64{"0": math.NaN(), "1": 0.5}, 2, 0, false},      // not a number
		{map[string]float64{"0": 0, "1": 0}, 2, 0, false},                 // nothing
		{map[string]float64{}, 2, 0, false},
		{nil, 2, 0, false},
	} {
		if got, ok := Score(c.p, c.levels); ok != c.ok || math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Score(%v, %d) = %v, %v, want %v, %v", c.p, c.levels, got, ok, c.want, c.ok)
		}
	}
}
