from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_check_policy_evidence import DeploymentCheckPolicyEvidence
    from ..models.git_hub_release_check_evidence import GitHubReleaseCheckEvidence


T = TypeVar("T", bound="ReleaseStagingEvidence")


@_attrs_define
class ReleaseStagingEvidence:
    """Saved checks and candidate data for a zero-traffic staged deployment."""

    path: str
    status: str
    http_status: int | Unset = UNSET
    browser_status: str | Unset = UNSET
    first_failure: str | Unset = UNSET
    browser_run_url: str | Unset = UNSET
    github_check: GitHubReleaseCheckEvidence | Unset = UNSET
    """The recorded GitHub job verdict associated with a pinned release."""
    check_policy: DeploymentCheckPolicyEvidence | Unset = UNSET
    """The policy revision and check results recorded for a particular deployment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        status = self.status

        http_status = self.http_status

        browser_status = self.browser_status

        first_failure = self.first_failure

        browser_run_url = self.browser_run_url

        github_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.github_check, Unset):
            github_check = self.github_check.to_dict()

        check_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.check_policy, Unset):
            check_policy = self.check_policy.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "status": status,
            }
        )
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if browser_status is not UNSET:
            field_dict["browser_status"] = browser_status
        if first_failure is not UNSET:
            field_dict["first_failure"] = first_failure
        if browser_run_url is not UNSET:
            field_dict["browser_run_url"] = browser_run_url
        if github_check is not UNSET:
            field_dict["github_check"] = github_check
        if check_policy is not UNSET:
            field_dict["check_policy"] = check_policy

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_check_policy_evidence import DeploymentCheckPolicyEvidence
        from ..models.git_hub_release_check_evidence import GitHubReleaseCheckEvidence

        d = dict(src_dict)
        path = d.pop("path")

        status = d.pop("status")

        http_status = d.pop("http_status", UNSET)

        browser_status = d.pop("browser_status", UNSET)

        first_failure = d.pop("first_failure", UNSET)

        browser_run_url = d.pop("browser_run_url", UNSET)

        _github_check = d.pop("github_check", UNSET)
        github_check: GitHubReleaseCheckEvidence | Unset
        if isinstance(_github_check, Unset):
            github_check = UNSET
        else:
            github_check = GitHubReleaseCheckEvidence.from_dict(_github_check)

        _check_policy = d.pop("check_policy", UNSET)
        check_policy: DeploymentCheckPolicyEvidence | Unset
        if isinstance(_check_policy, Unset):
            check_policy = UNSET
        else:
            check_policy = DeploymentCheckPolicyEvidence.from_dict(_check_policy)

        release_staging_evidence = cls(
            path=path,
            status=status,
            http_status=http_status,
            browser_status=browser_status,
            first_failure=first_failure,
            browser_run_url=browser_run_url,
            github_check=github_check,
            check_policy=check_policy,
        )

        release_staging_evidence.additional_properties = d
        return release_staging_evidence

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
