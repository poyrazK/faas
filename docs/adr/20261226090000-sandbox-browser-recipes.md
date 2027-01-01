# ADR-20261226090000 · Sandbox browsers: recipes, runs repeated without the model

- **Status:** proposed (owner decisions, 2026-12-26: reuse "saved by name,
  never by itself", a step that no longer fits "the model takes over")
- **Date:** 2026-12-26
- **Builds on:** ADR-20261223230500 (hosted browser runs), ADR-20261215080439
  (the run's table and workers).

## Context

Most hosted browser runs do one task many times: the same order form, the same
report, another customer or product. Each run pays for the model to find the
same buttons again, and waits for it. The steps of a run that succeeded are
already stored, with the page before each.

## Decision

### 1. Saving a recipe

`POST /v1/browser-recipes` saves a succeeded browser run under a name:

```json
{"name": "order-mug", "sandbox_id": "…", "run_id": "…", "inputs": {"product": "blue mug"}}
```

- `inputs` names what changes from run to run, each with the value the saved
  run used. Where a step typed or opened that value, or a control's name holds
  it, the recipe keeps `{{product}}` instead. Only whole words match. A value
  no step used is refused.
- A name in use is refused with `browser_recipe_exists` unless `replace` is
  true. A replaced recipe's `revision` goes up by one. Nothing else changes a
  recipe: a run never saves over the one it repeats.
- `GET /v1/browser-recipes`, `GET` and `DELETE /v1/browser-recipes/{name}`.
  The steps are shown, so a person can read what will run.

Only a run in the `text` view saves. A run in the `screenshots` view clicked
points, which another page size or a longer list moves.

### 2. What a step is

A step is the tool call without its ref, which is good for one page only. A
step on a control keeps what a person sees of it: the site, the role, the name
and which of the page's controls with that role and name it was. Calls that
failed and calls that only read the page are left out. A credential is stored
by name, as the run's trace has it. The recipe lists those names, and a run of
it is refused unless its session has typed credentials of the same names, so a
sign-in never falls to the model for want of one.

### 3. Running one

`POST /v1/browser-runs` and `POST /v1/sandboxes/{id}/runs` take `recipe` and
`inputs`, in place of `goal`, `schema`, `view`, `confirm` and `start_url`,
which are the recipe's. `integration_id` and `model` may be given to use
another model than the saved run's.

apid fills the inputs in and stores the steps on the run, so saving or
deleting the recipe changes no run that started. outboundd plays them: for
each step it writes the turn the model would have written, and agentd runs it
as any other. So a step's trace, screenshots, caps, request rules and payment
rules are a run's own.

After the last step the model gets one call: it checks the page, does what is
missing, and answers, with `schema` when the recipe has one. `skip_answer:
true` ends the run there instead, with no model call and nothing checked. The
answer then says so.

### 4. When a step no longer fits

outboundd looks for the step's control on the page before it. When the page
does not have it, the run waits 2 and then 5 seconds, as the page may still be
loading. The model takes over, at that step and to the run's end, when:

- the site is another one, or the number of controls with that role and name
  is not the saved run's. A repeat never picks between controls;
- the step failed, the page answered an HTTP error, or a dialog is open;
- the page shows a CAPTCHA, or the saved run asked a person for a sign-in, a
  code or a CAPTCHA there. Whether one is needed depends on the page;
- the text a step waits for did not come.

The model has the whole history and is told which step stopped. The run's
`recipe` says how it went: `state` (`replaying`, `completed`,
`model_took_over`, `interrupted`), `stopped_at_step` and `reason`. To keep
what the model did, save that run over the recipe.

A step that asked a person for a confirmation or a payment asks again, so a
recipe saved from a run with `confirm: ask` still stops before it orders. The
rule cannot be changed for a run: a recipe saved with `never` has no step to
stop at.

### 5. Limits

`SandboxBrowserRecipesMax` is 0/10/50/200 (Free/Hobby/Pro/Scale). A recipe has
at most `SandboxBrowserRecipeStepsMax` steps and `SandboxBrowserRecipeInputsMax`
inputs. Every repeated step, look and wait counts as one of the run's steps.

### 6. Rollout

`FAAS_SANDBOX_BROWSER_RECIPES` on apid, off by default, which needs
`FAAS_SANDBOX_BROWSER_RUNS`. Turn it on once every outboundd runs this release:
an older one ignores the steps and gives the whole goal to the model.

## Rejected alternatives

- **Reusing the last success by itself.** Old steps would run when the caller
  expected the model to look again.
- **Playing the steps in agentd or the guest.** Faster, by a second a step, but
  the model could not take over from a history it can read, and the guest would
  need a second way to act.
- **CSS selectors.** Many sites generate class names and ids per build. The
  role and name are what the page promises a person, and what the model read.
- **Choosing the nearest control.** A wrong click on an order page costs more
  than a model call.

## Consequences

- A repeat needs no model call with `skip_answer`, else one.
- A step still takes a second or two, as agentd reads a run's turns each
  second.
- A typed value is stored in the recipe like in the run's trace. Customers are
  told not to have a run type secrets as text.
- A page that lists a changing number of like-named controls ("Add to cart" on
  a results page) hands over to the model there.
