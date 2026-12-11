from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_timeline_binding_group_kind import (
    PostgresPromotionTimelineBindingGroupKind,
    check_postgres_promotion_timeline_binding_group_kind,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_binding_window import PostgresPromotionTimelineBindingWindow


T = TypeVar("T", bound="PostgresPromotionTimelineBindingGroup")


@_attrs_define
class PostgresPromotionTimelineBindingGroup:
    """The counts associated with one binding across the comparison windows."""

    kind: PostgresPromotionTimelineBindingGroupKind
    binding_id: UUID | Unset = UNSET
    app_id: UUID | Unset = UNSET
    app: str | Unset = UNSET
    """App slug when the current binding resolves in the promotion destination."""
    before: PostgresPromotionTimelineBindingWindow | Unset = UNSET
    """The binding-specific counts recorded in one observation window."""
    after: PostgresPromotionTimelineBindingWindow | Unset = UNSET
    """The binding-specific counts recorded in one observation window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        binding_id: str | Unset = UNSET
        if not isinstance(self.binding_id, Unset):
            binding_id = str(self.binding_id)

        app_id: str | Unset = UNSET
        if not isinstance(self.app_id, Unset):
            app_id = str(self.app_id)

        app = self.app

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
            }
        )
        if binding_id is not UNSET:
            field_dict["binding_id"] = binding_id
        if app_id is not UNSET:
            field_dict["app_id"] = app_id
        if app is not UNSET:
            field_dict["app"] = app
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_binding_window import PostgresPromotionTimelineBindingWindow

        d = dict(src_dict)
        kind = check_postgres_promotion_timeline_binding_group_kind(d.pop("kind"))

        _binding_id = d.pop("binding_id", UNSET)
        binding_id: UUID | Unset
        if isinstance(_binding_id, Unset):
            binding_id = UNSET
        else:
            binding_id = UUID(_binding_id)

        _app_id = d.pop("app_id", UNSET)
        app_id: UUID | Unset
        if isinstance(_app_id, Unset):
            app_id = UNSET
        else:
            app_id = UUID(_app_id)

        app = d.pop("app", UNSET)

        _before = d.pop("before", UNSET)
        before: PostgresPromotionTimelineBindingWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = PostgresPromotionTimelineBindingWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: PostgresPromotionTimelineBindingWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = PostgresPromotionTimelineBindingWindow.from_dict(_after)

        postgres_promotion_timeline_binding_group = cls(
            kind=kind,
            binding_id=binding_id,
            app_id=app_id,
            app=app,
            before=before,
            after=after,
        )

        postgres_promotion_timeline_binding_group.additional_properties = d
        return postgres_promotion_timeline_binding_group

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
