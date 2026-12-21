from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_capture_readiness_check_name import (
    PostgresPromotionCaptureReadinessCheckName,
    check_postgres_promotion_capture_readiness_check_name,
)
from ..models.postgres_promotion_capture_readiness_check_status import (
    PostgresPromotionCaptureReadinessCheckStatus,
    check_postgres_promotion_capture_readiness_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_capture_next_action import PostgresPromotionCaptureNextAction


T = TypeVar("T", bound="PostgresPromotionCaptureReadinessCheck")


@_attrs_define
class PostgresPromotionCaptureReadinessCheck:
    """A prerequisite and its observed readiness for PostgreSQL query capture."""

    name: PostgresPromotionCaptureReadinessCheckName
    status: PostgresPromotionCaptureReadinessCheckStatus
    code: str
    next_action: PostgresPromotionCaptureNextAction | Unset = UNSET
    """A suggested check or configuration step associated with capture readiness."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name: str = self.name

        status: str = self.status

        code = self.code

        next_action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.next_action, Unset):
            next_action = self.next_action.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "status": status,
                "code": code,
            }
        )
        if next_action is not UNSET:
            field_dict["next_action"] = next_action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_capture_next_action import PostgresPromotionCaptureNextAction

        d = dict(src_dict)
        name = check_postgres_promotion_capture_readiness_check_name(d.pop("name"))

        status = check_postgres_promotion_capture_readiness_check_status(d.pop("status"))

        code = d.pop("code")

        _next_action = d.pop("next_action", UNSET)
        next_action: PostgresPromotionCaptureNextAction | Unset
        if isinstance(_next_action, Unset):
            next_action = UNSET
        else:
            next_action = PostgresPromotionCaptureNextAction.from_dict(_next_action)

        postgres_promotion_capture_readiness_check = cls(
            name=name,
            status=status,
            code=code,
            next_action=next_action,
        )

        postgres_promotion_capture_readiness_check.additional_properties = d
        return postgres_promotion_capture_readiness_check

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
