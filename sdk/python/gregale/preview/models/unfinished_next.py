from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.unfinished_next_action import UnfinishedNextAction, check_unfinished_next_action
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.unfinished_next_arguments import UnfinishedNextArguments


T = TypeVar("T", bound="UnfinishedNext")


@_attrs_define
class UnfinishedNext:
    """The step that continues an unfinished item."""

    action: UnfinishedNextAction
    """Clients map the action to their own command or tool. New actions may be added; treat unknown ones as
    inspect. A person gives an approve decision on the page in url."""
    label: str | Unset = UNSET
    url: str | Unset = UNSET
    """Page where a person takes the step, such as an approval page."""
    arguments: UnfinishedNextArguments | Unset = UNSET
    """Flags the step passes back, for a first Git preview the continue flags."""
    requires_approval: bool | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        action: str = self.action

        label = self.label

        url = self.url

        arguments: dict[str, Any] | Unset = UNSET
        if not isinstance(self.arguments, Unset):
            arguments = self.arguments.to_dict()

        requires_approval = self.requires_approval

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "action": action,
            }
        )
        if label is not UNSET:
            field_dict["label"] = label
        if url is not UNSET:
            field_dict["url"] = url
        if arguments is not UNSET:
            field_dict["arguments"] = arguments
        if requires_approval is not UNSET:
            field_dict["requires_approval"] = requires_approval
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.unfinished_next_arguments import UnfinishedNextArguments

        d = dict(src_dict)
        action = check_unfinished_next_action(d.pop("action"))

        label = d.pop("label", UNSET)

        url = d.pop("url", UNSET)

        _arguments = d.pop("arguments", UNSET)
        arguments: UnfinishedNextArguments | Unset
        if isinstance(_arguments, Unset):
            arguments = UNSET
        else:
            arguments = UnfinishedNextArguments.from_dict(_arguments)

        requires_approval = d.pop("requires_approval", UNSET)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        unfinished_next = cls(
            action=action,
            label=label,
            url=url,
            arguments=arguments,
            requires_approval=requires_approval,
            expires_at=expires_at,
        )

        unfinished_next.additional_properties = d
        return unfinished_next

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
