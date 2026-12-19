from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_rollback_target import AppRollbackTarget


T = TypeVar("T", bound="AppRollbackTargets")


@_attrs_define
class AppRollbackTargets:
    """The currently serving revision and the checked rollback targets available for the app."""

    app_id: UUID
    current_deployment_id: UUID
    current_revision: int
    targets: list[AppRollbackTarget]
    last_healthy_deployment_id: UUID | Unset = UNSET
    next_before_revision: int | Unset = UNSET
    """Revision boundary for numeric paging. Prefer next_cursor to preserve the pinned target."""
    next_cursor: str | Unset = UNSET
    """Continuation token for the next page of rollback targets. Omitted when the list is exhausted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        current_deployment_id = str(self.current_deployment_id)

        current_revision = self.current_revision

        targets = []
        for targets_item_data in self.targets:
            targets_item = targets_item_data.to_dict()
            targets.append(targets_item)

        last_healthy_deployment_id: str | Unset = UNSET
        if not isinstance(self.last_healthy_deployment_id, Unset):
            last_healthy_deployment_id = str(self.last_healthy_deployment_id)

        next_before_revision = self.next_before_revision

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "current_deployment_id": current_deployment_id,
                "current_revision": current_revision,
                "targets": targets,
            }
        )
        if last_healthy_deployment_id is not UNSET:
            field_dict["last_healthy_deployment_id"] = last_healthy_deployment_id
        if next_before_revision is not UNSET:
            field_dict["next_before_revision"] = next_before_revision
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_rollback_target import AppRollbackTarget

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        current_deployment_id = UUID(d.pop("current_deployment_id"))

        current_revision = d.pop("current_revision")

        targets = []
        _targets = d.pop("targets")
        for targets_item_data in _targets:
            targets_item = AppRollbackTarget.from_dict(targets_item_data)

            targets.append(targets_item)

        _last_healthy_deployment_id = d.pop("last_healthy_deployment_id", UNSET)
        last_healthy_deployment_id: UUID | Unset
        if isinstance(_last_healthy_deployment_id, Unset):
            last_healthy_deployment_id = UNSET
        else:
            last_healthy_deployment_id = UUID(_last_healthy_deployment_id)

        next_before_revision = d.pop("next_before_revision", UNSET)

        next_cursor = d.pop("next_cursor", UNSET)

        app_rollback_targets = cls(
            app_id=app_id,
            current_deployment_id=current_deployment_id,
            current_revision=current_revision,
            targets=targets,
            last_healthy_deployment_id=last_healthy_deployment_id,
            next_before_revision=next_before_revision,
            next_cursor=next_cursor,
        )

        app_rollback_targets.additional_properties = d
        return app_rollback_targets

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
