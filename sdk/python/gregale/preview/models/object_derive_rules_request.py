from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_derive_rules_request_managed_by import (
    ObjectDeriveRulesRequestManagedBy,
    check_object_derive_rules_request_managed_by,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_derive_rule import ObjectDeriveRule


T = TypeVar("T", bound="ObjectDeriveRulesRequest")


@_attrs_define
class ObjectDeriveRulesRequest:
    """The rules one owner sets on a bucket, replacing that owner's previous rules."""

    rules: list[ObjectDeriveRule]
    managed_by: ObjectDeriveRulesRequestManagedBy | Unset = "api"

    def to_dict(self) -> dict[str, Any]:
        rules = []
        for rules_item_data in self.rules:
            rules_item = rules_item_data.to_dict()
            rules.append(rules_item)

        managed_by: str | Unset = UNSET
        if not isinstance(self.managed_by, Unset):
            managed_by = self.managed_by

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "rules": rules,
            }
        )
        if managed_by is not UNSET:
            field_dict["managed_by"] = managed_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_derive_rule import ObjectDeriveRule

        d = dict(src_dict)
        rules = []
        _rules = d.pop("rules")
        for rules_item_data in _rules:
            rules_item = ObjectDeriveRule.from_dict(rules_item_data)

            rules.append(rules_item)

        _managed_by = d.pop("managed_by", UNSET)
        managed_by: ObjectDeriveRulesRequestManagedBy | Unset
        if isinstance(_managed_by, Unset):
            managed_by = UNSET
        else:
            managed_by = check_object_derive_rules_request_managed_by(_managed_by)

        object_derive_rules_request = cls(
            rules=rules,
            managed_by=managed_by,
        )

        return object_derive_rules_request
