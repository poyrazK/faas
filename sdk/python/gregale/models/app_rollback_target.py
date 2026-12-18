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


T = TypeVar("T", bound="AppRollbackTarget")


@_attrs_define
class AppRollbackTarget:
    """A candidate revision with its latest known production health, retention, readiness, and blockers."""

    deployment_id: UUID
    layer_bytes: int
    revision: int
    health: str
    """Historical production health, one of healthy, failed, stale or unknown."""
    ready: bool
    manual_until: datetime.datetime | Unset = UNSET
    automatic_until: datetime.datetime | Unset = UNSET
    undo_until: datetime.datetime | Unset = UNSET
    observed_at: datetime.datetime | Unset = UNSET
    source: str | Unset = UNSET
    blocker_code: str | Unset = UNSET
    blocker: str | Unset = UNSET
    warnings: list[BindingCheckFinding] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        layer_bytes = self.layer_bytes

        revision = self.revision

        health = self.health

        ready = self.ready

        manual_until: str | Unset = UNSET
        if not isinstance(self.manual_until, Unset):
            manual_until = self.manual_until.isoformat()

        automatic_until: str | Unset = UNSET
        if not isinstance(self.automatic_until, Unset):
            automatic_until = self.automatic_until.isoformat()

        undo_until: str | Unset = UNSET
        if not isinstance(self.undo_until, Unset):
            undo_until = self.undo_until.isoformat()

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        source = self.source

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
                "deployment_id": deployment_id,
                "layer_bytes": layer_bytes,
                "revision": revision,
                "health": health,
                "ready": ready,
            }
        )
        if manual_until is not UNSET:
            field_dict["manual_until"] = manual_until
        if automatic_until is not UNSET:
            field_dict["automatic_until"] = automatic_until
        if undo_until is not UNSET:
            field_dict["undo_until"] = undo_until
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if source is not UNSET:
            field_dict["source"] = source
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
        deployment_id = UUID(d.pop("deployment_id"))

        layer_bytes = d.pop("layer_bytes")

        revision = d.pop("revision")

        health = d.pop("health")

        ready = d.pop("ready")

        _manual_until = d.pop("manual_until", UNSET)
        manual_until: datetime.datetime | Unset
        if isinstance(_manual_until, Unset):
            manual_until = UNSET
        else:
            manual_until = datetime.datetime.fromisoformat(_manual_until)

        _automatic_until = d.pop("automatic_until", UNSET)
        automatic_until: datetime.datetime | Unset
        if isinstance(_automatic_until, Unset):
            automatic_until = UNSET
        else:
            automatic_until = datetime.datetime.fromisoformat(_automatic_until)

        _undo_until = d.pop("undo_until", UNSET)
        undo_until: datetime.datetime | Unset
        if isinstance(_undo_until, Unset):
            undo_until = UNSET
        else:
            undo_until = datetime.datetime.fromisoformat(_undo_until)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        source = d.pop("source", UNSET)

        blocker_code = d.pop("blocker_code", UNSET)

        blocker = d.pop("blocker", UNSET)

        _warnings = d.pop("warnings", UNSET)
        warnings: list[BindingCheckFinding] | Unset = UNSET
        if _warnings is not UNSET:
            warnings = []
            for warnings_item_data in _warnings:
                warnings_item = BindingCheckFinding.from_dict(warnings_item_data)

                warnings.append(warnings_item)

        app_rollback_target = cls(
            deployment_id=deployment_id,
            layer_bytes=layer_bytes,
            revision=revision,
            health=health,
            ready=ready,
            manual_until=manual_until,
            automatic_until=automatic_until,
            undo_until=undo_until,
            observed_at=observed_at,
            source=source,
            blocker_code=blocker_code,
            blocker=blocker,
            warnings=warnings,
        )

        app_rollback_target.additional_properties = d
        return app_rollback_target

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
