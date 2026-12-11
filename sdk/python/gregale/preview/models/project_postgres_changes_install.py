from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.put_postgres_changes_request import PutPostgresChangesRequest


T = TypeVar("T", bound="ProjectPostgresChangesInstall")


@_attrs_define
class ProjectPostgresChangesInstall:
    """Information the CLI uses to finish a workload’s self-managed capture after rollout."""

    owner_env: str
    """Name of the local environment variable containing the owner connection URL."""
    request: PutPostgresChangesRequest
    """Declares the app's Postgres change capture."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        owner_env = self.owner_env

        request = self.request.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "owner_env": owner_env,
                "request": request,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.put_postgres_changes_request import PutPostgresChangesRequest

        d = dict(src_dict)
        owner_env = d.pop("owner_env")

        request = PutPostgresChangesRequest.from_dict(d.pop("request"))

        project_postgres_changes_install = cls(
            owner_env=owner_env,
            request=request,
        )

        project_postgres_changes_install.additional_properties = d
        return project_postgres_changes_install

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
