#!/usr/bin/env node
const assert = require('node:assert/strict');
const { appendFileSync } = require('node:fs');

const args = process.argv.slice(2);
const flag = (name) => args[args.indexOf(name) + 1];
const record = JSON.parse(process.env.INPUT_RELEASE_RECORD);
const expected = {
  project: 'shop',
  plan_id: record.schedule_plan_id,
  database: record.database_id,
  promotion_plan_id: record.promotion_plan_id,
  promotion_environment_id: record.environment_id,
};
const recoveryTool = 'gregale_get_project_postgres_backup_schedule_recovery';
assert.deepEqual(args.slice(0, 2), ['mcp', 'call']);
assert.equal(flag('--url'), 'https://management.example.test/mcp');
assert.equal(flag('--token-env'), 'GREG_MCP_ACCESS_TOKEN');
if (process.env.INPUT_OIDC_BINDING_ID) {
  assert.equal(process.env.GREG_MCP_ACCESS_TOKEN, 'gmcp_at_fixture_oidc_bearer');
  assert.equal(process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN, undefined);
} else {
  assert.equal(process.env.GREG_MCP_ACCESS_TOKEN, 'fixture-management-bearer');
}
assert.ok(!args.includes(process.env.GREG_MCP_ACCESS_TOKEN));
assert.equal(flag('--tool'), recoveryTool);
assert.deepEqual(JSON.parse(flag('--arguments')), expected);
appendFileSync(process.env.ACTION_FIXTURE_CALLS, 'lookup\n');

const handoff = { plan_id: record.promotion_plan_id, environment_id: record.environment_id };
const scenario = process.env.ACTION_FIXTURE_SCENARIO;
const recoveryStatus = scenario === 'wait' ? 'in_progress' : 'verified';
if (scenario === 'retry') {
  Object.assign(handoff, {
    action: 'retry', code: 'backups_ready', tool: 'gregale_apply_environment_promotion',
    arguments: { plan_id: record.promotion_plan_id }, retry_until: process.env.ACTION_FIXTURE_DEADLINE,
  });
} else if (scenario === 'wait') {
  Object.assign(handoff, {
    action: 'wait', code: 'backup_schedule_recovery_in_progress', tool: recoveryTool, arguments: expected,
    poll_after_seconds: 10, poll_until: process.env.ACTION_FIXTURE_DEADLINE,
  });
} else {
  assert.equal(scenario, 'renew_approval');
  Object.assign(handoff, { action: 'renew_approval', code: 'approval_expired' });
}
console.log(JSON.stringify({
  result: { structuredContent: {
    project: 'shop',
    project_id: record.project_id,
    plan_id: record.schedule_plan_id,
    database_id: record.database_id,
    recovery: { operation_id: record.operation_id, status: recoveryStatus },
    promotion_recheck: { status: 'blocked', environments: [
      { environment: 'production', environment_id: record.environment_id, status: 'ready', reason_code: 'environment_backup_check_passed' },
      { environment: 'staging', environment_id: '00000000-0000-0000-0000-000000000009', status: 'blocked' },
    ] },
    promotion_handoff: handoff,
  } },
}));
