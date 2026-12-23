from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.binding_check_finding import BindingCheckFinding


T = TypeVar("T", bound="AppRollbackUndoPreview")


@_attrs_define
class AppRollbackUndoPreview:
    """The deployment pair, artifact size, deadline, and blockers for an undo of a committed rollback."""

    operation_id: UUID
    app_id: UUID
    current_deployment_id: UUID
    target_deployment_id: UUID
    ready: bool
    audit_id: str | Unset = UNSET
    current_revision: int | Unset = UNSET
    target_revision: int | Unset = UNSET
    undo_until: datetime.datetime | Unset = UNSET
    undo_operation_id: UUID | Unset = UNSET
    layer_bytes: int | Unset = UNSET
    blocker_code: str | Unset = UNSET
    blocker: str | Unset = UNSET
    warnings: list[BindingCheckFinding] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = str(self.operation_id)

        app_id = str(self.app_id)

        current_deployment_id = str(self.current_deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        ready = self.ready

        audit_id = self.audit_id

        current_revision = self.current_revision

        target_revision = self.target_revision

        undo_until: str | Unset = UNSET
        if not isinstance(self.undo_until, Unset):
            undo_until = self.undo_until.isoformat()

        undo_operation_id: str | Unset = UNSET
        if not isinstance(self.undo_operation_id, Unset):
            undo_operation_id = str(self.undo_operation_id)

        layer_bytes = self.layer_bytes

        blocker_code = self.blocker_code

        blocker = self.blocker

        warnings: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.warnings, Unset):
            warnings = []
            for warnings_item_data in self.warnings:
                warnings_item = warnings_item_data.to_dict()
                warnings.append(warnings_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
                "app_id": app_id,
                "current_deployment_id": current_deployment_id,
                "target_deployment_id": target_deployment_id,
                "ready": ready,
            }
        )
        if audit_id is not UNSET:
            field_dict["audit_id"] = audit_id
        if current_revision is not UNSET:
            field_dict["current_revision"] = current_revision
        if target_revision is not UNSET:
            field_dict["target_revision"] = target_revision
        if undo_until is not UNSET:
            field_dict["undo_until"] = undo_until
        if undo_operation_id is not UNSET:
            field_dict["undo_operation_id"] = undo_operation_id
        if layer_bytes is not UNSET:
            field_dict["layer_bytes"] = layer_bytes
        if blocker_code is not UNSET:
            field_dict["blocker_code"] = blocker_code
        if blocker is not UNSET:
            field_dict["blocker"] = blocker
        if warnings is not UNSET:
            field_dict["warnings"] = warnings

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.binding_check_finding import BindingCheckFinding

        d = dict(src_dict)
        operation_id = UUID(d.pop("operation_id"))

        app_id = UUID(d.pop("app_id"))

        current_deployment_id = UUID(d.pop("current_deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        ready = d.pop("ready")

        audit_id = d.pop("audit_id", UNSET)

        current_revision = d.pop("current_revision", UNSET)

        target_revision = d.pop("target_revision", UNSET)

        _undo_until = d.pop("undo_until", UNSET)
        undo_until: datetime.datetime | Unset
        if isinstance(_undo_until, Unset):
            undo_until = UNSET
        else:
            undo_until = datetime.datetime.fromisoformat(_undo_until)

        _undo_operation_id = d.pop("undo_operation_id", UNSET)
        undo_operation_id: UUID | Unset
        if isinstance(_undo_operation_id, Unset):
            undo_operation_id = UNSET
        else:
            undo_operation_id = UUID(_undo_operation_id)

        layer_bytes = d.pop("layer_bytes", UNSET)

        blocker_code = d.pop("blocker_code", UNSET)

        blocker = d.pop("blocker", UNSET)

        _warnings = d.pop("warnings", UNSET)
        warnings: list[BindingCheckFinding] | Unset = UNSET
        if _warnings is not UNSET:
            warnings = []
            for warnings_item_data in _warnings:
                warnings_item = BindingCheckFinding.from_dict(warnings_item_data)

                warnings.append(warnings_item)

        app_rollback_undo_preview = cls(
            operation_id=operation_id,
            app_id=app_id,
            current_deployment_id=current_deployment_id,
            target_deployment_id=target_deployment_id,
            ready=ready,
            audit_id=audit_id,
            current_revision=current_revision,
            target_revision=target_revision,
            undo_until=undo_until,
            undo_operation_id=undo_operation_id,
            layer_bytes=layer_bytes,
            blocker_code=blocker_code,
            blocker=blocker,
            warnings=warnings,
        )

        app_rollback_undo_preview.additional_properties = d
        return app_rollback_undo_preview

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
