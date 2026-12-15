from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_impact_postgres_switch_scope import (
    ProjectReleaseImpactPostgresSwitchScope,
    check_project_release_impact_postgres_switch_scope,
)

if TYPE_CHECKING:
    from ..models.release_diff_postgres_ref import ReleaseDiffPostgresRef


T = TypeVar("T", bound="ProjectReleaseImpactPostgresSwitch")


@_attrs_define
class ProjectReleaseImpactPostgresSwitch:
    """A recorded PostgreSQL database change for a binding in runtime or migration scope."""

    scope: ProjectReleaseImpactPostgresSwitchScope
    key: str
    from_: ReleaseDiffPostgresRef
    """Public metadata of a delivered PostgreSQL binding."""
    to: ReleaseDiffPostgresRef
    """Public metadata of a delivered PostgreSQL binding."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        scope: str = self.scope

        key = self.key

        from_ = self.from_.to_dict()

        to = self.to.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "scope": scope,
                "key": key,
                "from": from_,
                "to": to,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_postgres_ref import ReleaseDiffPostgresRef

        d = dict(src_dict)
        scope = check_project_release_impact_postgres_switch_scope(d.pop("scope"))

        key = d.pop("key")

        from_ = ReleaseDiffPostgresRef.from_dict(d.pop("from"))

        to = ReleaseDiffPostgresRef.from_dict(d.pop("to"))

        project_release_impact_postgres_switch = cls(
            scope=scope,
            key=key,
            from_=from_,
            to=to,
        )

        project_release_impact_postgres_switch.additional_properties = d
        return project_release_impact_postgres_switch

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
