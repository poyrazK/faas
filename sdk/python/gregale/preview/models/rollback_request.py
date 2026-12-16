from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_switch_health_policy import DatabaseSwitchHealthPolicy


T = TypeVar("T", bound="RollbackRequest")


@_attrs_define
class RollbackRequest:
    """Body for POST /v1/apps/{slug}/rollback. All fields optional. Without a body the handler falls back to rolling back
    to the most-recent superseded deployment (pre-#976 behaviour). With `target_deployment_id` set, the handler
    validates that the named deployment belongs to this app and is superseded or live with zero traffic.

    """

    progressive: bool | Unset = UNSET
    """ For an exact checked request-mode code rollback, shift traffic through 10%, 50% and 100%. Enables prepared
    and production probes, 5xx and p95 verification. Requires both route budgets. A partial failure withdraws the
    split if still owned. Post-cutover undo requires separate consent. """
    guard_regressions: bool | Unset = UNSET
    """ Require healthy comparisons against the predecessor during both partial splits. Requires progressive. A
    sustained relative 5xx or p95 regression or a stage that times out withdraws the split. """
    traffic_window_seconds: int | Unset = UNSET
    """ Optional 180-second fallback for sample-starved guarded splits. Requires progressive and guard_regressions
    when nonzero. """
    verify_live_traffic: bool | Unset = UNSET
    """ With verify, require two settled windows within configured production route budgets after gateway
    acknowledgement. By default only 5xx budgets apply. """
    verify_latency: bool | Unset = UNSET
    """ With verify and verify_live_traffic, also check configured p95 budgets. Requires at least one latency budget
    and 100 eligible requests per window. """
    undo_on_live_traffic_failure: bool | Unset = UNSET
    """ With live traffic verification, permit one protected undo after confirming a sustained 5xx breach on the
    same route again. """
    undo_on_latency_failure: bool | Unset = UNSET
    """ Opt a guarded progressive rollback into one protected undo after a newer settled window confirms the same
    p95 breach and the predecessor met that route budget in both accepted 50% windows. """
    undo_on_health_failure: bool | Unset = UNSET
    """ With verify, allow one protected undo after the first production verification fails with a confirmed 5xx
    from the target revision. Disabled by default. """
    cutover_within_seconds: int | Unset = UNSET
    """ Server-side time limit in seconds from admission to routing for a checked code rollback. Includes partial
    stages through 100% for progressive routing. Omit to leave the cutover period unlimited. """
    verify_before_cutover: bool | Unset = UNSET
    """ Require attributed 2xx responses from the prepared revision at zero traffic before switching. Requires
    verify. """
    verify: bool | Unset = UNSET
    """ Verify the exact checked code rollback after routing using the recorded public HTTP paths. Requires a target
    and expected current deployment. Incompatible with database restore or a promotion selector. """
    last_healthy: bool | Unset = UNSET
    """ Require the exact current and target UUIDs to still match the most recent verified production rollback pair.
    Cannot acknowledge release commands or restore databases. """
    target_deployment_id: UUID | Unset = UNSET
    """ The UUID or vN of the deployment to promote back to 'live'. Must belong to the same app as the URL slug, and
    be superseded or live with zero traffic. Nil/empty falls back to the most-recent superseded deployment (legacy
    behaviour). """
    alert_rule_id: UUID | Unset = UNSET
    """ When set, the handler stamps the deployment_audit row's alert_rule_id column with this UUID so an operator
    can cross-link the audit timeline back to /dashboard/alerts/{id}. Wire-additive; the field is ignored when
    nil/empty. Only privileged in-process callers (the metering service ActionDispatcher) set this; the API does not
    enforce role because the endpoint already requires MFA + ScopesDeployWrite. """
    expected_current_deployment_id: UUID | Unset = UNSET
    """ Exact current deployment UUID or vN. Together with an explicit target starts the checked asynchronous
    workflow and returns rollback_operation. Rejects a changed current deployment instead of selecting another one.
    """
    promotion_attempt_id: str | Unset = UNSET
    """ Retained failed promotion for the exact checked rollback pair. Requires Rollback-Attempt-ID and uses the
    failure's GET for verification after cutover. """
    comparison_id: UUID | Unset = UNSET
    """ With promotion_attempt_id, restore the exact predecessor of the comparison repair after an attributed
    production GET failure. Requires the comparison's stable Rollback-Attempt-ID. """
    restore_last_passing: bool | Unset = UNSET
    """ With promotion_attempt_id, require retained production checks to confirm the explicit target as the last
    passing release for the same GET. """
    reason: str | Unset = UNSET
    """ One-line reason for an exact checked rollback. Cannot be combined with alert_rule_id. """
    acknowledge_releases: bool | Unset = UNSET
    """ Confirm the release commands. A code-only rollback leaves their database changes in place. """
    restore_databases: bool | Unset = UNSET
    """ Also restore the managed PostgreSQL database the crossed release commands migrated to just before the
    earliest of them, and switch the app to that copy. Requires acknowledge_releases and the postgres:manage scope;
    cannot be combined with expected_current_deployment_id. The response carries database_switch; the code rollback
    happens inside it while the app is fenced. """
    health_policy: DatabaseSwitchHealthPolicy | Unset = UNSET
    """ Health criteria fixed at the start of a coordinated rollback. Omit the policy to use the defaults. """
    restore_plan_hash: str | Unset = UNSET
    """ Require the reviewed restore plan with restore_databases and acknowledge_releases. A change returns 409. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        progressive = self.progressive

        guard_regressions = self.guard_regressions

        traffic_window_seconds = self.traffic_window_seconds

        verify_live_traffic = self.verify_live_traffic

        verify_latency = self.verify_latency

        undo_on_live_traffic_failure = self.undo_on_live_traffic_failure

        undo_on_latency_failure = self.undo_on_latency_failure

        undo_on_health_failure = self.undo_on_health_failure

        cutover_within_seconds = self.cutover_within_seconds

        verify_before_cutover = self.verify_before_cutover

        verify = self.verify

        last_healthy = self.last_healthy

        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        alert_rule_id: str | Unset = UNSET
        if not isinstance(self.alert_rule_id, Unset):
            alert_rule_id = str(self.alert_rule_id)

        expected_current_deployment_id: str | Unset = UNSET
        if not isinstance(self.expected_current_deployment_id, Unset):
            expected_current_deployment_id = str(self.expected_current_deployment_id)

        promotion_attempt_id = self.promotion_attempt_id

        comparison_id: str | Unset = UNSET
        if not isinstance(self.comparison_id, Unset):
            comparison_id = str(self.comparison_id)

        restore_last_passing = self.restore_last_passing

        reason = self.reason

        acknowledge_releases = self.acknowledge_releases

        restore_databases = self.restore_databases

        health_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.health_policy, Unset):
            health_policy = self.health_policy.to_dict()

        restore_plan_hash = self.restore_plan_hash

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if progressive is not UNSET:
            field_dict["progressive"] = progressive
        if guard_regressions is not UNSET:
            field_dict["guard_regressions"] = guard_regressions
        if traffic_window_seconds is not UNSET:
            field_dict["traffic_window_seconds"] = traffic_window_seconds
        if verify_live_traffic is not UNSET:
            field_dict["verify_live_traffic"] = verify_live_traffic
        if verify_latency is not UNSET:
            field_dict["verify_latency"] = verify_latency
        if undo_on_live_traffic_failure is not UNSET:
            field_dict["undo_on_live_traffic_failure"] = undo_on_live_traffic_failure
        if undo_on_latency_failure is not UNSET:
            field_dict["undo_on_latency_failure"] = undo_on_latency_failure
        if undo_on_health_failure is not UNSET:
            field_dict["undo_on_health_failure"] = undo_on_health_failure
        if cutover_within_seconds is not UNSET:
            field_dict["cutover_within_seconds"] = cutover_within_seconds
        if verify_before_cutover is not UNSET:
            field_dict["verify_before_cutover"] = verify_before_cutover
        if verify is not UNSET:
            field_dict["verify"] = verify
        if last_healthy is not UNSET:
            field_dict["last_healthy"] = last_healthy
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if alert_rule_id is not UNSET:
            field_dict["alert_rule_id"] = alert_rule_id
        if expected_current_deployment_id is not UNSET:
            field_dict["expected_current_deployment_id"] = expected_current_deployment_id
        if promotion_attempt_id is not UNSET:
            field_dict["promotion_attempt_id"] = promotion_attempt_id
        if comparison_id is not UNSET:
            field_dict["comparison_id"] = comparison_id
        if restore_last_passing is not UNSET:
            field_dict["restore_last_passing"] = restore_last_passing
        if reason is not UNSET:
            field_dict["reason"] = reason
        if acknowledge_releases is not UNSET:
            field_dict["acknowledge_releases"] = acknowledge_releases
        if restore_databases is not UNSET:
            field_dict["restore_databases"] = restore_databases
        if health_policy is not UNSET:
            field_dict["health_policy"] = health_policy
        if restore_plan_hash is not UNSET:
            field_dict["restore_plan_hash"] = restore_plan_hash

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_switch_health_policy import DatabaseSwitchHealthPolicy

        d = dict(src_dict)
        progressive = d.pop("progressive", UNSET)

        guard_regressions = d.pop("guard_regressions", UNSET)

        traffic_window_seconds = d.pop("traffic_window_seconds", UNSET)

        verify_live_traffic = d.pop("verify_live_traffic", UNSET)

        verify_latency = d.pop("verify_latency", UNSET)

        undo_on_live_traffic_failure = d.pop("undo_on_live_traffic_failure", UNSET)

        undo_on_latency_failure = d.pop("undo_on_latency_failure", UNSET)

        undo_on_health_failure = d.pop("undo_on_health_failure", UNSET)

        cutover_within_seconds = d.pop("cutover_within_seconds", UNSET)

        verify_before_cutover = d.pop("verify_before_cutover", UNSET)

        verify = d.pop("verify", UNSET)

        last_healthy = d.pop("last_healthy", UNSET)

        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        _alert_rule_id = d.pop("alert_rule_id", UNSET)
        alert_rule_id: UUID | Unset
        if isinstance(_alert_rule_id, Unset):
            alert_rule_id = UNSET
        else:
            alert_rule_id = UUID(_alert_rule_id)

        _expected_current_deployment_id = d.pop("expected_current_deployment_id", UNSET)
        expected_current_deployment_id: UUID | Unset
        if isinstance(_expected_current_deployment_id, Unset):
            expected_current_deployment_id = UNSET
        else:
            expected_current_deployment_id = UUID(_expected_current_deployment_id)

        promotion_attempt_id = d.pop("promotion_attempt_id", UNSET)

        _comparison_id = d.pop("comparison_id", UNSET)
        comparison_id: UUID | Unset
        if isinstance(_comparison_id, Unset):
            comparison_id = UNSET
        else:
            comparison_id = UUID(_comparison_id)

        restore_last_passing = d.pop("restore_last_passing", UNSET)

        reason = d.pop("reason", UNSET)

        acknowledge_releases = d.pop("acknowledge_releases", UNSET)

        restore_databases = d.pop("restore_databases", UNSET)

        _health_policy = d.pop("health_policy", UNSET)
        health_policy: DatabaseSwitchHealthPolicy | Unset
        if isinstance(_health_policy, Unset):
            health_policy = UNSET
        else:
            health_policy = DatabaseSwitchHealthPolicy.from_dict(_health_policy)

        restore_plan_hash = d.pop("restore_plan_hash", UNSET)

        rollback_request = cls(
            progressive=progressive,
            guard_regressions=guard_regressions,
            traffic_window_seconds=traffic_window_seconds,
            verify_live_traffic=verify_live_traffic,
            verify_latency=verify_latency,
            undo_on_live_traffic_failure=undo_on_live_traffic_failure,
            undo_on_latency_failure=undo_on_latency_failure,
            undo_on_health_failure=undo_on_health_failure,
            cutover_within_seconds=cutover_within_seconds,
            verify_before_cutover=verify_before_cutover,
            verify=verify,
            last_healthy=last_healthy,
            target_deployment_id=target_deployment_id,
            alert_rule_id=alert_rule_id,
            expected_current_deployment_id=expected_current_deployment_id,
            promotion_attempt_id=promotion_attempt_id,
            comparison_id=comparison_id,
            restore_last_passing=restore_last_passing,
            reason=reason,
            acknowledge_releases=acknowledge_releases,
            restore_databases=restore_databases,
            health_policy=health_policy,
            restore_plan_hash=restore_plan_hash,
        )

        rollback_request.additional_properties = d
        return rollback_request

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
