from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.git_hub_push_run_failure import GitHubPushRunFailure


T = TypeVar("T", bound="GitHubPushActionsRun")


@_attrs_define
class GitHubPushActionsRun:
    """Details of the GitHub Actions run tied to the selected push."""

    id: str
    attempt: str
    status: str
    url: str
    """GitHub link for this exact workflow attempt."""
    workflow: str | Unset = UNSET
    conclusion: str | Unset = UNSET
    failure: GitHubPushRunFailure | Unset = UNSET
    """Available job evidence from the selected failed GitHub Actions attempt."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        attempt = self.attempt

        status = self.status

        url = self.url

        workflow = self.workflow

        conclusion = self.conclusion

        failure: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failure, Unset):
            failure = self.failure.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "attempt": attempt,
                "status": status,
                "url": url,
            }
        )
        if workflow is not UNSET:
            field_dict["workflow"] = workflow
        if conclusion is not UNSET:
            field_dict["conclusion"] = conclusion
        if failure is not UNSET:
            field_dict["failure"] = failure

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.git_hub_push_run_failure import GitHubPushRunFailure

        d = dict(src_dict)
        id = d.pop("id")

        attempt = d.pop("attempt")

        status = d.pop("status")

        url = d.pop("url")

        workflow = d.pop("workflow", UNSET)

        conclusion = d.pop("conclusion", UNSET)

        _failure = d.pop("failure", UNSET)
        failure: GitHubPushRunFailure | Unset
        if isinstance(_failure, Unset):
            failure = UNSET
        else:
            failure = GitHubPushRunFailure.from_dict(_failure)

        git_hub_push_actions_run = cls(
            id=id,
            attempt=attempt,
            status=status,
            url=url,
            workflow=workflow,
            conclusion=conclusion,
            failure=failure,
        )

        git_hub_push_actions_run.additional_properties = d
        return git_hub_push_actions_run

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
