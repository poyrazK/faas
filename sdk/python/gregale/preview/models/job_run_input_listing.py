from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.job_run_input_listing_error_code import (
    JobRunInputListingErrorCode,
    check_job_run_input_listing_error_code,
)
from ..models.job_run_input_listing_status import JobRunInputListingStatus, check_job_run_input_listing_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="JobRunInputListing")


@_attrs_define
class JobRunInputListing:
    """A prefix run's listing."""

    uri: str
    status: JobRunInputListingStatus
    listed: int
    selected: int
    skipped_existing: int
    tasks: int
    per_task: int
    versioned: bool
    """Objects are pinned to the version listed."""
    incremental: bool | Unset = UNSET
    listed_at: datetime.datetime | Unset = UNSET
    error_code: JobRunInputListingErrorCode | Unset = UNSET
    error_detail: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        uri = self.uri

        status: str = self.status

        listed = self.listed

        selected = self.selected

        skipped_existing = self.skipped_existing

        tasks = self.tasks

        per_task = self.per_task

        versioned = self.versioned

        incremental = self.incremental

        listed_at: str | Unset = UNSET
        if not isinstance(self.listed_at, Unset):
            listed_at = self.listed_at.isoformat()

        error_code: str | Unset = UNSET
        if not isinstance(self.error_code, Unset):
            error_code = self.error_code

        error_detail = self.error_detail

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "uri": uri,
                "status": status,
                "listed": listed,
                "selected": selected,
                "skipped_existing": skipped_existing,
                "tasks": tasks,
                "per_task": per_task,
                "versioned": versioned,
            }
        )
        if incremental is not UNSET:
            field_dict["incremental"] = incremental
        if listed_at is not UNSET:
            field_dict["listed_at"] = listed_at
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if error_detail is not UNSET:
            field_dict["error_detail"] = error_detail

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        uri = d.pop("uri")

        status = check_job_run_input_listing_status(d.pop("status"))

        listed = d.pop("listed")

        selected = d.pop("selected")

        skipped_existing = d.pop("skipped_existing")

        tasks = d.pop("tasks")

        per_task = d.pop("per_task")

        versioned = d.pop("versioned")

        incremental = d.pop("incremental", UNSET)

        _listed_at = d.pop("listed_at", UNSET)
        listed_at: datetime.datetime | Unset
        if isinstance(_listed_at, Unset):
            listed_at = UNSET
        else:
            listed_at = datetime.datetime.fromisoformat(_listed_at)

        _error_code = d.pop("error_code", UNSET)
        error_code: JobRunInputListingErrorCode | Unset
        if isinstance(_error_code, Unset):
            error_code = UNSET
        else:
            error_code = check_job_run_input_listing_error_code(_error_code)

        error_detail = d.pop("error_detail", UNSET)

        job_run_input_listing = cls(
            uri=uri,
            status=status,
            listed=listed,
            selected=selected,
            skipped_existing=skipped_existing,
            tasks=tasks,
            per_task=per_task,
            versioned=versioned,
            incremental=incremental,
            listed_at=listed_at,
            error_code=error_code,
            error_detail=error_detail,
        )

        job_run_input_listing.additional_properties = d
        return job_run_input_listing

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
