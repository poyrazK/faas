from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.promotion_repair_patch_run_status import (
    PromotionRepairPatchRunStatus,
    check_promotion_repair_patch_run_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PromotionRepairPatchRun")


@_attrs_define
class PromotionRepairPatchRun:
    """The validation run tying a repair proposal to its tested source and evidence."""

    id: str
    app: str
    promotion_attempt_id: str
    path: str
    failed_commit: str
    base_commit: str
    status: PromotionRepairPatchRunStatus
    patch_sha256: str | Unset = UNSET
    passing_commit: str | Unset = UNSET
    passing_deployment_id: UUID | Unset = UNSET
    failed_request_id: str | Unset = UNSET
    baseline_http_status: int | Unset = UNSET
    fixed_http_status: int | Unset = UNSET
    tested_source_tree: str | Unset = UNSET
    failure_code: str | Unset = UNSET
    publication_expires_at: datetime.datetime | Unset = UNSET
    """Expiration of retained publishable changes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        path = self.path

        failed_commit = self.failed_commit

        base_commit = self.base_commit

        status: str = self.status

        patch_sha256 = self.patch_sha256

        passing_commit = self.passing_commit

        passing_deployment_id: str | Unset = UNSET
        if not isinstance(self.passing_deployment_id, Unset):
            passing_deployment_id = str(self.passing_deployment_id)

        failed_request_id = self.failed_request_id

        baseline_http_status = self.baseline_http_status

        fixed_http_status = self.fixed_http_status

        tested_source_tree = self.tested_source_tree

        failure_code = self.failure_code

        publication_expires_at: str | Unset = UNSET
        if not isinstance(self.publication_expires_at, Unset):
            publication_expires_at = self.publication_expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
                "path": path,
                "failed_commit": failed_commit,
                "base_commit": base_commit,
                "status": status,
            }
        )
        if patch_sha256 is not UNSET:
            field_dict["patch_sha256"] = patch_sha256
        if passing_commit is not UNSET:
            field_dict["passing_commit"] = passing_commit
        if passing_deployment_id is not UNSET:
            field_dict["passing_deployment_id"] = passing_deployment_id
        if failed_request_id is not UNSET:
            field_dict["failed_request_id"] = failed_request_id
        if baseline_http_status is not UNSET:
            field_dict["baseline_http_status"] = baseline_http_status
        if fixed_http_status is not UNSET:
            field_dict["fixed_http_status"] = fixed_http_status
        if tested_source_tree is not UNSET:
            field_dict["tested_source_tree"] = tested_source_tree
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if publication_expires_at is not UNSET:
            field_dict["publication_expires_at"] = publication_expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = d.pop("id")

        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        path = d.pop("path")

        failed_commit = d.pop("failed_commit")

        base_commit = d.pop("base_commit")

        status = check_promotion_repair_patch_run_status(d.pop("status"))

        patch_sha256 = d.pop("patch_sha256", UNSET)

        passing_commit = d.pop("passing_commit", UNSET)

        _passing_deployment_id = d.pop("passing_deployment_id", UNSET)
        passing_deployment_id: UUID | Unset
        if isinstance(_passing_deployment_id, Unset):
            passing_deployment_id = UNSET
        else:
            passing_deployment_id = UUID(_passing_deployment_id)

        failed_request_id = d.pop("failed_request_id", UNSET)

        baseline_http_status = d.pop("baseline_http_status", UNSET)

        fixed_http_status = d.pop("fixed_http_status", UNSET)

        tested_source_tree = d.pop("tested_source_tree", UNSET)

        failure_code = d.pop("failure_code", UNSET)

        _publication_expires_at = d.pop("publication_expires_at", UNSET)
        publication_expires_at: datetime.datetime | Unset
        if isinstance(_publication_expires_at, Unset):
            publication_expires_at = UNSET
        else:
            publication_expires_at = datetime.datetime.fromisoformat(_publication_expires_at)

        promotion_repair_patch_run = cls(
            id=id,
            app=app,
            promotion_attempt_id=promotion_attempt_id,
            path=path,
            failed_commit=failed_commit,
            base_commit=base_commit,
            status=status,
            patch_sha256=patch_sha256,
            passing_commit=passing_commit,
            passing_deployment_id=passing_deployment_id,
            failed_request_id=failed_request_id,
            baseline_http_status=baseline_http_status,
            fixed_http_status=fixed_http_status,
            tested_source_tree=tested_source_tree,
            failure_code=failure_code,
            publication_expires_at=publication_expires_at,
        )

        promotion_repair_patch_run.additional_properties = d
        return promotion_repair_patch_run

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
