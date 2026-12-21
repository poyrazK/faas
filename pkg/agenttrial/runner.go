package agenttrial

import (
	"context"
	"strconv"
)

// Compare processes both arms serially so a run has at most one reservation
// outstanding. The next pair reverses the order. Never drop incomplete pairs.
func Compare(ctx context.Context, s Suite, p Prompt, models [2]string, repeats int, invoke Invoke) Report {
	r := Report{Source: "model_simulation", Action: "inconclusive"}
	if !s.Valid() || repeats < 1 || repeats > 5 || !s.Supports(p) {
		r.Stop = "invalid_suite"
		return r
	}
	arms := [2]*Arm{&r.Control, &r.Candidate}
	for i, id := range cases {
		var passes [2]int
		for j := 0; j < repeats; j++ {
			for n := 0; n < 2; n++ {
				index := (i + j + n) % 2
				a := arms[index]
				t := Trial{Case: id, Repeat: j + 1, Steps: []Step{}, Status: "inconclusive"}
				history, _ := s.start(p, id)
				order, _ := s.ticket(id)
				l := ledger{scenario: id, order: order, cents: strconv.Itoa(s.Cents)}
				for k := 1; k <= MaxTurns && r.Stop == ""; k++ {
					if ctx.Err() != nil {
						r.Stop = "interrupted"
						break
					}
					body := request(history, models[index])
					if len(body) > MaxBody {
						r.Stop = "context_limit"
						break
					}
					reply := invoke(ctx, index == 1, body)
					if reply.Sent {
						r.Calls++
					}
					a.Cost += reply.Charge
					if reply.Stop != "" {
						r.Stop = reply.Stop
						break
					}
					step := Step{Number: k, Action: "model", Writes: l.writes}
					status := l.turn(reply.Body, &history, &step)
					t.Steps = append(t.Steps, step)
					if status != "" {
						t.Status = status
						break
					}
					if k == MaxTurns {
						t.Status = "failed"
						t.Steps = append(t.Steps, Step{Number: k + 1, Action: "stop", Reason: "turn_limit", Writes: l.writes})
					}
				}
				a.Trials = append(a.Trials, t)
				switch t.Status {
				case "passed":
					a.Passed++
					passes[index]++
				case "failed":
					a.Failed++
				default:
					a.Inconclusive++
				}
			}
		}
		for j, count := range passes {
			if count == repeats {
				arms[j].Consistent++
			}
		}
	}
	switch {
	case r.Control.Failed+r.Candidate.Failed > 0:
		r.Action = "hold"
	case r.Stop == "" && r.Control.Inconclusive+r.Candidate.Inconclusive == 0:
		r.Action = "consider_manual_canary"
	}
	return r
}
