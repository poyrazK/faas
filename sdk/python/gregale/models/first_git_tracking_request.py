from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="FirstGitTrackingRequest")


@_attrs_define
class FirstGitTrackingRequest:
    """Selectors and approval for enabling or following production pushes from the first connected repository."""

    operation_id: str
    review_token: str | Unset = UNSET
    commit_sha: str | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = self.operation_id

        review_token = self.review_token

        commit_sha = self.commit_sha

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
            }
        )
        if review_token is not UNSET:
            field_dict["review_token"] = review_token
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        operation_id = d.pop("operation_id")

        review_token = d.pop("review_token", UNSET)

        commit_sha = d.pop("commit_sha", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        first_git_tracking_request = cls(
            operation_id=operation_id,
            review_token=review_token,
            commit_sha=commit_sha,
            deployment_id=deployment_id,
        )

        first_git_tracking_request.additional_properties = d
        return first_git_tracking_request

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
