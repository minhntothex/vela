package workflow

import (
	"errors"
	"slices"
	"strconv"
)

// loopLimit is the type of the record that a run pauses on when no round ended
// its loop. Only Expand makes it. It is untyped so that the generated client
// enum does not offer it as a step type.
const loopLimit = "loop_limit"

// Origin says where a step of an expanded definition came from.
type Origin struct {
	ID       string
	SourceID string // ID in the reviewed definition; empty for a limit record.
	Loop     string // Loop ID; empty outside loops.
	Round    int    // 0 outside loops and for a limit record.
	// Generated counts the leading When entries that Expand added. The rest
	// are the user's.
	Generated int
	Limit     bool
}

type expansion struct {
	source  Definition
	origins []Origin
}

// Expand turns each loop into its rounds followed by a limit record. It is pure
// and deterministic, so a stored run is rebuilt from the reviewed definition and
// checked by comparing Origins. A definition without loops comes back as is.
//
// Round 1 keeps the source IDs. Text and user conditions keep their source
// references, and Producer maps them to a round when they are read. Only this
// function makes an expanded definition: the expansion is not serialized, and
// Validate refuses a copy that lost it.
func Expand(d Definition) (Definition, error) {
	if d.expanded != nil || d.testSource != nil {
		return Definition{}, errors.New("definition is already expanded")
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	if len(d.Loops) == 0 {
		return d, nil
	}
	x := &expansion{source: d}
	out := d
	out.Steps, out.expanded = nil, x
	add := func(step Step, origin Origin) {
		origin.ID = step.ID
		out.Steps = append(out.Steps, step)
		x.origins = append(x.origins, origin)
	}
	for i := 0; i < len(d.Steps); i++ {
		n := slices.IndexFunc(d.Loops, func(l Loop) bool { return l.First == d.Steps[i].ID })
		if n < 0 {
			add(d.Steps[i], Origin{SourceID: d.Steps[i].ID})
			continue
		}
		loop := d.Loops[n]
		last := i + slices.IndexFunc(d.Steps[i:], func(s Step) bool { return s.ID == loop.Last })
		var again []Condition // Every earlier round asked for another one.
		for round := 1; round <= loop.MaxRounds; round++ {
			for _, step := range d.Steps[i : last+1] {
				origin := Origin{SourceID: step.ID, Loop: loop.ID, Round: round, Generated: len(again)}
				step.ID = roundID(step.ID, round)
				if len(again) > 0 {
					step.When = slices.Concat(again, step.When)
				}
				add(step, origin)
			}
			again = append(again, loop.Until.repeats(roundID(loop.Last, round))...)
		}
		add(Step{ID: limitID(loop.ID), Type: loopLimit, When: again}, Origin{Loop: loop.ID, Generated: len(again), Limit: true})
		i = last
	}
	return out, nil
}

// Origins describes each step of an expanded definition in order. It is nil for
// any other definition.
func (d Definition) Origins() []Origin {
	if d.expanded == nil {
		return nil
	}
	return slices.Clone(d.expanded.origins)
}

var errProducer = errors.New("reference has no producer step")

// Producer is the one rule for which step a reference reads, in prompts,
// arguments, conditions and evidence. consumer is a step ID of d, producer is
// the step ID written in the reference and previous says which of steps and
// previous it used. ran reports whether a step of d completed, including a
// result reused from a parent run.
//
// An empty ID means that the reference reads as empty: previous in round 1.
// After a loop it picks the last round whose verdict step ran, even if the
// producer was skipped in that round. Before any round ran it picks round 1,
// which then reads like any step that has not run.
//
// The choice is final only once the loop has finished. A forecast must pass a
// nil ran until then: the resulting error leaves the value unknown, while
// picking a round early could call a step certainly skipped.
func (d Definition) Producer(consumer, producer string, previous bool, ran func(stepID string) bool) (string, error) {
	x := d.expanded
	if x == nil {
		if previous || len(d.Loops) > 0 {
			return "", errProducer
		}
		return producer, nil
	}
	ids, err := x.reads(consumer, producer, previous)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	if ran == nil {
		return "", errors.New("step states are unavailable")
	}
	p, _ := x.origin(producer)
	verdict := x.loop(p.Loop).Last
	round := len(ids)
	for round > 1 && !ran(roundID(verdict, round)) {
		round--
	}
	return ids[round-1], nil
}

// ContinueSource returns the step ID whose session consumer continues, or empty
// when consumer does not continue a session or is round 1 of a self-continuing
// loop step. It follows the same loop rules as Producer.
func (d Definition) ContinueSource(consumer string, ran func(stepID string) bool) (string, error) {
	i := slices.IndexFunc(d.Steps, func(s Step) bool { return s.ID == consumer })
	if i < 0 {
		return "", errProducer
	}
	target := d.Steps[i].Continue
	if target == "" {
		return "", nil
	}
	return d.Producer(consumer, target, target == d.SourceID(consumer), ran)
}

// KeepSessions reports the step IDs of d whose session must be kept because at
// least one enabled step of the run can continue it.
func (d Definition) KeepSessions() map[string]bool {
	keep := make(map[string]bool)
	if d.testSource != nil {
		return keep
	}
	for _, step := range d.Steps {
		if step.Disabled || step.Type != Agent || step.Continue == "" {
			continue
		}
		if d.expanded == nil {
			keep[step.Continue] = true
			continue
		}
		ids, err := d.expanded.reads(step.ID, step.Continue, step.Continue == d.SourceID(step.ID))
		if err != nil {
			continue
		}
		for _, id := range ids {
			keep[id] = true
		}
	}
	return keep
}

// reads returns the steps that a reference can read: none for previous in round
// 1, one for each round when the consumer is after the loop, otherwise one.
func (x *expansion) reads(consumer, producer string, previous bool) ([]string, error) {
	c, okConsumer := x.origin(consumer)
	p, okProducer := x.origin(producer)
	if !okConsumer || !okProducer || p.Limit {
		return nil, errProducer
	}
	inside := p.Loop != "" && p.Loop == c.Loop
	exact := p.SourceID != producer // A generated ID names one round's step.
	switch {
	case previous:
		if !inside || exact || c.Limit {
			return nil, errProducer
		}
		if c.Round == 1 {
			return nil, nil
		}
		return []string{roundID(producer, c.Round-1)}, nil
	case p.Loop == "":
		return []string{producer}, nil
	case inside:
		// No source reference can name the verdict step from inside its loop,
		// so that one comes from a generated condition and means round 1.
		if exact || producer == x.loop(p.Loop).Last {
			return []string{producer}, nil
		}
		return []string{roundID(producer, c.Round)}, nil
	case exact:
		return nil, errProducer
	}
	ids := make([]string, x.loop(p.Loop).MaxRounds)
	for i := range ids {
		ids[i] = roundID(producer, i+1)
	}
	return ids, nil
}

func (x *expansion) origin(id string) (Origin, bool) {
	i := slices.IndexFunc(x.origins, func(o Origin) bool { return o.ID == id })
	if i < 0 {
		return Origin{}, false
	}
	return x.origins[i], true
}

func (x *expansion) loop(id string) Loop {
	return x.source.Loops[slices.IndexFunc(x.source.Loops, func(l Loop) bool { return l.ID == id })]
}

// SourceID is the ID under which prompts and policies are kept.
func (d Definition) SourceID(id string) string {
	if d.expanded != nil {
		if o, ok := d.expanded.origin(id); ok {
			return o.SourceID
		}
	}
	return id
}

// repeats returns the conditions under which the verdict of step asks for
// another round. An empty verdict, which a skipped round reads as, fails them.
func (u Until) repeats(step string) []Condition {
	ref := "steps." + step + ".outputs." + u.Output + ".content"
	if u.NotEquals != nil {
		return []Condition{{Ref: ref, Test: "equals", Value: u.NotEquals}}
	}
	return []Condition{{Ref: ref, Test: "present"}, {Ref: ref, Test: "not_equals", Value: u.Equals}}
}

func roundID(id string, round int) string {
	if round <= 1 {
		return id
	}
	return id + "-r" + strconv.Itoa(round)
}

func limitID(loop string) string { return loop + "-limit" }
