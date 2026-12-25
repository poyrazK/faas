from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_branch_response import ProjectEnvironmentBranchResponse
    from ..models.project_environment_clone_operation_response import ProjectEnvironmentCloneOperationResponse
    from ..models.project_environment_clone_response import ProjectEnvironmentCloneResponse
    from ..models.project_environment_deletion_plan import ProjectEnvironmentDeletionPlan
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy


T = TypeVar("T", bound="ProjectEnvironmentResponse")


@_attrs_define
class ProjectEnvironmentResponse:
    """Durable named environment target for a project."""

    id: str
    project_id: str
    slug: str
    """Project environment slug; the reserved app scope `default` cannot be used."""
    protected: bool
    created_at: datetime.datetime
    updated_at: datetime.datetime
    promotion_backup_warn_before_seconds: int | Unset = UNSET
    promotion_backup_policy: ProjectPromotionBackupPolicy | Unset = UNSET
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    change_expiry_minutes: int | Unset = UNSET
    """How long the environment's held changes wait for a decision, when it set its own expiry."""
    notify_channels: list[str] | Unset = UNSET
    """Notification channels told about the environment's held changes."""
    cloned_from: str | Unset = UNSET
    clone: ProjectEnvironmentCloneResponse | Unset = UNSET
    """Non-secret copy counts for an environment clone. Managed database or bucket data appears as shared only
    after explicit opt-in."""
    clone_operation: ProjectEnvironmentCloneOperationResponse | Unset = UNSET
    """Durable clone progress within one account and project, excluding private source configuration and worker
    credentials."""
    branch: ProjectEnvironmentBranchResponse | Unset = UNSET
    """How an environment branches from its parent."""
    deletion: ProjectEnvironmentDeletionPlan | Unset = UNSET
    """Managed data that deleting the environment permanently removes. Returned only for include=deletion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        project_id = self.project_id

        slug = self.slug

        protected = self.protected

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        promotion_backup_warn_before_seconds = self.promotion_backup_warn_before_seconds

        promotion_backup_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion_backup_policy, Unset):
            promotion_backup_policy = self.promotion_backup_policy.to_dict()

        change_expiry_minutes = self.change_expiry_minutes

        notify_channels: list[str] | Unset = UNSET
        if not isinstance(self.notify_channels, Unset):
            notify_channels = self.notify_channels

        cloned_from = self.cloned_from

        clone: dict[str, Any] | Unset = UNSET
        if not isinstance(self.clone, Unset):
            clone = self.clone.to_dict()

        clone_operation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.clone_operation, Unset):
            clone_operation = self.clone_operation.to_dict()

        branch: dict[str, Any] | Unset = UNSET
        if not isinstance(self.branch, Unset):
            branch = self.branch.to_dict()

        deletion: dict[str, Any] | Unset = UNSET
        if not isinstance(self.deletion, Unset):
            deletion = self.deletion.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "project_id": project_id,
                "slug": slug,
                "protected": protected,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if promotion_backup_warn_before_seconds is not UNSET:
            field_dict["promotion_backup_warn_before_seconds"] = promotion_backup_warn_before_seconds
        if promotion_backup_policy is not UNSET:
            field_dict["promotion_backup_policy"] = promotion_backup_policy
        if change_expiry_minutes is not UNSET:
            field_dict["change_expiry_minutes"] = change_expiry_minutes
        if notify_channels is not UNSET:
            field_dict["notify_channels"] = notify_channels
        if cloned_from is not UNSET:
            field_dict["cloned_from"] = cloned_from
        if clone is not UNSET:
            field_dict["clone"] = clone
        if clone_operation is not UNSET:
            field_dict["clone_operation"] = clone_operation
        if branch is not UNSET:
            field_dict["branch"] = branch
        if deletion is not UNSET:
            field_dict["deletion"] = deletion

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_branch_response import ProjectEnvironmentBranchResponse
        from ..models.project_environment_clone_operation_response import ProjectEnvironmentCloneOperationResponse
        from ..models.project_environment_clone_response import ProjectEnvironmentCloneResponse
        from ..models.project_environment_deletion_plan import ProjectEnvironmentDeletionPlan
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy

        d = dict(src_dict)
        id = d.pop("id")

        project_id = d.pop("project_id")

        slug = d.pop("slug")

        protected = d.pop("protected")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        promotion_backup_warn_before_seconds = d.pop("promotion_backup_warn_before_seconds", UNSET)

        _promotion_backup_policy = d.pop("promotion_backup_policy", UNSET)
        promotion_backup_policy: ProjectPromotionBackupPolicy | Unset
        if isinstance(_promotion_backup_policy, Unset):
            promotion_backup_policy = UNSET
        else:
            promotion_backup_policy = ProjectPromotionBackupPolicy.from_dict(_promotion_backup_policy)

        change_expiry_minutes = d.pop("change_expiry_minutes", UNSET)

        notify_channels = cast(list[str], d.pop("notify_channels", UNSET))

        cloned_from = d.pop("cloned_from", UNSET)

        _clone = d.pop("clone", UNSET)
        clone: ProjectEnvironmentCloneResponse | Unset
        if isinstance(_clone, Unset):
            clone = UNSET
        else:
            clone = ProjectEnvironmentCloneResponse.from_dict(_clone)

        _clone_operation = d.pop("clone_operation", UNSET)
        clone_operation: ProjectEnvironmentCloneOperationResponse | Unset
        if isinstance(_clone_operation, Unset):
            clone_operation = UNSET
        else:
            clone_operation = ProjectEnvironmentCloneOperationResponse.from_dict(_clone_operation)

        _branch = d.pop("branch", UNSET)
        branch: ProjectEnvironmentBranchResponse | Unset
        if isinstance(_branch, Unset):
            branch = UNSET
        else:
            branch = ProjectEnvironmentBranchResponse.from_dict(_branch)

        _deletion = d.pop("deletion", UNSET)
        deletion: ProjectEnvironmentDeletionPlan | Unset
        if isinstance(_deletion, Unset):
            deletion = UNSET
        else:
            deletion = ProjectEnvironmentDeletionPlan.from_dict(_deletion)

        project_environment_response = cls(
            id=id,
            project_id=project_id,
            slug=slug,
            protected=protected,
            created_at=created_at,
            updated_at=updated_at,
            promotion_backup_warn_before_seconds=promotion_backup_warn_before_seconds,
            promotion_backup_policy=promotion_backup_policy,
            change_expiry_minutes=change_expiry_minutes,
            notify_channels=notify_channels,
            cloned_from=cloned_from,
            clone=clone,
            clone_operation=clone_operation,
            branch=branch,
            deletion=deletion,
        )

        project_environment_response.additional_properties = d
        return project_environment_response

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
