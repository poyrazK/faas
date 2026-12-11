from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="JobPrefixInput")


@_attrs_define
class JobPrefixInput:
    """A bucket prefix a run, or a job's runs, list (ADR-20261211103408)."""

    uri: str
    """obj://<app-id>/<bucket-id>/<prefix>; the prefix may be empty."""
    include: list[str] | Unset = UNSET
    """Key globs relative to the prefix; * and ? stay within a segment, ** crosses segments. An object is selected
    when any glob matches."""
    min_size: int | Unset = UNSET
    max_size: int | Unset = UNSET
    modified_after: datetime.datetime | Unset = UNSET
    skip_if_exists: str | Unset = UNSET
    """Output key template ({key} {dir} {name} {stem} {ext}) with a literal prefix; an object whose output exists
    gets no task."""
    per_task: int | Unset = 1
    output_prefix: str | Unset = UNSET
    """The only key prefix the run's credential may write. Without it the credential is read-only."""
    presign: bool | Unset = UNSET
    """Add presigned GET URLs to each task's object list."""
    incremental: bool | Unset = UNSET
    """On a job only: runs list objects modified since the job's last successful prefix run."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        uri = self.uri

        include: list[str] | Unset = UNSET
        if not isinstance(self.include, Unset):
            include = self.include

        min_size = self.min_size

        max_size = self.max_size

        modified_after: str | Unset = UNSET
        if not isinstance(self.modified_after, Unset):
            modified_after = self.modified_after.isoformat()

        skip_if_exists = self.skip_if_exists

        per_task = self.per_task

        output_prefix = self.output_prefix

        presign = self.presign

        incremental = self.incremental

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "uri": uri,
            }
        )
        if include is not UNSET:
            field_dict["include"] = include
        if min_size is not UNSET:
            field_dict["min_size"] = min_size
        if max_size is not UNSET:
            field_dict["max_size"] = max_size
        if modified_after is not UNSET:
            field_dict["modified_after"] = modified_after
        if skip_if_exists is not UNSET:
            field_dict["skip_if_exists"] = skip_if_exists
        if per_task is not UNSET:
            field_dict["per_task"] = per_task
        if output_prefix is not UNSET:
            field_dict["output_prefix"] = output_prefix
        if presign is not UNSET:
            field_dict["presign"] = presign
        if incremental is not UNSET:
            field_dict["incremental"] = incremental

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        uri = d.pop("uri")

        include = cast(list[str], d.pop("include", UNSET))

        min_size = d.pop("min_size", UNSET)

        max_size = d.pop("max_size", UNSET)

        _modified_after = d.pop("modified_after", UNSET)
        modified_after: datetime.datetime | Unset
        if isinstance(_modified_after, Unset):
            modified_after = UNSET
        else:
            modified_after = datetime.datetime.fromisoformat(_modified_after)

        skip_if_exists = d.pop("skip_if_exists", UNSET)

        per_task = d.pop("per_task", UNSET)

        output_prefix = d.pop("output_prefix", UNSET)

        presign = d.pop("presign", UNSET)

        incremental = d.pop("incremental", UNSET)

        job_prefix_input = cls(
            uri=uri,
            include=include,
            min_size=min_size,
            max_size=max_size,
            modified_after=modified_after,
            skip_if_exists=skip_if_exists,
            per_task=per_task,
            output_prefix=output_prefix,
            presign=presign,
            incremental=incremental,
        )

        job_prefix_input.additional_properties = d
        return job_prefix_input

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
