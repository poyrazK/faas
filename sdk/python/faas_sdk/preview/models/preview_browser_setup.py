from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_job import PreviewBrowserJob


T = TypeVar("T", bound="PreviewBrowserSetup")


@_attrs_define
class PreviewBrowserSetup:
    """Setup and GitHub job status for a preview environment browser check."""

    status: str
    """ Setup state, such as workflow_missing, queued, failed_before_report, or ready_to_require. """
    next_action: str
    """ How to continue setup from the current state. """
    workflow: str | Unset = UNSET
    """ Repository-relative path to the configured workflow. """
    require_command: str | Unset = UNSET
    """ Command to require the current passing check for the project. """
    github_job: PreviewBrowserJob | Unset = UNSET
    """ GitHub Actions attempt associated with a selected preview release. Browser check evidence is reported
    separately. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status = self.status

        next_action = self.next_action

        workflow = self.workflow

        require_command = self.require_command

        github_job: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github_job, Unset):
            github_job = self.github_job.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "next_action": next_action,
            }
        )
        if workflow is not UNSET:
            field_dict["workflow"] = workflow
        if require_command is not UNSET:
            field_dict["require_command"] = require_command
        if github_job is not UNSET:
            field_dict["github_job"] = github_job

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_job import PreviewBrowserJob

        d = dict(src_dict)
        status = d.pop("status")

        next_action = d.pop("next_action")

        workflow = d.pop("workflow", UNSET)

        require_command = d.pop("require_command", UNSET)

        _github_job = d.pop("github_job", UNSET)
        github_job: PreviewBrowserJob | Unset
        if isinstance(_github_job, Unset):
            github_job = UNSET
        else:
            github_job = PreviewBrowserJob.from_dict(_github_job)

        preview_browser_setup = cls(
            status=status,
            next_action=next_action,
            workflow=workflow,
            require_command=require_command,
            github_job=github_job,
        )

        preview_browser_setup.additional_properties = d
        return preview_browser_setup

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
