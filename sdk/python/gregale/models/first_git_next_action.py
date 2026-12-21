from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.first_git_next_action_arguments import FirstGitNextActionArguments


T = TypeVar("T", bound="FirstGitNextAction")


@_attrs_define
class FirstGitNextAction:
    """Use the parent operation_id with the indicated tool and flags. For approved activation also pass
    activation.review_token as activation_review. Actions confer no permissions.

    """

    id: str
    label: str
    actor: str
    requires_approval: bool
    traffic_effect: str
    tool: str | Unset = UNSET
    arguments: FirstGitNextActionArguments | Unset = UNSET
    deployment_id: str | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        label = self.label

        actor = self.actor

        requires_approval = self.requires_approval

        traffic_effect = self.traffic_effect

        tool = self.tool

        arguments: dict[str, Any] | Unset = UNSET
        if not isinstance(self.arguments, Unset):
            arguments = self.arguments.to_dict()

        deployment_id = self.deployment_id

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "label": label,
                "actor": actor,
                "requires_approval": requires_approval,
                "traffic_effect": traffic_effect,
            }
        )
        if tool is not UNSET:
            field_dict["tool"] = tool
        if arguments is not UNSET:
            field_dict["arguments"] = arguments
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.first_git_next_action_arguments import FirstGitNextActionArguments

        d = dict(src_dict)
        id = d.pop("id")

        label = d.pop("label")

        actor = d.pop("actor")

        requires_approval = d.pop("requires_approval")

        traffic_effect = d.pop("traffic_effect")

        tool = d.pop("tool", UNSET)

        _arguments = d.pop("arguments", UNSET)
        arguments: FirstGitNextActionArguments | Unset
        if isinstance(_arguments, Unset):
            arguments = UNSET
        else:
            arguments = FirstGitNextActionArguments.from_dict(_arguments)

        deployment_id = d.pop("deployment_id", UNSET)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        first_git_next_action = cls(
            id=id,
            label=label,
            actor=actor,
            requires_approval=requires_approval,
            traffic_effect=traffic_effect,
            tool=tool,
            arguments=arguments,
            deployment_id=deployment_id,
            expires_at=expires_at,
        )

        first_git_next_action.additional_properties = d
        return first_git_next_action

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
