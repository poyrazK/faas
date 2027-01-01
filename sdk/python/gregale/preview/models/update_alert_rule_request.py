from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.update_alert_rule_request_action import (
    UpdateAlertRuleRequestAction,
    check_update_alert_rule_request_action,
)
from ..models.update_alert_rule_request_comparison import (
    UpdateAlertRuleRequestComparison,
    check_update_alert_rule_request_comparison,
)
from ..models.update_alert_rule_request_metric import (
    UpdateAlertRuleRequestMetric,
    check_update_alert_rule_request_metric,
)
from ..models.update_alert_rule_request_window_spec import (
    UpdateAlertRuleRequestWindowSpec,
    check_update_alert_rule_request_window_spec,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateAlertRuleRequest")


@_attrs_define
class UpdateAlertRuleRequest:
    """Partial update — every field is optional. Omitted means leave alone."""

    observe_only: bool | Unset = UNSET
    """Switch an app-scoped baseline rule between observing and notifying."""
    recovery_confirmation_checks: int | Unset = UNSET
    """Change the number of consecutive healthy checks required to recover. Two checks require an app-scoped
    baseline comparison."""
    environment_scope: str | Unset = UNSET
    """Change the environment of an anomaly rule in Observe only mode. Set to the empty string to clear the scope.
    Omit to keep the saved scope when enabling notifications."""
    mcp_readiness_scope: str | Unset = UNSET
    """Immutable environment selector. If supplied it must equal the current value; create a new rule to select
    another environment."""
    mcp_min_calls: int | Unset = UNSET
    """Replacement observation minimum for the existing protocol alert. MCP protocol alerts only. Minimum
    observations in every rolling window; defaults to 20 on create. Latency uses measured executions. Omit for other
    metrics."""
    mcp_for_minutes: int | Unset = UNSET
    """Replacement sustained duration for the existing protocol alert. MCP protocol alerts only. Continuous breach
    duration sampled every 30 seconds; defaults to 10 on create. Missing observations interrupt eligibility. Webhook
    action, app scope, gt/gte and windows 5m/15m/1h are required. Error thresholds are percent (0..100), execution
    p95 thresholds are milliseconds (0..300000)."""
    post_deploy_rollback_window_seconds: int | Unset = UNSET
    """Change the completed-release recovery window. Omission preserves it and explicit 0 disables it. Positive
    values require action=rollback; only error_rate_pct or boot_failures with gt or gte and sufficient exact
    deployment evidence qualifies. A boot_failures rule with action=rollback needs a positive window."""
    notify_resolved: bool | Unset = UNSET
    """Turn the webhook's alert.resolved events on or off. Turning them on requires the rule to have a webhook_url."""
    job_name: str | Unset = UNSET
    """Change a job_failures rule's job filter. Omission preserves it and an empty string clears it."""
    cron_id: str | Unset = UNSET
    """Change the cron filter of a cron_missed_runs rule or a failed_invocations rule with failure_source cron (a
    cron id). Omission preserves it and an empty string clears it."""
    agent_name: str | Unset = UNSET
    """Change the agent filter of an agent_run_failures, agent_missed_runs, agent_run_loops, agent_run_spend_usd,
    agent_run_score_avg or agent_trace_* rule. Omission preserves it and an empty string clears it."""
    agent_score_name: str | Unset = UNSET
    """Change which score an agent_run_score_avg or agent_trace_score_avg rule averages. Omission preserves it and
    an empty string clears it."""
    name: str | Unset = UNSET
    enabled: bool | Unset = UNSET
    metric: UpdateAlertRuleRequestMetric | Unset = UNSET
    """Cannot cross metric families (e.g. error_rate_pct → failed_invocations) — returns 400. MCP task metrics are
    notification-only."""
    comparison: UpdateAlertRuleRequestComparison | Unset = UNSET
    threshold: float | Unset = UNSET
    window_spec: UpdateAlertRuleRequestWindowSpec | Unset = UNSET
    webhook_url: str | Unset = UNSET
    channel_ids: list[UUID] | Unset = UNSET
    """Replaces the rule's notification channels; an empty list clears them, which a rule without a webhook cannot
    do."""
    webhook_secret: str | Unset = UNSET
    """New plaintext HMAC secret. Omit to keep the existing secret."""
    cooldown_minutes: int | Unset = UNSET
    action: UpdateAlertRuleRequestAction | Unset = UNSET
    """Replace the action. Omit to leave the existing action in place. Pre-auth target and MCP task, event
    consumer, and workflow metrics support webhook only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        observe_only = self.observe_only

        recovery_confirmation_checks = self.recovery_confirmation_checks

        environment_scope = self.environment_scope

        mcp_readiness_scope = self.mcp_readiness_scope

        mcp_min_calls = self.mcp_min_calls

        mcp_for_minutes = self.mcp_for_minutes

        post_deploy_rollback_window_seconds = self.post_deploy_rollback_window_seconds

        notify_resolved = self.notify_resolved

        job_name = self.job_name

        cron_id = self.cron_id

        agent_name = self.agent_name

        agent_score_name = self.agent_score_name

        name = self.name

        enabled = self.enabled

        metric: str | Unset = UNSET
        if not isinstance(self.metric, Unset):
            metric = self.metric

        comparison: str | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison

        threshold = self.threshold

        window_spec: str | Unset = UNSET
        if not isinstance(self.window_spec, Unset):
            window_spec = self.window_spec

        webhook_url = self.webhook_url

        channel_ids: list[str] | Unset = UNSET
        if not isinstance(self.channel_ids, Unset):
            channel_ids = []
            for channel_ids_item_data in self.channel_ids:
                channel_ids_item = str(channel_ids_item_data)
                channel_ids.append(channel_ids_item)

        webhook_secret = self.webhook_secret

        cooldown_minutes = self.cooldown_minutes

        action: str | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if observe_only is not UNSET:
            field_dict["observe_only"] = observe_only
        if recovery_confirmation_checks is not UNSET:
            field_dict["recovery_confirmation_checks"] = recovery_confirmation_checks
        if environment_scope is not UNSET:
            field_dict["environment_scope"] = environment_scope
        if mcp_readiness_scope is not UNSET:
            field_dict["mcp_readiness_scope"] = mcp_readiness_scope
        if mcp_min_calls is not UNSET:
            field_dict["mcp_min_calls"] = mcp_min_calls
        if mcp_for_minutes is not UNSET:
            field_dict["mcp_for_minutes"] = mcp_for_minutes
        if post_deploy_rollback_window_seconds is not UNSET:
            field_dict["post_deploy_rollback_window_seconds"] = post_deploy_rollback_window_seconds
        if notify_resolved is not UNSET:
            field_dict["notify_resolved"] = notify_resolved
        if job_name is not UNSET:
            field_dict["job_name"] = job_name
        if cron_id is not UNSET:
            field_dict["cron_id"] = cron_id
        if agent_name is not UNSET:
            field_dict["agent_name"] = agent_name
        if agent_score_name is not UNSET:
            field_dict["agent_score_name"] = agent_score_name
        if name is not UNSET:
            field_dict["name"] = name
        if enabled is not UNSET:
            field_dict["enabled"] = enabled
        if metric is not UNSET:
            field_dict["metric"] = metric
        if comparison is not UNSET:
            field_dict["comparison"] = comparison
        if threshold is not UNSET:
            field_dict["threshold"] = threshold
        if window_spec is not UNSET:
            field_dict["window_spec"] = window_spec
        if webhook_url is not UNSET:
            field_dict["webhook_url"] = webhook_url
        if channel_ids is not UNSET:
            field_dict["channel_ids"] = channel_ids
        if webhook_secret is not UNSET:
            field_dict["webhook_secret"] = webhook_secret
        if cooldown_minutes is not UNSET:
            field_dict["cooldown_minutes"] = cooldown_minutes
        if action is not UNSET:
            field_dict["action"] = action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        observe_only = d.pop("observe_only", UNSET)

        recovery_confirmation_checks = d.pop("recovery_confirmation_checks", UNSET)

        environment_scope = d.pop("environment_scope", UNSET)

        mcp_readiness_scope = d.pop("mcp_readiness_scope", UNSET)

        mcp_min_calls = d.pop("mcp_min_calls", UNSET)

        mcp_for_minutes = d.pop("mcp_for_minutes", UNSET)

        post_deploy_rollback_window_seconds = d.pop("post_deploy_rollback_window_seconds", UNSET)

        notify_resolved = d.pop("notify_resolved", UNSET)

        job_name = d.pop("job_name", UNSET)

        cron_id = d.pop("cron_id", UNSET)

        agent_name = d.pop("agent_name", UNSET)

        agent_score_name = d.pop("agent_score_name", UNSET)

        name = d.pop("name", UNSET)

        enabled = d.pop("enabled", UNSET)

        _metric = d.pop("metric", UNSET)
        metric: UpdateAlertRuleRequestMetric | Unset
        if isinstance(_metric, Unset):
            metric = UNSET
        else:
            metric = check_update_alert_rule_request_metric(_metric)

        _comparison = d.pop("comparison", UNSET)
        comparison: UpdateAlertRuleRequestComparison | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = check_update_alert_rule_request_comparison(_comparison)

        threshold = d.pop("threshold", UNSET)

        _window_spec = d.pop("window_spec", UNSET)
        window_spec: UpdateAlertRuleRequestWindowSpec | Unset
        if isinstance(_window_spec, Unset):
            window_spec = UNSET
        else:
            window_spec = check_update_alert_rule_request_window_spec(_window_spec)

        webhook_url = d.pop("webhook_url", UNSET)

        _channel_ids = d.pop("channel_ids", UNSET)
        channel_ids: list[UUID] | Unset = UNSET
        if _channel_ids is not UNSET:
            channel_ids = []
            for channel_ids_item_data in _channel_ids:
                channel_ids_item = UUID(channel_ids_item_data)

                channel_ids.append(channel_ids_item)

        webhook_secret = d.pop("webhook_secret", UNSET)

        cooldown_minutes = d.pop("cooldown_minutes", UNSET)

        _action = d.pop("action", UNSET)
        action: UpdateAlertRuleRequestAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = check_update_alert_rule_request_action(_action)

        update_alert_rule_request = cls(
            observe_only=observe_only,
            recovery_confirmation_checks=recovery_confirmation_checks,
            environment_scope=environment_scope,
            mcp_readiness_scope=mcp_readiness_scope,
            mcp_min_calls=mcp_min_calls,
            mcp_for_minutes=mcp_for_minutes,
            post_deploy_rollback_window_seconds=post_deploy_rollback_window_seconds,
            notify_resolved=notify_resolved,
            job_name=job_name,
            cron_id=cron_id,
            agent_name=agent_name,
            agent_score_name=agent_score_name,
            name=name,
            enabled=enabled,
            metric=metric,
            comparison=comparison,
            threshold=threshold,
            window_spec=window_spec,
            webhook_url=webhook_url,
            channel_ids=channel_ids,
            webhook_secret=webhook_secret,
            cooldown_minutes=cooldown_minutes,
            action=action,
        )

        update_alert_rule_request.additional_properties = d
        return update_alert_rule_request

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
