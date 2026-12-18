from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollback_operation_status import RollbackOperationStatus, check_rollback_operation_status
from ..models.rollback_operation_trigger import RollbackOperationTrigger, check_rollback_operation_trigger
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.binding_check_finding import BindingCheckFinding
    from ..models.database_switch_verification import DatabaseSwitchVerification
    from ..models.promotion_serving_verification import PromotionServingVerification
    from ..models.rollback_cache_status import RollbackCacheStatus
    from ..models.rollback_live_traffic import RollbackLiveTraffic
    from ..models.rollback_pre_cutover_health import RollbackPreCutoverHealth
    from ..models.rollback_routing import RollbackRouting
    from ..models.rollback_stage import RollbackStage


T = TypeVar("T", bound="RollbackOperation")


@_attrs_define
class RollbackOperation:
    """Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback (manual,
    dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete, with
    recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for another
    operation.

    """

    id: UUID
    app_id: UUID
    scope: str
    target_deployment_id: UUID
    current_deployment_id: UUID
    status: RollbackOperationStatus
    service: bool
    created_at: datetime.datetime
    updated_at: datetime.datetime
    progressive: bool | Unset = UNSET
    """The target receives 10%, 50% and then 100% of traffic, subject to health and route budgets."""
    guard_regressions: bool | Unset = UNSET
    """Both partial splits require healthy comparisons against the predecessor."""
    traffic_window_seconds: int | Unset = UNSET
    """Optional 180-second fallback for sample-starved guarded splits. Requires progressive and guard_regressions
    when nonzero."""
    routing: RollbackRouting | Unset = UNSET
    """Gateway acknowledgement of one routing generation."""
    restoration: RollbackRouting | Unset = UNSET
    """Gateway acknowledgement of one routing generation."""
    stages: list[RollbackStage] | Unset = UNSET
    """Partial traffic splits in order. The operation stays ready until full cutover."""
    live_traffic: RollbackLiveTraffic | Unset = UNSET
    """Restored production route checks over two consecutive one-minute windows. Latency evidence identifies a
    breached route or the route closest to its p95 budget on success."""
    undo_on_live_traffic_failure: bool | Unset = UNSET
    """With live traffic verification, permit one protected undo after confirming a sustained 5xx breach on the
    same route again."""
    undo_on_latency_failure: bool | Unset = UNSET
    """Opt a guarded progressive rollback into one protected undo after a newer settled window confirms the same
    p95 breach and the predecessor met that route budget in both accepted 50% windows."""
    undo_on_health_failure: bool | Unset = UNSET
    """With verify, allow one protected undo after the first production verification fails with a confirmed 5xx
    from the target revision. Disabled by default."""
    auto_undo_status: str | Unset = UNSET
    """A pending decision can become started, blocked or skipped. If started, follow undo_operation_id for the
    separate undo result."""
    auto_undo_code: str | Unset = UNSET
    """Reason automatic undo is pending, skipped or blocked."""
    auto_undo_next_check_at: datetime.datetime | Unset = UNSET
    """Earliest time of the next p95 confirmation check while automatic undo is pending."""
    auto_undo_deadline: datetime.datetime | Unset = UNSET
    """Fixed deadline for p95 confirmation and the protected automatic undo cutover."""
    cutover_deadline: datetime.datetime | Unset = UNSET
    """Routing deadline, including partial stages for progressive rollbacks. Expiry yields status failed and code
    rollback_cutover_expired."""
    stopped_at: datetime.datetime | Unset = UNSET
    """When cancellation or deadline expiry stopped this operation before cutover."""
    cancelled_by: UUID | Unset = UNSET
    """Account that cancelled this rollback."""
    undo_of: UUID | Unset = UNSET
    undo_operation_id: UUID | Unset = UNSET
    undo_until: datetime.datetime | Unset = UNSET
    reason: str | Unset = UNSET
    code: str | Unset = UNSET
    blockers: list[BindingCheckFinding] | Unset = UNSET
    project_rollback_id: UUID | Unset = UNSET
    """Project operation holding this exact rollback for coordinated cutover."""
    completed_at: datetime.datetime | None | Unset = UNSET
    audit_id: str | Unset = UNSET
    promotion_attempt_id: str | Unset = UNSET
    """Failed promotion that supplied the original production GET."""
    comparison_id: UUID | Unset = UNSET
    """Comparison repair whose failed production GET is being verified on the restored predecessor."""
    restore_last_passing: bool | Unset = UNSET
    """The target was selected from a confirmed production regression boundary."""
    pre_cutover_health: RollbackPreCutoverHealth | Unset = UNSET
    """Attributed GET checks of the prepared revision while its traffic weight is zero. Routing requires fresh
    evidence for every saved path."""
    verification: DatabaseSwitchVerification | Unset = UNSET
    """The captured verification policy, current attempt, and bounded history of prior attempts."""
    verification_paths: list[str] | Unset = UNSET
    """Production GET paths captured at admission. Routing can be complete while verification is still checking."""
    verification_path: str | Unset = UNSET
    """App-relative GET checked against the restored release."""
    serving_verification: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    trigger: RollbackOperationTrigger | Unset = UNSET
    """What started a plain rollback or an automatic event-loss checked rollback."""
    recovery_ms: int | Unset = UNSET
    """Milliseconds from the plain rollback request until its target served. Present once a plain rollback is
    complete."""
    error: str | Unset = UNSET
    """Why a failed plain rollback did not restore the previous release; code carries the stable error code."""
    cache: RollbackCacheStatus | Unset = UNSET
    """Background cache work tied to the exact production rollback. The traffic switch completes independently."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app_id = str(self.app_id)

        scope = self.scope

        target_deployment_id = str(self.target_deployment_id)

        current_deployment_id = str(self.current_deployment_id)

        status: str = self.status

        service = self.service

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        progressive = self.progressive

        guard_regressions = self.guard_regressions

        traffic_window_seconds = self.traffic_window_seconds

        routing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.routing, Unset):
            routing = self.routing.to_dict()

        restoration: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restoration, Unset):
            restoration = self.restoration.to_dict()

        stages: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.stages, Unset):
            stages = []
            for stages_item_data in self.stages:
                stages_item = stages_item_data.to_dict()
                stages.append(stages_item)

        live_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.live_traffic, Unset):
            live_traffic = self.live_traffic.to_dict()

        undo_on_live_traffic_failure = self.undo_on_live_traffic_failure

        undo_on_latency_failure = self.undo_on_latency_failure

        undo_on_health_failure = self.undo_on_health_failure

        auto_undo_status = self.auto_undo_status

        auto_undo_code = self.auto_undo_code

        auto_undo_next_check_at: str | Unset = UNSET
        if not isinstance(self.auto_undo_next_check_at, Unset):
            auto_undo_next_check_at = self.auto_undo_next_check_at.isoformat()

        auto_undo_deadline: str | Unset = UNSET
        if not isinstance(self.auto_undo_deadline, Unset):
            auto_undo_deadline = self.auto_undo_deadline.isoformat()

        cutover_deadline: str | Unset = UNSET
        if not isinstance(self.cutover_deadline, Unset):
            cutover_deadline = self.cutover_deadline.isoformat()

        stopped_at: str | Unset = UNSET
        if not isinstance(self.stopped_at, Unset):
            stopped_at = self.stopped_at.isoformat()

        cancelled_by: str | Unset = UNSET
        if not isinstance(self.cancelled_by, Unset):
            cancelled_by = str(self.cancelled_by)

        undo_of: str | Unset = UNSET
        if not isinstance(self.undo_of, Unset):
            undo_of = str(self.undo_of)

        undo_operation_id: str | Unset = UNSET
        if not isinstance(self.undo_operation_id, Unset):
            undo_operation_id = str(self.undo_operation_id)

        undo_until: str | Unset = UNSET
        if not isinstance(self.undo_until, Unset):
            undo_until = self.undo_until.isoformat()

        reason = self.reason

        code = self.code

        blockers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.blockers, Unset):
            blockers = []
            for blockers_item_data in self.blockers:
                blockers_item = blockers_item_data.to_dict()
                blockers.append(blockers_item)

        project_rollback_id: str | Unset = UNSET
        if not isinstance(self.project_rollback_id, Unset):
            project_rollback_id = str(self.project_rollback_id)

        completed_at: None | str | Unset
        if isinstance(self.completed_at, Unset):
            completed_at = UNSET
        elif isinstance(self.completed_at, datetime.datetime):
            completed_at = self.completed_at.isoformat()
        else:
            completed_at = self.completed_at

        audit_id = self.audit_id

        promotion_attempt_id = self.promotion_attempt_id

        comparison_id: str | Unset = UNSET
        if not isinstance(self.comparison_id, Unset):
            comparison_id = str(self.comparison_id)

        restore_last_passing = self.restore_last_passing

        pre_cutover_health: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pre_cutover_health, Unset):
            pre_cutover_health = self.pre_cutover_health.to_dict()

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        verification_paths: list[str] | Unset = UNSET
        if not isinstance(self.verification_paths, Unset):
            verification_paths = self.verification_paths

        verification_path = self.verification_path

        serving_verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.serving_verification, Unset):
            serving_verification = self.serving_verification.to_dict()

        trigger: str | Unset = UNSET
        if not isinstance(self.trigger, Unset):
            trigger = self.trigger

        recovery_ms = self.recovery_ms

        error = self.error

        cache: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cache, Unset):
            cache = self.cache.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app_id": app_id,
                "scope": scope,
                "target_deployment_id": target_deployment_id,
                "current_deployment_id": current_deployment_id,
                "status": status,
                "service": service,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if progressive is not UNSET:
            field_dict["progressive"] = progressive
        if guard_regressions is not UNSET:
            field_dict["guard_regressions"] = guard_regressions
        if traffic_window_seconds is not UNSET:
            field_dict["traffic_window_seconds"] = traffic_window_seconds
        if routing is not UNSET:
            field_dict["routing"] = routing
        if restoration is not UNSET:
            field_dict["restoration"] = restoration
        if stages is not UNSET:
            field_dict["stages"] = stages
        if live_traffic is not UNSET:
            field_dict["live_traffic"] = live_traffic
        if undo_on_live_traffic_failure is not UNSET:
            field_dict["undo_on_live_traffic_failure"] = undo_on_live_traffic_failure
        if undo_on_latency_failure is not UNSET:
            field_dict["undo_on_latency_failure"] = undo_on_latency_failure
        if undo_on_health_failure is not UNSET:
            field_dict["undo_on_health_failure"] = undo_on_health_failure
        if auto_undo_status is not UNSET:
            field_dict["auto_undo_status"] = auto_undo_status
        if auto_undo_code is not UNSET:
            field_dict["auto_undo_code"] = auto_undo_code
        if auto_undo_next_check_at is not UNSET:
            field_dict["auto_undo_next_check_at"] = auto_undo_next_check_at
        if auto_undo_deadline is not UNSET:
            field_dict["auto_undo_deadline"] = auto_undo_deadline
        if cutover_deadline is not UNSET:
            field_dict["cutover_deadline"] = cutover_deadline
        if stopped_at is not UNSET:
            field_dict["stopped_at"] = stopped_at
        if cancelled_by is not UNSET:
            field_dict["cancelled_by"] = cancelled_by
        if undo_of is not UNSET:
            field_dict["undo_of"] = undo_of
        if undo_operation_id is not UNSET:
            field_dict["undo_operation_id"] = undo_operation_id
        if undo_until is not UNSET:
            field_dict["undo_until"] = undo_until
        if reason is not UNSET:
            field_dict["reason"] = reason
        if code is not UNSET:
            field_dict["code"] = code
        if blockers is not UNSET:
            field_dict["blockers"] = blockers
        if project_rollback_id is not UNSET:
            field_dict["project_rollback_id"] = project_rollback_id
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if audit_id is not UNSET:
            field_dict["audit_id"] = audit_id
        if promotion_attempt_id is not UNSET:
            field_dict["promotion_attempt_id"] = promotion_attempt_id
        if comparison_id is not UNSET:
            field_dict["comparison_id"] = comparison_id
        if restore_last_passing is not UNSET:
            field_dict["restore_last_passing"] = restore_last_passing
        if pre_cutover_health is not UNSET:
            field_dict["pre_cutover_health"] = pre_cutover_health
        if verification is not UNSET:
            field_dict["verification"] = verification
        if verification_paths is not UNSET:
            field_dict["verification_paths"] = verification_paths
        if verification_path is not UNSET:
            field_dict["verification_path"] = verification_path
        if serving_verification is not UNSET:
            field_dict["serving_verification"] = serving_verification
        if trigger is not UNSET:
            field_dict["trigger"] = trigger
        if recovery_ms is not UNSET:
            field_dict["recovery_ms"] = recovery_ms
        if error is not UNSET:
            field_dict["error"] = error
        if cache is not UNSET:
            field_dict["cache"] = cache

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.binding_check_finding import BindingCheckFinding
        from ..models.database_switch_verification import DatabaseSwitchVerification
        from ..models.promotion_serving_verification import PromotionServingVerification
        from ..models.rollback_cache_status import RollbackCacheStatus
        from ..models.rollback_live_traffic import RollbackLiveTraffic
        from ..models.rollback_pre_cutover_health import RollbackPreCutoverHealth
        from ..models.rollback_routing import RollbackRouting
        from ..models.rollback_stage import RollbackStage

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        current_deployment_id = UUID(d.pop("current_deployment_id"))

        status = check_rollback_operation_status(d.pop("status"))

        service = d.pop("service")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        progressive = d.pop("progressive", UNSET)

        guard_regressions = d.pop("guard_regressions", UNSET)

        traffic_window_seconds = d.pop("traffic_window_seconds", UNSET)

        _routing = d.pop("routing", UNSET)
        routing: RollbackRouting | Unset
        if isinstance(_routing, Unset):
            routing = UNSET
        else:
            routing = RollbackRouting.from_dict(_routing)

        _restoration = d.pop("restoration", UNSET)
        restoration: RollbackRouting | Unset
        if isinstance(_restoration, Unset):
            restoration = UNSET
        else:
            restoration = RollbackRouting.from_dict(_restoration)

        _stages = d.pop("stages", UNSET)
        stages: list[RollbackStage] | Unset = UNSET
        if _stages is not UNSET:
            stages = []
            for stages_item_data in _stages:
                stages_item = RollbackStage.from_dict(stages_item_data)

                stages.append(stages_item)

        _live_traffic = d.pop("live_traffic", UNSET)
        live_traffic: RollbackLiveTraffic | Unset
        if isinstance(_live_traffic, Unset):
            live_traffic = UNSET
        else:
            live_traffic = RollbackLiveTraffic.from_dict(_live_traffic)

        undo_on_live_traffic_failure = d.pop("undo_on_live_traffic_failure", UNSET)

        undo_on_latency_failure = d.pop("undo_on_latency_failure", UNSET)

        undo_on_health_failure = d.pop("undo_on_health_failure", UNSET)

        auto_undo_status = d.pop("auto_undo_status", UNSET)

        auto_undo_code = d.pop("auto_undo_code", UNSET)

        _auto_undo_next_check_at = d.pop("auto_undo_next_check_at", UNSET)
        auto_undo_next_check_at: datetime.datetime | Unset
        if isinstance(_auto_undo_next_check_at, Unset):
            auto_undo_next_check_at = UNSET
        else:
            auto_undo_next_check_at = datetime.datetime.fromisoformat(_auto_undo_next_check_at)

        _auto_undo_deadline = d.pop("auto_undo_deadline", UNSET)
        auto_undo_deadline: datetime.datetime | Unset
        if isinstance(_auto_undo_deadline, Unset):
            auto_undo_deadline = UNSET
        else:
            auto_undo_deadline = datetime.datetime.fromisoformat(_auto_undo_deadline)

        _cutover_deadline = d.pop("cutover_deadline", UNSET)
        cutover_deadline: datetime.datetime | Unset
        if isinstance(_cutover_deadline, Unset):
            cutover_deadline = UNSET
        else:
            cutover_deadline = datetime.datetime.fromisoformat(_cutover_deadline)

        _stopped_at = d.pop("stopped_at", UNSET)
        stopped_at: datetime.datetime | Unset
        if isinstance(_stopped_at, Unset):
            stopped_at = UNSET
        else:
            stopped_at = datetime.datetime.fromisoformat(_stopped_at)

        _cancelled_by = d.pop("cancelled_by", UNSET)
        cancelled_by: UUID | Unset
        if isinstance(_cancelled_by, Unset):
            cancelled_by = UNSET
        else:
            cancelled_by = UUID(_cancelled_by)

        _undo_of = d.pop("undo_of", UNSET)
        undo_of: UUID | Unset
        if isinstance(_undo_of, Unset):
            undo_of = UNSET
        else:
            undo_of = UUID(_undo_of)

        _undo_operation_id = d.pop("undo_operation_id", UNSET)
        undo_operation_id: UUID | Unset
        if isinstance(_undo_operation_id, Unset):
            undo_operation_id = UNSET
        else:
            undo_operation_id = UUID(_undo_operation_id)

        _undo_until = d.pop("undo_until", UNSET)
        undo_until: datetime.datetime | Unset
        if isinstance(_undo_until, Unset):
            undo_until = UNSET
        else:
            undo_until = datetime.datetime.fromisoformat(_undo_until)

        reason = d.pop("reason", UNSET)

        code = d.pop("code", UNSET)

        _blockers = d.pop("blockers", UNSET)
        blockers: list[BindingCheckFinding] | Unset = UNSET
        if _blockers is not UNSET:
            blockers = []
            for blockers_item_data in _blockers:
                blockers_item = BindingCheckFinding.from_dict(blockers_item_data)

                blockers.append(blockers_item)

        _project_rollback_id = d.pop("project_rollback_id", UNSET)
        project_rollback_id: UUID | Unset
        if isinstance(_project_rollback_id, Unset):
            project_rollback_id = UNSET
        else:
            project_rollback_id = UUID(_project_rollback_id)

        def _parse_completed_at(data: object) -> datetime.datetime | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                completed_at_type_0 = datetime.datetime.fromisoformat(data)

                return completed_at_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None | Unset, data)

        completed_at = _parse_completed_at(d.pop("completed_at", UNSET))

        audit_id = d.pop("audit_id", UNSET)

        promotion_attempt_id = d.pop("promotion_attempt_id", UNSET)

        _comparison_id = d.pop("comparison_id", UNSET)
        comparison_id: UUID | Unset
        if isinstance(_comparison_id, Unset):
            comparison_id = UNSET
        else:
            comparison_id = UUID(_comparison_id)

        restore_last_passing = d.pop("restore_last_passing", UNSET)

        _pre_cutover_health = d.pop("pre_cutover_health", UNSET)
        pre_cutover_health: RollbackPreCutoverHealth | Unset
        if isinstance(_pre_cutover_health, Unset):
            pre_cutover_health = UNSET
        else:
            pre_cutover_health = RollbackPreCutoverHealth.from_dict(_pre_cutover_health)

        _verification = d.pop("verification", UNSET)
        verification: DatabaseSwitchVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = DatabaseSwitchVerification.from_dict(_verification)

        verification_paths = cast(list[str], d.pop("verification_paths", UNSET))

        verification_path = d.pop("verification_path", UNSET)

        _serving_verification = d.pop("serving_verification", UNSET)
        serving_verification: PromotionServingVerification | Unset
        if isinstance(_serving_verification, Unset):
            serving_verification = UNSET
        else:
            serving_verification = PromotionServingVerification.from_dict(_serving_verification)

        _trigger = d.pop("trigger", UNSET)
        trigger: RollbackOperationTrigger | Unset
        if isinstance(_trigger, Unset):
            trigger = UNSET
        else:
            trigger = check_rollback_operation_trigger(_trigger)

        recovery_ms = d.pop("recovery_ms", UNSET)

        error = d.pop("error", UNSET)

        _cache = d.pop("cache", UNSET)
        cache: RollbackCacheStatus | Unset
        if isinstance(_cache, Unset):
            cache = UNSET
        else:
            cache = RollbackCacheStatus.from_dict(_cache)

        rollback_operation = cls(
            id=id,
            app_id=app_id,
            scope=scope,
            target_deployment_id=target_deployment_id,
            current_deployment_id=current_deployment_id,
            status=status,
            service=service,
            created_at=created_at,
            updated_at=updated_at,
            progressive=progressive,
            guard_regressions=guard_regressions,
            traffic_window_seconds=traffic_window_seconds,
            routing=routing,
            restoration=restoration,
            stages=stages,
            live_traffic=live_traffic,
            undo_on_live_traffic_failure=undo_on_live_traffic_failure,
            undo_on_latency_failure=undo_on_latency_failure,
            undo_on_health_failure=undo_on_health_failure,
            auto_undo_status=auto_undo_status,
            auto_undo_code=auto_undo_code,
            auto_undo_next_check_at=auto_undo_next_check_at,
            auto_undo_deadline=auto_undo_deadline,
            cutover_deadline=cutover_deadline,
            stopped_at=stopped_at,
            cancelled_by=cancelled_by,
            undo_of=undo_of,
            undo_operation_id=undo_operation_id,
            undo_until=undo_until,
            reason=reason,
            code=code,
            blockers=blockers,
            project_rollback_id=project_rollback_id,
            completed_at=completed_at,
            audit_id=audit_id,
            promotion_attempt_id=promotion_attempt_id,
            comparison_id=comparison_id,
            restore_last_passing=restore_last_passing,
            pre_cutover_health=pre_cutover_health,
            verification=verification,
            verification_paths=verification_paths,
            verification_path=verification_path,
            serving_verification=serving_verification,
            trigger=trigger,
            recovery_ms=recovery_ms,
            error=error,
            cache=cache,
        )

        rollback_operation.additional_properties = d
        return rollback_operation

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
