# Build a stored workflow in the dashboard

The app dashboard has starter forms and a JSON editor for stored workflows. You
can simulate a workflow with sample data, publish it, and run it, without
leaving the page. The app needs a live default deployment.

## Open the editor

Open **Build and manage stored workflows** in the app's Workflows section, or
go to `/dashboard/apps/APP_SLUG/workflows/stored`. Choose one of the four
starters that `gregale workflow stored init` also offers (see [Start a stored
workflow from a template](stored-workflows-templates.md)). Choosing one saves
nothing and starts nothing. Deploy the starter's handler routes and set up its
integrations or event sources separately.

## Build, test and publish

1. **Name it.** Choose a unique name. The scheduled report starter has form
   fields for its schedule; see [Schedule a stored workflow and preview its
   runs](stored-workflows-schedules.md). Other starters use JSON; keep the name
   in the JSON matched to the workflow's name. Validate before saving.
2. **Simulate.** Review the sample input and mock outcomes, then simulate. The
   trace shows each step's decision without calling your handlers or
   connected services.
3. **Save.** Save the draft, then choose **Save test data** to keep the sample,
   the mock outcomes and named test cases. Reopening the workflow restores
   them. Saving the draft alone keeps test edits only in the editor.
4. **Publish.** Review the scenario JSON and choose **Check and publish**. The
   server checks the saved draft and issues the receipt the app's publishing
   policy requires. Unsaved changes, an out-of-date revision, failing scenarios
   or missing required coverage stop the publish. Choose manifest takeover only
   when this workflow should replace a definition your deployment declares.
5. **Run it.** Confirm the workflow's real side effects and choose **Run
   published stored workflow**. Only the sample's `input` is sent, and mock
   results never control a real run. Submitting the same form again reuses the
   run it already started while the draft is unchanged.

## Turn on automatic starts

Scheduled and event workflows set up through the starter forms stay off after
publishing until you select **Enable automatic starts**. Manual runs work either way. The **Setup
checklist** shows whether the workflow runtime is available, whether the app is
eligible with a live deployment, and whether the workflow is published and
enabled. It cannot check your handler routes or credentials, because mocked
scenarios never call a deployed handler, so test those routes before enabling
automatic starts.

## Follow runs

The page shows recent health, queue observations, run states, the deployment
each run is pinned to, and step attempts. Run inputs, outputs and raw errors
are only shown through the API and CLI. If run history cannot be read, the page
says so instead of showing an empty history.

## Who can use it

The `stored-workflows` capability controls access to this editor. Turning it
off does not pause published schedules, accepted events or runs, so pause
automatic starts and drain or cancel runs first. The separate `workflows`
capability holds all workflow execution for the account.

## Related

- [Test stored workflows](stored-workflow-testing.md)
- [Run and monitor stored workflows](stored-workflow-operations.md)
- [Start from the app dashboard](stored-workflow-authoring.md#start-from-the-app-dashboard)
