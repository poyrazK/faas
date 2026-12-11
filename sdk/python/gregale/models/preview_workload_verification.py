from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_workload_verification_status import (
    PreviewWorkloadVerificationStatus,
    check_preview_workload_verification_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_verification_response import PreviewVerificationResponse


T = TypeVar("T", bound="PreviewWorkloadVerification")


@_attrs_define
class PreviewWorkloadVerification:
    """Result of a required HTTP check bound to one preview workload deployment and its verification contract."""

    workload: str
    parent_app: str
    preview: str
    deployment_id: str
    commit_sha: str
    """Source commit of the selected deployment."""
    contract_sha256: str
    status: PreviewWorkloadVerificationStatus
    result: PreviewVerificationResponse | Unset = UNSET
    """The response check recorded against a specific preview deployment and commit."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workload = self.workload

        parent_app = self.parent_app

        preview = self.preview

        deployment_id = self.deployment_id

        commit_sha = self.commit_sha

        contract_sha256 = self.contract_sha256

        status: str = self.status

        result: dict[str, Any] | Unset = UNSET
        if not isinstance(self.result, Unset):
            result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workload": workload,
                "parent_app": parent_app,
                "preview": preview,
                "deployment_id": deployment_id,
                "commit_sha": commit_sha,
                "contract_sha256": contract_sha256,
                "status": status,
            }
        )
        if result is not UNSET:
            field_dict["result"] = result

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_verification_response import PreviewVerificationResponse

        d = dict(src_dict)
        workload = d.pop("workload")

        parent_app = d.pop("parent_app")

        preview = d.pop("preview")

        deployment_id = d.pop("deployment_id")

        commit_sha = d.pop("commit_sha")

        contract_sha256 = d.pop("contract_sha256")

        status = check_preview_workload_verification_status(d.pop("status"))

        _result = d.pop("result", UNSET)
        result: PreviewVerificationResponse | Unset
        if isinstance(_result, Unset):
            result = UNSET
        else:
            result = PreviewVerificationResponse.from_dict(_result)

        preview_workload_verification = cls(
            workload=workload,
            parent_app=parent_app,
            preview=preview,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            contract_sha256=contract_sha256,
            status=status,
            result=result,
        )

        preview_workload_verification.additional_properties = d
        return preview_workload_verification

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
