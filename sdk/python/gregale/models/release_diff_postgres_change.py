from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_postgres_change_change import (
    ReleaseDiffPostgresChangeChange,
    check_release_diff_postgres_change_change,
)
from ..models.release_diff_postgres_change_credential_change import (
    ReleaseDiffPostgresChangeCredentialChange,
    check_release_diff_postgres_change_credential_change,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_postgres_ref import ReleaseDiffPostgresRef


T = TypeVar("T", bound="ReleaseDiffPostgresChange")


@_attrs_define
class ReleaseDiffPostgresChange:
    """Comparison of one environment key, including available historical bindings."""

    key: str
    change: ReleaseDiffPostgresChangeChange
    from_: ReleaseDiffPostgresRef | Unset = UNSET
    """Public metadata of a delivered PostgreSQL binding."""
    to: ReleaseDiffPostgresRef | Unset = UNSET
    """Public metadata of a delivered PostgreSQL binding."""
    database_changed: bool | Unset = UNSET
    access_changed: bool | Unset = UNSET
    credential_change: ReleaseDiffPostgresChangeCredentialChange | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        change: str = self.change

        from_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.to_dict()

        to: dict[str, Any] | Unset = UNSET
        if not isinstance(self.to, Unset):
            to = self.to.to_dict()

        database_changed = self.database_changed

        access_changed = self.access_changed

        credential_change: str | Unset = UNSET
        if not isinstance(self.credential_change, Unset):
            credential_change = self.credential_change

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "change": change,
            }
        )
        if from_ is not UNSET:
            field_dict["from"] = from_
        if to is not UNSET:
            field_dict["to"] = to
        if database_changed is not UNSET:
            field_dict["database_changed"] = database_changed
        if access_changed is not UNSET:
            field_dict["access_changed"] = access_changed
        if credential_change is not UNSET:
            field_dict["credential_change"] = credential_change

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_postgres_ref import ReleaseDiffPostgresRef

        d = dict(src_dict)
        key = d.pop("key")

        change = check_release_diff_postgres_change_change(d.pop("change"))

        _from_ = d.pop("from", UNSET)
        from_: ReleaseDiffPostgresRef | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = ReleaseDiffPostgresRef.from_dict(_from_)

        _to = d.pop("to", UNSET)
        to: ReleaseDiffPostgresRef | Unset
        if isinstance(_to, Unset):
            to = UNSET
        else:
            to = ReleaseDiffPostgresRef.from_dict(_to)

        database_changed = d.pop("database_changed", UNSET)

        access_changed = d.pop("access_changed", UNSET)

        _credential_change = d.pop("credential_change", UNSET)
        credential_change: ReleaseDiffPostgresChangeCredentialChange | Unset
        if isinstance(_credential_change, Unset):
            credential_change = UNSET
        else:
            credential_change = check_release_diff_postgres_change_credential_change(_credential_change)

        release_diff_postgres_change = cls(
            key=key,
            change=change,
            from_=from_,
            to=to,
            database_changed=database_changed,
            access_changed=access_changed,
            credential_change=credential_change,
        )

        release_diff_postgres_change.additional_properties = d
        return release_diff_postgres_change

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
