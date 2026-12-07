from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.promotion_repair_submission_status import PromotionRepairSubmissionStatus
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.repair_submission_file import RepairSubmissionFile


T = TypeVar("T", bound="PromotionRepairSubmission")


@_attrs_define
class PromotionRepairSubmission:
    """
    Attributes:
        branch (str):
        fix_commit (str):
        tested_source_tree (str):
        local_http_status (int):
        app (str):
        promotion_attempt_id (str):
        review_id (str):
        repository (str):
        base_branch (str):
        base_commit (str):
        path (str):
        compare_url (str):
        files (list[RepairSubmissionFile]):
        status (PromotionRepairSubmissionStatus):
        files_truncated (bool | Unset):
        pr_number (int | Unset):
        pull_request_url (str | Unset):
    """

    branch: str
    fix_commit: str
    tested_source_tree: str
    local_http_status: int
    app: str
    promotion_attempt_id: str
    review_id: str
    repository: str
    base_branch: str
    base_commit: str
    path: str
    compare_url: str
    files: list[RepairSubmissionFile]
    status: PromotionRepairSubmissionStatus
    files_truncated: bool | Unset = UNSET
    pr_number: int | Unset = UNSET
    pull_request_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        branch = self.branch

        fix_commit = self.fix_commit

        tested_source_tree = self.tested_source_tree

        local_http_status = self.local_http_status

        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        review_id = self.review_id

        repository = self.repository

        base_branch = self.base_branch

        base_commit = self.base_commit

        path = self.path

        compare_url = self.compare_url

        files = []
        for files_item_data in self.files:
            files_item = files_item_data.to_dict()
            files.append(files_item)

        status = self.status.value

        files_truncated = self.files_truncated

        pr_number = self.pr_number

        pull_request_url = self.pull_request_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "branch": branch,
                "fix_commit": fix_commit,
                "tested_source_tree": tested_source_tree,
                "local_http_status": local_http_status,
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
                "review_id": review_id,
                "repository": repository,
                "base_branch": base_branch,
                "base_commit": base_commit,
                "path": path,
                "compare_url": compare_url,
                "files": files,
                "status": status,
            }
        )
        if files_truncated is not UNSET:
            field_dict["files_truncated"] = files_truncated
        if pr_number is not UNSET:
            field_dict["pr_number"] = pr_number
        if pull_request_url is not UNSET:
            field_dict["pull_request_url"] = pull_request_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.repair_submission_file import RepairSubmissionFile

        d = dict(src_dict)
        branch = d.pop("branch")

        fix_commit = d.pop("fix_commit")

        tested_source_tree = d.pop("tested_source_tree")

        local_http_status = d.pop("local_http_status")

        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        review_id = d.pop("review_id")

        repository = d.pop("repository")

        base_branch = d.pop("base_branch")

        base_commit = d.pop("base_commit")

        path = d.pop("path")

        compare_url = d.pop("compare_url")

        files = []
        _files = d.pop("files")
        for files_item_data in _files:
            files_item = RepairSubmissionFile.from_dict(files_item_data)

            files.append(files_item)

        status = PromotionRepairSubmissionStatus(d.pop("status"))

        files_truncated = d.pop("files_truncated", UNSET)

        pr_number = d.pop("pr_number", UNSET)

        pull_request_url = d.pop("pull_request_url", UNSET)

        promotion_repair_submission = cls(
            branch=branch,
            fix_commit=fix_commit,
            tested_source_tree=tested_source_tree,
            local_http_status=local_http_status,
            app=app,
            promotion_attempt_id=promotion_attempt_id,
            review_id=review_id,
            repository=repository,
            base_branch=base_branch,
            base_commit=base_commit,
            path=path,
            compare_url=compare_url,
            files=files,
            status=status,
            files_truncated=files_truncated,
            pr_number=pr_number,
            pull_request_url=pull_request_url,
        )

        promotion_repair_submission.additional_properties = d
        return promotion_repair_submission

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
