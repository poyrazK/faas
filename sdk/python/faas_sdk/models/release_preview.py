from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_request_lookup import PreviewRequestLookup
    from ..models.preview_verification_response import PreviewVerificationResponse
    from ..models.release_preview_build_logs import ReleasePreviewBuildLogs


T = TypeVar("T", bound="ReleasePreview")


@_attrs_define
class ReleasePreview:
    """
    Attributes:
        parent_app (str):
        parent_app_id (UUID):
        preview_app (str):
        preview_app_id (UUID):
        pr_number (int):
        deployment_id (UUID):
        commit_sha (str):
        status (str):
        build_id (UUID | Unset):
        build_status (str | Unset):
        build_logs (ReleasePreviewBuildLogs | Unset):
        verification (PreviewVerificationResponse | Unset):
        failure_request (PreviewRequestLookup | Unset):
    """

    parent_app: str
    parent_app_id: UUID
    preview_app: str
    preview_app_id: UUID
    pr_number: int
    deployment_id: UUID
    commit_sha: str
    status: str
    build_id: UUID | Unset = UNSET
    build_status: str | Unset = UNSET
    build_logs: ReleasePreviewBuildLogs | Unset = UNSET
    verification: PreviewVerificationResponse | Unset = UNSET
    failure_request: PreviewRequestLookup | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        parent_app = self.parent_app

        parent_app_id = str(self.parent_app_id)

        preview_app = self.preview_app

        preview_app_id = str(self.preview_app_id)

        pr_number = self.pr_number

        deployment_id = str(self.deployment_id)

        commit_sha = self.commit_sha

        status = self.status

        build_id: str | Unset = UNSET
        if not isinstance(self.build_id, Unset):
            build_id = str(self.build_id)

        build_status = self.build_status

        build_logs: dict[str, Any] | Unset = UNSET
        if not isinstance(self.build_logs, Unset):
            build_logs = self.build_logs.to_dict()

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        failure_request: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failure_request, Unset):
            failure_request = self.failure_request.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "parent_app": parent_app,
                "parent_app_id": parent_app_id,
                "preview_app": preview_app,
                "preview_app_id": preview_app_id,
                "pr_number": pr_number,
                "deployment_id": deployment_id,
                "commit_sha": commit_sha,
                "status": status,
            }
        )
        if build_id is not UNSET:
            field_dict["build_id"] = build_id
        if build_status is not UNSET:
            field_dict["build_status"] = build_status
        if build_logs is not UNSET:
            field_dict["build_logs"] = build_logs
        if verification is not UNSET:
            field_dict["verification"] = verification
        if failure_request is not UNSET:
            field_dict["failure_request"] = failure_request

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_request_lookup import PreviewRequestLookup
        from ..models.preview_verification_response import PreviewVerificationResponse
        from ..models.release_preview_build_logs import ReleasePreviewBuildLogs

        d = dict(src_dict)
        parent_app = d.pop("parent_app")

        parent_app_id = UUID(d.pop("parent_app_id"))

        preview_app = d.pop("preview_app")

        preview_app_id = UUID(d.pop("preview_app_id"))

        pr_number = d.pop("pr_number")

        deployment_id = UUID(d.pop("deployment_id"))

        commit_sha = d.pop("commit_sha")

        status = d.pop("status")

        _build_id = d.pop("build_id", UNSET)
        build_id: UUID | Unset
        if isinstance(_build_id, Unset):
            build_id = UNSET
        else:
            build_id = UUID(_build_id)

        build_status = d.pop("build_status", UNSET)

        _build_logs = d.pop("build_logs", UNSET)
        build_logs: ReleasePreviewBuildLogs | Unset
        if isinstance(_build_logs, Unset):
            build_logs = UNSET
        else:
            build_logs = ReleasePreviewBuildLogs.from_dict(_build_logs)

        _verification = d.pop("verification", UNSET)
        verification: PreviewVerificationResponse | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PreviewVerificationResponse.from_dict(_verification)

        _failure_request = d.pop("failure_request", UNSET)
        failure_request: PreviewRequestLookup | Unset
        if isinstance(_failure_request, Unset):
            failure_request = UNSET
        else:
            failure_request = PreviewRequestLookup.from_dict(_failure_request)

        release_preview = cls(
            parent_app=parent_app,
            parent_app_id=parent_app_id,
            preview_app=preview_app,
            preview_app_id=preview_app_id,
            pr_number=pr_number,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            status=status,
            build_id=build_id,
            build_status=build_status,
            build_logs=build_logs,
            verification=verification,
            failure_request=failure_request,
        )

        release_preview.additional_properties = d
        return release_preview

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
