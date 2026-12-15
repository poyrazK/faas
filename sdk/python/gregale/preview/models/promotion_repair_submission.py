from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.promotion_repair_submission_status import (
    PromotionRepairSubmissionStatus,
    check_promotion_repair_submission_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_repair_patch_run import PromotionRepairPatchRun
    from ..models.repair_submission_file import RepairSubmissionFile


T = TypeVar("T", bound="PromotionRepairSubmission")


@_attrs_define
class PromotionRepairSubmission:
    """The stored repair review and GitHub draft publication receipt."""

    branch: str
    tested_source_tree: str
    local_http_status: int
    app: str
    promotion_attempt_id: str
    review_id: str
    repository: str
    base_branch: str
    base_commit: str
    path: str
    files: list[RepairSubmissionFile]
    status: PromotionRepairSubmissionStatus
    validation_run_id: str | Unset = UNSET
    """Supply a verified hosted run instead of local evidence."""
    fix_commit: str | Unset = UNSET
    compare_url: str | Unset = UNSET
    files_truncated: bool | Unset = UNSET
    publish_branch: bool | Unset = UNSET
    """Gregale will create the branch after approval."""
    patch: str | Unset = UNSET
    """The retained verified diff for a Gregale-managed branch."""
    can_revalidate: bool | Unset = UNSET
    """The saved GitHub repair can be revalidated."""
    revalidation: PromotionRepairPatchRun | Unset = UNSET
    """The validation run tying a repair proposal to its tested source and evidence."""
    pr_number: int | Unset = UNSET
    pull_request_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        branch = self.branch

        tested_source_tree = self.tested_source_tree

        local_http_status = self.local_http_status

        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        review_id = self.review_id

        repository = self.repository

        base_branch = self.base_branch

        base_commit = self.base_commit

        path = self.path

        files = []
        for files_item_data in self.files:
            files_item = files_item_data.to_dict()
            files.append(files_item)

        status: str = self.status

        validation_run_id = self.validation_run_id

        fix_commit = self.fix_commit

        compare_url = self.compare_url

        files_truncated = self.files_truncated

        publish_branch = self.publish_branch

        patch = self.patch

        can_revalidate = self.can_revalidate

        revalidation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.revalidation, Unset):
            revalidation = self.revalidation.to_dict()

        pr_number = self.pr_number

        pull_request_url = self.pull_request_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "branch": branch,
                "tested_source_tree": tested_source_tree,
                "local_http_status": local_http_status,
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
                "review_id": review_id,
                "repository": repository,
                "base_branch": base_branch,
                "base_commit": base_commit,
                "path": path,
                "files": files,
                "status": status,
            }
        )
        if validation_run_id is not UNSET:
            field_dict["validation_run_id"] = validation_run_id
        if fix_commit is not UNSET:
            field_dict["fix_commit"] = fix_commit
        if compare_url is not UNSET:
            field_dict["compare_url"] = compare_url
        if files_truncated is not UNSET:
            field_dict["files_truncated"] = files_truncated
        if publish_branch is not UNSET:
            field_dict["publish_branch"] = publish_branch
        if patch is not UNSET:
            field_dict["patch"] = patch
        if can_revalidate is not UNSET:
            field_dict["can_revalidate"] = can_revalidate
        if revalidation is not UNSET:
            field_dict["revalidation"] = revalidation
        if pr_number is not UNSET:
            field_dict["pr_number"] = pr_number
        if pull_request_url is not UNSET:
            field_dict["pull_request_url"] = pull_request_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_repair_patch_run import PromotionRepairPatchRun
        from ..models.repair_submission_file import RepairSubmissionFile

        d = dict(src_dict)
        branch = d.pop("branch")

        tested_source_tree = d.pop("tested_source_tree")

        local_http_status = d.pop("local_http_status")

        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        review_id = d.pop("review_id")

        repository = d.pop("repository")

        base_branch = d.pop("base_branch")

        base_commit = d.pop("base_commit")

        path = d.pop("path")

        files = []
        _files = d.pop("files")
        for files_item_data in _files:
            files_item = RepairSubmissionFile.from_dict(files_item_data)

            files.append(files_item)

        status = check_promotion_repair_submission_status(d.pop("status"))

        validation_run_id = d.pop("validation_run_id", UNSET)

        fix_commit = d.pop("fix_commit", UNSET)

        compare_url = d.pop("compare_url", UNSET)

        files_truncated = d.pop("files_truncated", UNSET)

        publish_branch = d.pop("publish_branch", UNSET)

        patch = d.pop("patch", UNSET)

        can_revalidate = d.pop("can_revalidate", UNSET)

        _revalidation = d.pop("revalidation", UNSET)
        revalidation: PromotionRepairPatchRun | Unset
        if isinstance(_revalidation, Unset):
            revalidation = UNSET
        else:
            revalidation = PromotionRepairPatchRun.from_dict(_revalidation)

        pr_number = d.pop("pr_number", UNSET)

        pull_request_url = d.pop("pull_request_url", UNSET)

        promotion_repair_submission = cls(
            branch=branch,
            tested_source_tree=tested_source_tree,
            local_http_status=local_http_status,
            app=app,
            promotion_attempt_id=promotion_attempt_id,
            review_id=review_id,
            repository=repository,
            base_branch=base_branch,
            base_commit=base_commit,
            path=path,
            files=files,
            status=status,
            validation_run_id=validation_run_id,
            fix_commit=fix_commit,
            compare_url=compare_url,
            files_truncated=files_truncated,
            publish_branch=publish_branch,
            patch=patch,
            can_revalidate=can_revalidate,
            revalidation=revalidation,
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
