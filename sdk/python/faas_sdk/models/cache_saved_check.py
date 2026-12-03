from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_inspect_request import CacheInspectRequest
    from ..models.cache_saved_check_run import CacheSavedCheckRun


T = TypeVar("T", bound="CacheSavedCheck")


@_attrs_define
class CacheSavedCheck:
    """A saved cache inspection and its most recent recorded observation."""

    id: UUID
    rule_id: str
    """The app's cache rule selected when the check was saved."""
    inspection: CacheInspectRequest
    """The public URL to inspect without contacting the application."""
    last_run: CacheSavedCheckRun | Unset = UNSET
    """The result of one inspection of a saved URL, including its expected version."""
    expected_content_version: str | Unset = UNSET
    """The version to verify in future runs, when configured."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        rule_id = self.rule_id

        inspection = self.inspection.to_dict()

        last_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_run, Unset):
            last_run = self.last_run.to_dict()

        expected_content_version = self.expected_content_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "rule_id": rule_id,
                "inspection": inspection,
            }
        )
        if last_run is not UNSET:
            field_dict["last_run"] = last_run
        if expected_content_version is not UNSET:
            field_dict["expected_content_version"] = expected_content_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_inspect_request import CacheInspectRequest
        from ..models.cache_saved_check_run import CacheSavedCheckRun

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        rule_id = d.pop("rule_id")

        inspection = CacheInspectRequest.from_dict(d.pop("inspection"))

        _last_run = d.pop("last_run", UNSET)
        last_run: CacheSavedCheckRun | Unset
        if isinstance(_last_run, Unset):
            last_run = UNSET
        else:
            last_run = CacheSavedCheckRun.from_dict(_last_run)

        expected_content_version = d.pop("expected_content_version", UNSET)

        cache_saved_check = cls(
            id=id,
            rule_id=rule_id,
            inspection=inspection,
            last_run=last_run,
            expected_content_version=expected_content_version,
        )

        cache_saved_check.additional_properties = d
        return cache_saved_check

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
