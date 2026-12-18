from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AppRollbackProtection")


@_attrs_define
class AppRollbackProtection:
    """The manual, automatic, and undo retention deadlines for a rollback target and its retained layer size."""

    deployment_id: UUID
    manual_until: datetime.datetime
    layer_bytes: int
    automatic_until: datetime.datetime | Unset = UNSET
    undo_until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        manual_until = self.manual_until.isoformat()

        layer_bytes = self.layer_bytes

        automatic_until: str | Unset = UNSET
        if not isinstance(self.automatic_until, Unset):
            automatic_until = self.automatic_until.isoformat()

        undo_until: str | Unset = UNSET
        if not isinstance(self.undo_until, Unset):
            undo_until = self.undo_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "manual_until": manual_until,
                "layer_bytes": layer_bytes,
            }
        )
        if automatic_until is not UNSET:
            field_dict["automatic_until"] = automatic_until
        if undo_until is not UNSET:
            field_dict["undo_until"] = undo_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        manual_until = datetime.datetime.fromisoformat(d.pop("manual_until"))

        layer_bytes = d.pop("layer_bytes")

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

        app_rollback_protection = cls(
            deployment_id=deployment_id,
            manual_until=manual_until,
            layer_bytes=layer_bytes,
            automatic_until=automatic_until,
            undo_until=undo_until,
        )

        app_rollback_protection.additional_properties = d
        return app_rollback_protection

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
