from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.set_preview_tester_request_automatic import (
    SetPreviewTesterRequestAutomatic,
    check_set_preview_tester_request_automatic,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_tester_login import PreviewTesterLogin


T = TypeVar("T", bound="SetPreviewTesterRequest")


@_attrs_define
class SetPreviewTesterRequest:
    """How an agent tests the previews of an app."""

    integration_id: str
    """The account's own AI integration, which pays for the model."""
    model: str
    tasks: list[str] | Unset = UNSET
    """What a customer does in the app. Without any, the agent explores what the pull request changed."""
    automatic: SetPreviewTesterRequestAutomatic | Unset = "off"
    """When previews are tested by themselves: never, once per pull request, or after every push."""
    max_steps: int | Unset = 60
    logins: list[PreviewTesterLogin] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        integration_id = self.integration_id

        model = self.model

        tasks: list[str] | Unset = UNSET
        if not isinstance(self.tasks, Unset):
            tasks = self.tasks

        automatic: str | Unset = UNSET
        if not isinstance(self.automatic, Unset):
            automatic = self.automatic

        max_steps = self.max_steps

        logins: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.logins, Unset):
            logins = []
            for logins_item_data in self.logins:
                logins_item = logins_item_data.to_dict()
                logins.append(logins_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "integration_id": integration_id,
                "model": model,
            }
        )
        if tasks is not UNSET:
            field_dict["tasks"] = tasks
        if automatic is not UNSET:
            field_dict["automatic"] = automatic
        if max_steps is not UNSET:
            field_dict["max_steps"] = max_steps
        if logins is not UNSET:
            field_dict["logins"] = logins

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_tester_login import PreviewTesterLogin

        d = dict(src_dict)
        integration_id = d.pop("integration_id")

        model = d.pop("model")

        tasks = cast(list[str], d.pop("tasks", UNSET))

        _automatic = d.pop("automatic", UNSET)
        automatic: SetPreviewTesterRequestAutomatic | Unset
        if isinstance(_automatic, Unset):
            automatic = UNSET
        else:
            automatic = check_set_preview_tester_request_automatic(_automatic)

        max_steps = d.pop("max_steps", UNSET)

        _logins = d.pop("logins", UNSET)
        logins: list[PreviewTesterLogin] | Unset = UNSET
        if _logins is not UNSET:
            logins = []
            for logins_item_data in _logins:
                logins_item = PreviewTesterLogin.from_dict(logins_item_data)

                logins.append(logins_item)

        set_preview_tester_request = cls(
            integration_id=integration_id,
            model=model,
            tasks=tasks,
            automatic=automatic,
            max_steps=max_steps,
            logins=logins,
        )

        set_preview_tester_request.additional_properties = d
        return set_preview_tester_request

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
