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
    from ..models.promotion_serving_verification import PromotionServingVerification
    from ..models.rollback_cache_status import RollbackCacheStatus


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
        from ..models.promotion_serving_verification import PromotionServingVerification
        from ..models.rollback_cache_status import RollbackCacheStatus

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
            reason=reason,
            code=code,
            blockers=blockers,
            project_rollback_id=project_rollback_id,
            completed_at=completed_at,
            audit_id=audit_id,
            promotion_attempt_id=promotion_attempt_id,
            comparison_id=comparison_id,
            restore_last_passing=restore_last_passing,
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
