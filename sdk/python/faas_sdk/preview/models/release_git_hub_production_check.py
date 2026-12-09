from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_git_hub_workflow_delivery import ReleaseGitHubWorkflowDelivery


T = TypeVar("T", bound="ReleaseGitHubProductionCheck")


@_attrs_define
class ReleaseGitHubProductionCheck:
    """The GitHub check associated with verification of a production release."""

    status: str
    message: str
    url: str | Unset = UNSET
    workflow_delivery: ReleaseGitHubWorkflowDelivery | Unset = UNSET
    """The saved delivery status for a release verification workflow."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        message = self.message

        url = self.url

        workflow_delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.workflow_delivery, Unset):
            workflow_delivery = self.workflow_delivery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "message": message,
            }
        )
        if url is not UNSET:
            field_dict["url"] = url
        if workflow_delivery is not UNSET:
            field_dict["workflow_delivery"] = workflow_delivery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_git_hub_workflow_delivery import ReleaseGitHubWorkflowDelivery

        d = dict(src_dict)
        status = d.pop("status")

        message = d.pop("message")

        url = d.pop("url", UNSET)

        _workflow_delivery = d.pop("workflow_delivery", UNSET)
        workflow_delivery: ReleaseGitHubWorkflowDelivery | Unset
        if isinstance(_workflow_delivery, Unset):
            workflow_delivery = UNSET
        else:
            workflow_delivery = ReleaseGitHubWorkflowDelivery.from_dict(_workflow_delivery)

        release_git_hub_production_check = cls(
            status=status,
            message=message,
            url=url,
            workflow_delivery=workflow_delivery,
        )

        release_git_hub_production_check.additional_properties = d
        return release_git_hub_production_check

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
