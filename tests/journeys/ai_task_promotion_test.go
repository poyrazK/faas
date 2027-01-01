package journeys

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// aiPromotionTasks is how many finished tasks the promotion journey wants in
// each measured arm. The gateway asks for 50 before it suggests a candidate.
const aiPromotionTasks = 55

// TestAITaskCanaryPromotion is a customer promoting a canary (ADR
// 20261217234800): the candidate route is the cheaper one, the app enrolls
// tasks until both measured arms have enough finished ones, and once the
// window and the outcome deadline have passed the review suggests the
// candidate. An approval of an older review is refused, the current one is
// accepted, new tasks are then served on the candidate route, and stopping
// the canary returns them to the control route. One task in ten is measured,
// so a run enrolls about 1,300 tasks and makes about 130 calls to the app's
// own stand-in; it takes about six minutes, mostly waiting for the window.
func TestAITaskCanaryPromotion(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := newAITaskRollouts(t, tg, "promote", "ai-promote")
	j.window, j.deadline = "4", "1"
	s := newStory(t)
	s.step("deploy_app", j.deployApp)
	s.step("task_canaries_enabled", j.enabled)
	s.step("create_routes_and_prompt", j.createRoutesAndPrompt)
	s.step("price_candidate_lower", j.cheaperCandidate)
	s.step("launch_canary", j.launch)
	s.step("app_finishes_enough_tasks", j.gatherEvidence)
	s.step("review_suggests_candidate", j.suggested)
	s.check("outdated_approval_refused", j.outdatedApproval)
	s.step("promote_candidate", j.promote)
	s.check("promoted_canary_serves_candidate_route", j.promotedTraffic)
	s.step("stop_canary", j.stop)
	s.check("stopped_canary_serves_normal_traffic", j.normalAfterStop)
}

// cheaperCandidate prices the candidate's integration at a tenth of the
// control's, so its tasks cost measurably less.
func (j *aiTaskRolloutsJourney) cheaperCandidate(t *testing.T) {
	j.stack.price(t, j.stack.integrations[1], "model="+aiProbeModel+",input=1,output=2")
}

// gatherEvidence has the app enroll tasks in batches and finish the measured
// ones, inside the enrollment window. A batch the app could not enroll is
// tried again. A measured task that did not finish ends the journey at once:
// a refused call leaves the arm's spend unknown for good, so the review could
// never suggest the candidate.
func (j *aiTaskRolloutsJourney) gatherEvidence(t *testing.T) {
	done := map[string]int{}
	problems := 0
	for deadline := time.Now().Add(210 * time.Second); time.Now().Before(deadline); {
		if done["control"] >= aiPromotionTasks && done["candidate"] >= aiPromotionTasks {
			t.Logf("finished tasks: %v", done)
			return
		}
		doc, why := j.helper(t, url.Values{"op": {"enroll"}, "count": {"50"}, "finish": {"1"}})
		if why == "" {
			measured := items(doc, "measured")
			if str(doc, "finished") != strconv.Itoa(len(measured)) {
				t.Fatalf("a measured task did not finish: %s", compact(doc))
			}
			for _, a := range measured {
				done[str(a, "arm")]++
			}
			if str(doc, "enrolled") != "50" {
				why = "a batch broke off: " + compact(doc)
			}
		}
		if why != "" {
			if problems++; problems > 3 {
				t.Fatal(why)
			}
			t.Log(why)
			time.Sleep(2 * time.Second)
		}
	}
	t.Fatalf("the enrollment window is too short for %d finished tasks per arm: %v", aiPromotionTasks, done)
}

// suggested waits for the window and the deadline to pass: only then may the
// review suggest the candidate, with the savings it measured.
func (j *aiTaskRolloutsJourney) suggested(t *testing.T) {
	var doc map[string]any
	eventually(t, "the review suggests the candidate", 8*time.Minute, 10*time.Second, func() (bool, string) {
		doc = j.read(t)
		return str(doc, "report.recommendation.action") == "suggest_candidate", compact(field(doc, "report.recommendation"))
	})
	if intField(t, doc, "report.recommendation.lower_95_millicents") <= 0 {
		t.Errorf("a suggestion should show savings above zero: %s", compact(field(doc, "report.recommendation")))
	}
	if intField(t, doc, "report.candidate.ai_millicents_per_completion") >= intField(t, doc, "report.control.ai_millicents_per_completion") {
		t.Errorf("the cheaper candidate should cost less per completion: %s", compact(field(doc, "report")))
	}
}

// outdatedApproval approves the revision before the reviewed one.
func (j *aiTaskRolloutsJourney) outdatedApproval(t *testing.T) {
	revision := strconv.FormatInt(intField(t, j.read(t), "rollout.revision")-1, 10)
	refused(t, j.tg, j.canaries(t, "promote", j.rollout, "--revision", revision), "conflict", "an approval of an older review")
}

