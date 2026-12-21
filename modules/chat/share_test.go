package chat

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// near reports whether a is b to six places: the share's numbers are
// checked against a reference script that computes them apart.
func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func defaultPace(t *testing.T) pace {
	t.Helper()
	p, err := paceOf(nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The normal pause is the 95th percentile of the last gaps on a log scale,
// by Huber's proposal 2: gaps all alike still leave room past them, one long
// silence among them does not make every pause normal, and it is never
// longer than pauseMax. Under ten gaps, it is pauseFallback.
func TestNormalPause(t *testing.T) {
	t.Parallel()
	secs := func(ss ...float64) []time.Duration {
		out := make([]time.Duration, len(ss))
		for i, s := range ss {
			out[i] = time.Duration(s * float64(time.Second))
		}
		return out
	}
	short := []float64{2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	for _, c := range []struct {
		name     string
		gaps     []time.Duration
		pauseMax time.Duration
		want     float64 // seconds
	}{
		{"few", secs(5, 5, 5), 30 * time.Minute, 600},
		{"few, capped", secs(5, 5, 5), 5 * time.Minute, 300},
		{"alike", secs(5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5), 30 * time.Minute, 8.189950979},
		{"short", secs(append(short, 6)...), 30 * time.Minute, 14.016545445},
		{"short and four hours", secs(append(short, 4*3600)...), 30 * time.Minute, 15.581707283},
		{"hours", secs(7200, 7200, 7200, 7200, 7200, 7200, 7200, 7200, 7200, 7200, 7200, 7200), 30 * time.Minute, 1800},
	} {
		if got := normalPause(c.gaps, c.pauseMax).Seconds(); math.Abs(got-c.want) > 1e-6 {
			t.Errorf("%s: normal pause %.9fs, want %.9fs", c.name, got, c.want)
		}
	}
}

// alternate is who sends the i-th of a run of member messages taking turns.
func alternate(i int) string { return []string{"user:Alice", "user:Bob"}[i%2] }

// The clock moves one step per member message, and past the normal pause
// one per minute of silence, up to the moment asked about; the agent's own
// lines do not move it.
func TestClock(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var lines []line
	at := start
	members := 0
	member := func(d time.Duration) {
		at = at.Add(d)
		lines = append(lines, line{At: at, ActorID: alternate(members)})
		members++
	}
	member(0)
	lines = append(lines, line{At: at.Add(time.Second), Outgoing: true}) // the agent: no step
	for range 10 {
		member(5 * time.Second)
	}
	member(time.Hour)
	steps := clock(lines, at.Add(2*time.Minute), defaultPace(t))
	want := []float64{0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	for i, w := range want {
		if steps[i] != w {
			t.Fatalf("steps %v, want %v first", steps, want)
		}
	}
	// Ten gaps of 5s make the normal pause 8.19s: the hour moves the clock
	// on by 1 + (3600 - 8.19)/60; two minutes more, by (120 - 8.53)/60.
	hour := 10 + 60.863500817
	if !near(steps[12], hour) || !near(steps[13], hour+1.857880447) {
		t.Fatalf("steps %v", steps[11:])
	}
}

// The normal pause is read from the last 20 gaps only: ten hourly messages
// before twenty sent 5s apart do not make two minutes of silence normal.
func TestClockReadsTheLastGaps(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	lines := []line{{At: at, ActorID: alternate(0)}}
	for range 10 {
		at = at.Add(time.Hour)
		lines = append(lines, line{At: at, ActorID: alternate(len(lines))})
	}
	for range 20 {
		at = at.Add(5 * time.Second)
		lines = append(lines, line{At: at, ActorID: alternate(len(lines))})
	}
	steps := clock(lines, at.Add(2*time.Minute), defaultPace(t))
	// The last 20 gaps are all 5s, a normal pause of 8.19s (TestNormalPause's
	// "alike"): the two minutes move the clock on by (120 - 8.19)/60.
	if got := steps[len(lines)] - steps[len(lines)-1]; !near(got, (120-8.189950979)/60) {
		t.Fatalf("the two minutes moved the clock on by %v", got)
	}
}

// The normal pause is read from turn gaps only: a member sending ten
// messages a second apart is typing, not the chat pausing, and leaves the
// normal pause of twelve turns 30s apart as it was.
func TestClockSkipsAMembersOwnRun(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	lines := []line{{At: at, ActorID: alternate(0)}}
	for range 12 {
		at = at.Add(30 * time.Second)
		lines = append(lines, line{At: at, ActorID: alternate(len(lines))})
	}
	for range 10 {
		at = at.Add(time.Second)
		lines = append(lines, line{At: at, ActorID: "user:Carol"})
	}
	steps := clock(lines, at.Add(2*time.Minute), defaultPace(t))
	// Twelve turn gaps of 30s and the 1s before Carol's first message: the
	// normal pause is 47.51s. Her nine gaps among her own messages are not
	// read: with them, the last 20 gaps would be ten of 30s and ten of 1s,
	// and the normal pause 151.41s.
	pause := normalPause(append(slices.Repeat([]time.Duration{30 * time.Second}, 12), time.Second), defaultPace(t).pauseMax)
	if !near(pause.Seconds(), 47.514854177) {
		t.Fatalf("normal pause %v", pause)
	}
	if got := steps[len(lines)] - steps[len(lines)-1]; !near(got, (120-pause.Seconds())/60) {
		t.Fatalf("the two minutes moved the clock on by %v", got)
	}
}

// The effective number of people counts those who talk alike in full and
// one who said a word barely; the typical member's count is not dragged by
// one member flooding the chat, as a mean would be.
func TestShareOver(t *testing.T) {
	t.Parallel()
	p := defaultPace(t)
	counts := func(as ...float64) map[string]float64 {
		m := map[string]float64{}
		for i, a := range as {
			m[string(rune('A'+i))] = a
		}
		return m
	}
	for _, c := range []struct {
		name            string
		members         map[string]float64
		people, typical float64
	}{
		{"alike", counts(3, 3, 3), 3, 3},
		{"a passer-by", counts(5, 5, 5, 5, 0.3), 4.117194525, 4.97478125},
		{"one floods", counts(30, 5, 5, 4, 3), 2.265641026, 4.74852425}, // the mean is 9.4
		// After a silence, one who just spoke and four faded: the Huber
		// estimate is 0.63 (scale 0.5, none past 1.345 of it), and the
		// typical member counts as one message.
		{"faded", counts(1, 0.4, 0.4, 0.4, 0.4), 4.12195122, 1},
		{"nobody", counts(), 1, 1},
	} {
		s := shareOver(2, c.members, p)
		if !near(s.People, c.people) || !near(s.Typical, c.typical) || !near(s.Ratio, 2/c.typical) || !near(s.Allowed, p.allowed(c.people)) {
			t.Errorf("%s: %+v, want people %v, typical %v", c.name, s, c.people, c.typical)
		}
	}
}

// The allowance runs from alone with one person talking towards crowd,
// two thirds of the way with growth more people.
func TestAllowed(t *testing.T) {
	t.Parallel()
	p := defaultPace(t)
	for _, c := range []struct{ people, want float64 }{
		{0.5, 0.5}, {1, 0.5}, {2, 0.582252168}, {5, 0.775428538}, {9, 1.2 - 0.7/math.E}, {100, 1.199997044},
	} {
		if got := p.allowed(c.people); !near(got, c.want) {
			t.Errorf("allowed(%v) = %v, want %v", c.people, got, c.want)
		}
	}
}

func TestPaceOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		c    PaceConfig
		want string
	}{
		{"crowd under alone", PaceConfig{Alone: 2, Crowd: 1}, "crowd (1) is less than alone (2)"},
		{"alone over the default crowd", PaceConfig{Alone: 2}, "crowd (1.2) is less than alone (2)"},
		{"negative growth", PaceConfig{Growth: -1}, "growth must be positive"},
		{"negative silence", PaceConfig{Silence: -1}, "silence must be positive"},
		{"memory under one", PaceConfig{Memory: 0.5}, "memory must be at least 1"},
		{"negative step", PaceConfig{Step: -0.1}, "step must not be negative"},
	} {
		if _, err := paceOf(&c.c); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	p := defaultPace(t)
	if p.memory != 50 || p.silence != time.Minute || p.pauseMax != 30*time.Minute || p.alone != 0.5 || p.crowd != 1.2 || p.growth != 8 || p.step != 0.3 {
		t.Fatalf("defaults %+v", p)
	}
}

// The share reads 8 × memory of the chat's last messages, so that those it
// leaves out count less than 1/256 however long the memory.
func TestPaceLines(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		memory float64
		want   int
	}{{0, 400}, {200, 1600}, {1.1, 9}} {
		p, err := paceOf(&PaceConfig{Memory: c.memory})
		if err != nil {
			t.Fatal(err)
		}
		if got := p.lines(); got != c.want {
			t.Errorf("memory %v: %d lines, want %d", c.memory, got, c.want)
		}
	}
}
