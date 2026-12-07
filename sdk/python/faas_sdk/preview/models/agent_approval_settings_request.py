from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.agent_approval_settings_request_approval_categories_item import (
    AgentApprovalSettingsRequestApprovalCategoriesItem,
    check_agent_approval_settings_request_approval_categories_item,
)

T = TypeVar("T", bound="AgentApprovalSettingsRequest")


@_attrs_define
class AgentApprovalSettingsRequest:
    """Kinds of action a person must approve: category names, or ["all"] or ["none"] alone."""

    approval_categories: list[AgentApprovalSettingsRequestApprovalCategoriesItem]

    def to_dict(self) -> dict[str, Any]:
        approval_categories = []
        for approval_categories_item_data in self.approval_categories:
            approval_categories_item: str = approval_categories_item_data
            approval_categories.append(approval_categories_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "approval_categories": approval_categories,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        approval_categories = []
        _approval_categories = d.pop("approval_categories")
        for approval_categories_item_data in _approval_categories:
            approval_categories_item = check_agent_approval_settings_request_approval_categories_item(
                approval_categories_item_data
            )

            approval_categories.append(approval_categories_item)

        agent_approval_settings_request = cls(
            approval_categories=approval_categories,
        )

        return agent_approval_settings_request