func (j *aiTaskRolloutsJourney) promote(t *testing.T) {
	res := j.canaries(t, "promote", j.rollout, "--revision", str(j.read(t), "rollout.revision"))
	if res.exit != 0 {
		t.Fatalf("ai task-canaries promote: %s", j.tg.redact(res.problem()))
	}
	if doc := object(t, res.stdout); str(doc, "state") != "promoted" || str(doc, "reason") != "operator_approval" {
		t.Fatalf("a promoted canary should say who approved it: %s", compact(doc))
	}
}

// promotedTraffic enrolls new tasks: all go to the candidate route, and one
// of them is called there.
func (j *aiTaskRolloutsJourney) promotedTraffic(t *testing.T) {
	doc, why := j.helper(t, url.Values{"op": {"enroll"}, "count": {"20"}})
	if why != "" {
		t.Fatal(why)
	}
	if str(doc, "arms.promoted") != "20" || str(doc, "normal.route_id") != j.candidate {
		t.Fatalf("a promoted canary should serve every new task on the candidate route: %s", compact(doc))
	}
	call, why := j.helper(t, url.Values{"op": {"call"}, "task": {str(doc, "normal.task_id")}})
	if why != "" || str(call, "status") != "200" {
		t.Fatalf("a promoted task's call should reach the provider: %s%s", why, compact(call))
	}
	if state := str(j.read(t), "rollout.state"); state != "promoted" {
		t.Errorf("ordinary traffic should leave the promotion in place, state %q", state)
	}
}

// TestAIEvaluationRealProvider runs a model comparison and a task canary
// against Gemini instead of the stand-in: the gateway translates the routes'
// OpenAI format, a real model judges, and real usage settles the spend. It
// makes about ten short calls, well under a cent. It needs a Gemini API key
// in the file GREGALE_E2E_GEMINI_KEY_FILE names and skips without one. The
// verdict is the model's own, so either one is accepted.
func TestAIEvaluationRealProvider(t *testing.T) {
	tg := needs(t, tierFull, true)
	path := os.Getenv("GREGALE_E2E_GEMINI_KEY_FILE")
	if path == "" {
		t.Skip("needs a real provider: set GREGALE_E2E_GEMINI_KEY_FILE to a file holding a Gemini API key")
	}
	raw, err := os.ReadFile(path)
	key := strings.TrimSpace(string(raw))
	if err != nil || key == "" {
		t.Fatalf("GREGALE_E2E_GEMINI_KEY_FILE should name a readable file holding the key: %v", err)
	}
	tg.addSensitive(key)
	t.Parallel()
	j := newAITaskRollouts(t, tg, "gemini", "ai-gemini")
	j.stack.gemini = key
	c := &aiComparisonsJourney{tg: tg, key: j.stack.key, stack: j.stack}
	s := newStory(t)
	s.step("deploy_app", j.deployApp)
	s.step("task_canaries_enabled", j.enabled)
	s.step("comparisons_enabled", c.enabled)
	s.step("create_routes_and_prompt", j.createRoutesAndPrompt)
	s.check("real_judge_scores_comparison", func(t *testing.T) {
		c.baseline, c.candidate = j.stack.integrations[0], j.stack.integrations[1]
		c.createRoute(t)
		c.preview(t)
		c.approve(t)
		doc, _ := c.finished(t, c.route, c.comparison)
		if verdict := str(doc, "verdict"); str(doc, "state") != "done" || str(doc, "scored") != "2" || verdict != "pass" && verdict != "fail" {
			t.Fatalf("a real judge should score both cases: %s", compact(doc))
		}
		if intField(t, doc, "spent_millicents") <= 0 {
			t.Errorf("real usage should settle a cost: %s", compact(doc))
		}
	})
	s.step("launch_canary", j.launch)
	s.step("app_enrolls_tasks", j.enroll)
	s.step("app_calls_through_canary", j.call)
	s.step("app_reports_outcomes", j.outcomes)
	s.check("review_shows_real_spend", func(t *testing.T) {
		var doc map[string]any
		eventually(t, "both real calls settle into the review", 3*time.Minute, 5*time.Second, func() (bool, string) {
			doc = j.read(t)
			return intField(t, doc, "report.control.ai_spend_millicents") > 0 && intField(t, doc, "report.candidate.ai_spend_millicents") > 0 &&
				intField(t, doc, "open_calls") == 0, compact(doc)
		})
		for _, target := range items(doc, "targets") {
			if str(target, "model") != aiGeminiModel {
				t.Errorf("the review should name the model that served the call: %s", compact(target))
			}
		}
	})
	s.step("stop_canary", j.stop)
	s.check("stopped_canary_serves_normal_traffic", j.normalAfterStop)
}
