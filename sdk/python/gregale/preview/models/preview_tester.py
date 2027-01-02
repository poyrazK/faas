from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_tester_automatic import PreviewTesterAutomatic, check_preview_tester_automatic
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_tester_login import PreviewTesterLogin


T = TypeVar("T", bound="PreviewTester")


@_attrs_define
class PreviewTester:
    """The saved settings of an agent that tests previews."""

    app: str
    enabled: bool
    tasks: list[str]
    automatic: PreviewTesterAutomatic
    integration_id: str | Unset = UNSET
    model: str | Unset = UNSET
    max_steps: int | Unset = UNSET
    logins: list[PreviewTesterLogin] | Unset = UNSET
    updated_by: str | Unset = UNSET
    updated_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        enabled = self.enabled

        tasks = self.tasks

        automatic: str = self.automatic

        integration_id = self.integration_id

        model = self.model

        max_steps = self.max_steps

        logins: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.logins, Unset):
            logins = []
            for logins_item_data in self.logins:
                logins_item = logins_item_data.to_dict()
                logins.append(logins_item)

        updated_by = self.updated_by

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "enabled": enabled,
                "tasks": tasks,
                "automatic": automatic,
            }
        )
        if integration_id is not UNSET:
            field_dict["integration_id"] = integration_id
        if model is not UNSET:
            field_dict["model"] = model
        if max_steps is not UNSET:
            field_dict["max_steps"] = max_steps
        if logins is not UNSET:
            field_dict["logins"] = logins
        if updated_by is not UNSET:
            field_dict["updated_by"] = updated_by
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_tester_login import PreviewTesterLogin

        d = dict(src_dict)
        app = d.pop("app")

        enabled = d.pop("enabled")

        tasks = cast(list[str], d.pop("tasks"))

        automatic = check_preview_tester_automatic(d.pop("automatic"))

        integration_id = d.pop("integration_id", UNSET)

        model = d.pop("model", UNSET)

        max_steps = d.pop("max_steps", UNSET)

        _logins = d.pop("logins", UNSET)
        logins: list[PreviewTesterLogin] | Unset = UNSET
        if _logins is not UNSET:
            logins = []
            for logins_item_data in _logins:
                logins_item = PreviewTesterLogin.from_dict(logins_item_data)

                logins.append(logins_item)

        updated_by = d.pop("updated_by", UNSET)

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        preview_tester = cls(
            app=app,
            enabled=enabled,
            tasks=tasks,
            automatic=automatic,
            integration_id=integration_id,
            model=model,
            max_steps=max_steps,
            logins=logins,
            updated_by=updated_by,
            updated_at=updated_at,
        )

        preview_tester.additional_properties = d
        return preview_tester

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
